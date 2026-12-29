package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"conduit/internal/engine"
)

// ErrLegacyEvidence is distinct from damaged evidence. Only an old report
// without a quality manifest can be supplemented by fresh server validation.
var ErrLegacyEvidence = errors.New("replacement requires independent review measurements")

type ReviewEvidence struct {
	Findings     []engine.Finding
	Quality      engine.Quality
	SourceOffset float64
	ResultOffset float64
	Digest       string
	hashes       []byte

	beforeBytes, afterBytes int64
	videoCopied             bool
	artifactBytes           int64
	sourceBytes             *int64
}

type preparedEvidence struct {
	ReviewEvidence
	pages       *FramePages
	regenerated *string
}

// parseMapping validates the exact streamMeasurement JSON emitted by
// internal/processors/fidelity.go:validateFidelity. Each producer reason is
// nonempty, including copy reasons from the track selection notes, so an empty
// codec, kind or reason is treated as damaged evidence rather than a legacy
// prediction.
func (e *ReviewEvidence) parseMapping(raw []byte) error {
	type label struct {
		Index *int   `json:"index"`
		Codec string `json:"codec"`
	}
	type track struct {
		Index       *int   `json:"index"`
		OutputIndex *int   `json:"outputIndex"`
		Kind        string `json:"kind"`
		Action      string `json:"action"`
		Reason      string `json:"reason"`
		Before      *label `json:"before"`
		After       *label `json:"after"`
		BeforeBytes *int64 `json:"beforeBytes"`
		AfterBytes  *int64 `json:"afterBytes"`
		Cues        *int   `json:"cues"`
	}
	var mapping struct {
		BeforeBytes    *int64  `json:"beforeBytes"`
		AfterBytes     *int64  `json:"afterBytes"`
		BeforeChapters *int    `json:"beforeChapters"`
		AfterChapters  *int    `json:"afterChapters"`
		Tracks         []track `json:"tracks"`
	}
	if json.Unmarshal(raw, &mapping) != nil || mapping.BeforeBytes == nil || *mapping.BeforeBytes <= 0 ||
		mapping.AfterBytes == nil || *mapping.AfterBytes <= 0 || mapping.BeforeChapters == nil || *mapping.BeforeChapters < 0 ||
		mapping.AfterChapters == nil || *mapping.AfterChapters < 0 || len(mapping.Tracks) == 0 {
		return ErrConflict
	}
	type sourceUse struct {
		kind, action, codec string
	}
	used := make(map[int][]sourceUse)
	outputs := make(map[int]bool)
	primaries := 0
	var copied bool
	for i := range mapping.Tracks {
		t := &mapping.Tracks[i]
		if t.Index == nil || *t.Index < 0 || t.Kind == "" || t.Reason == "" || t.Before == nil ||
			t.Before.Index == nil || *t.Before.Index != *t.Index || (t.Kind != "attachment" && t.Before.Codec == "") ||
			t.BeforeBytes != nil && *t.BeforeBytes < 0 || t.AfterBytes != nil && *t.AfterBytes < 0 || t.Cues != nil && *t.Cues < 0 {
			return ErrConflict
		}
		switch t.Action {
		case "copy", "encode", "mix", "convert", "drop":
		default:
			return ErrConflict
		}
		if t.Action == "drop" {
			if t.OutputIndex != nil || t.After != nil {
				return ErrConflict
			}
		} else {
			if t.OutputIndex == nil || *t.OutputIndex < 0 || t.After == nil || t.After.Index == nil ||
				*t.After.Index != *t.OutputIndex || (t.Kind != "attachment" && t.After.Codec == "") || outputs[*t.OutputIndex] {
				return ErrConflict
			}
			outputs[*t.OutputIndex] = true
		}
		switch t.Action {
		case "encode":
			if t.Kind != "video" || t.Reason != "Primary video" {
				return ErrConflict
			}
		case "mix":
			if t.Kind != "audio" {
				return ErrConflict
			}
		case "convert":
			if t.Kind != "subtitle" {
				return ErrConflict
			}
		}
		if t.Reason == "Primary video" {
			if t.Kind != "video" || (t.Action != "copy" && t.Action != "encode") {
				return ErrConflict
			}
			primaries++
			copied = t.Action == "copy"
		}
		used[*t.Index] = append(used[*t.Index], sourceUse{t.Kind, t.Action, t.Before.Codec})
	}
	if primaries != 1 {
		return ErrConflict
	}
	for _, rows := range used {
		switch len(rows) {
		case 1:
			if rows[0].action == "mix" {
				return ErrConflict
			}
		case 2:
			// One retained audio source may carry both its copy and generated
			// stereo mix. Outputs remain unique; no other duplicate source row
			// is meaningful.
			a, b := rows[0], rows[1]
			if a.kind != "audio" || b.kind != "audio" || a.codec != b.codec ||
				!(a.action == "copy" && b.action == "mix" || a.action == "mix" && b.action == "copy") {
				return ErrConflict
			}
		default:
			return ErrConflict
		}
	}
	e.beforeBytes, e.afterBytes, e.videoCopied = *mapping.BeforeBytes, *mapping.AfterBytes, copied
	return nil
}

func (e *ReviewEvidence) parse() (int, error) {
	var clock struct {
		Frames                     int
		SourceOffset, ResultOffset *float64
	}
	var qualitySeen, timingSeen, streamsSeen bool
	e.beforeBytes, e.afterBytes, e.videoCopied = 0, 0, false
	for _, f := range e.Findings {
		if f.Status != "pass" {
			continue
		}
		switch {
		case f.Kind == "quality" && f.Reason == "Measured replacement quality":
			if qualitySeen {
				return 0, ErrConflict
			}
			qualitySeen = true
			var q engine.Quality
			if json.Unmarshal(f.Data, &q) != nil || q.Version != 1 {
				return 0, ErrConflict
			}
			e.Quality = q
		case f.Kind == "timing" && f.Reason == "Decoded video presentations and end match":
			if timingSeen || json.Unmarshal(f.Data, &clock) != nil {
				return 0, ErrConflict
			}
			timingSeen = true
		case f.Kind == "streams" && f.Reason == "Stream selection and metadata":
			if streamsSeen {
				return 0, ErrConflict
			}
			streamsSeen = true
			if err := e.parseMapping(f.Data); err != nil {
				return 0, err
			}
		}
	}
	if !qualitySeen || !timingSeen || !streamsSeen || clock.Frames <= 0 ||
		clock.SourceOffset == nil || clock.ResultOffset == nil || *clock.SourceOffset < 0 || *clock.ResultOffset < 0 {
		return 0, ErrConflict
	}
	e.SourceOffset, e.ResultOffset = *clock.SourceOffset, *clock.ResultOffset
	q := e.Quality
	if q.Version != 1 || q.Count < 0 || q.Count > min(clock.Frames, maxPages*framesPerPage) ||
		len(e.hashes) != (q.Count+framesPerPage-1)/framesPerPage*sha256.Size || q.Digest != frameDigest(e.hashes) {
		return 0, ErrConflict
	}
	if q.Copied {
		if q.Count != 0 || q.Mean != 0 || q.Worst != (engine.Frame{}) {
			return 0, ErrConflict
		}
	} else if q.Mean < -1 || q.Mean > 1 || q.Worst.Score < -1 || q.Worst.Score > 1 || q.Mean+1e-9 < q.Worst.Score || q.Worst.Ordinal < 0 ||
		q.Worst.Ordinal >= clock.Frames || q.Worst.Time < 0 || (q.Worst.Score < .8) != (q.Count > 0) {
		return 0, ErrConflict
	}
	if q.Copied != e.videoCopied {
		return 0, ErrConflict
	}
	return clock.Frames, nil
}

// Bind regenerated findings to the immutable report and both original file
// hashes. Include the page manifest so media seeks need not decode the report.
func evidenceDigest(source, result, raw, regenerated string, hashes []byte) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00", source, result, raw, regenerated)
	h.Write(hashes)
	return fmt.Sprintf("%x", h.Sum(nil))
}

func prepareEvidence(check ArtifactCheck, raw string, findings []engine.Finding, frames *FramePages, legacy bool) (*preparedEvidence, error) {
	if check.Decision != "verified" && check.Decision != "review" {
		return nil, errFrameEvidence
	}
	p := &preparedEvidence{pages: frames}
	p.Findings = findings
	p.hashes = frames.hashes()
	count, err := p.parse()
	if err != nil || frames.count != p.Quality.Count || frames.last.Ordinal >= count || frames.count != 0 && frames.worst != p.Quality.Worst {
		return nil, errFrameEvidence
	}
	var supplemental string
	if legacy {
		// Confirmation still displays the original removal acknowledgments.
		// Never attach measurements describing a different set of removals.
		before, err := removedStreams(check)
		if err != nil {
			return nil, err
		}
		after, err := removedStreams(ArtifactCheck{Report: findings})
		if err != nil || !slices.Equal(before, after) {
			return nil, ErrConflict
		}
		b, err := json.Marshal(evidenceJSON{Version: 1, Findings: findings})
		if err != nil || len(b) > maxOutputReport {
			return nil, errFrameEvidence
		}
		supplemental = string(b)
		p.regenerated = &supplemental
	}
	p.Digest = evidenceDigest(check.SourceSHA256, check.OutputSHA256, raw, supplemental, p.hashes)
	return p, nil
}

func (e *preparedEvidence) insert(tx *sql.Tx, id int64) error {
	if _, err := tx.Exec(`INSERT INTO review_evidence(artifact_id,digest,regenerated,page_hashes) VALUES(?,?,?,?)`,
		id, e.Digest, e.regenerated, e.hashes); err != nil {
		return err
	}
	if len(e.pages.pages) == 0 {
		return nil
	}
	stmt, err := tx.Prepare(`INSERT INTO review_pages(artifact_id,page,frames) VALUES(?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for i, page := range e.pages.pages {
		if _, err := stmt.Exec(id, i, page); err != nil {
			return err
		}
	}
	return nil
}

func (e *ReviewEvidence) readReport(r reader, id int64) (string, error) {
	var source, result, raw, regenerated string
	var invalid bool
	var sourceSize sql.NullInt64
	err := r.QueryRow(`SELECT c.source_sha256,c.output_sha256,c.report_json,coalesce(e.regenerated,''),coalesce(e.digest,''),e.page_hashes,coalesce(e.invalid,0),
		a.size,f.size
		FROM artifact_checks c LEFT JOIN review_evidence e USING(artifact_id)
		JOIN artifacts a ON a.id=c.artifact_id JOIN jobs j ON j.id=a.job_id
		LEFT JOIN files f ON f.id=j.file_id AND f.revision=j.revision
		WHERE c.artifact_id=? AND c.decision IN ('verified','review')`, id).
		Scan(&source, &result, &raw, &regenerated, &e.Digest, &e.hashes, &invalid, &e.artifactBytes, &sourceSize)
	if err != nil {
		return "", lookup(err)
	}
	if sourceSize.Valid {
		size := sourceSize.Int64
		e.sourceBytes = &size
	} else {
		e.sourceBytes = nil
	}
	if invalid || len(raw) > maxOutputReport || len(regenerated) > maxOutputReport ||
		e.Digest != "" && e.Digest != evidenceDigest(source, result, raw, regenerated, e.hashes) {
		return "", ErrConflict
	}
	if regenerated != "" {
		return regenerated, nil
	}
	return raw, nil
}

func loadReviewEvidence(r reader, id int64) (ReviewEvidence, error) {
	var e ReviewEvidence
	report, err := e.readReport(r, id)
	if err != nil {
		return e, err
	}
	var data evidenceJSON
	if json.Unmarshal([]byte(report), &data) != nil || data.Version != 1 {
		return e, ErrConflict
	}
	if e.Digest == "" {
		if modernEvidence(data.Findings) {
			return e, ErrConflict
		}
		return e, ErrLegacyEvidence
	}
	e.Findings = data.Findings
	if _, err = e.parse(); err != nil {
		return e, err
	}
	// Artifact size always binds. Source size binds whenever the indexed row is
	// still the same revision as the job, without requiring the file to be
	// present/current for historical job reports, recovery or restore.
	if e.artifactBytes != e.afterBytes || e.sourceBytes != nil && *e.sourceBytes != e.beforeBytes {
		return e, ErrConflict
	}
	return e, nil
}

// Modern findings are distinguishable from the pre-analysis legacy report:
// legacy streams carried only tracks (no before/after labels or file sizes)
// and legacy timing carried no playback offsets.
func modernEvidence(findings []engine.Finding) bool {
	for _, f := range findings {
		if f.Status != "pass" {
			continue
		}
		if f.Kind == "quality" && f.Reason == "Measured replacement quality" {
			return true
		}
		var raw map[string]json.RawMessage
		if json.Unmarshal(f.Data, &raw) != nil {
			continue
		}
		switch {
		case f.Kind == "streams" && f.Reason == "Stream selection and metadata":
			for _, key := range []string{"beforeBytes", "afterBytes", "beforeChapters", "afterChapters"} {
				if _, ok := raw[key]; ok {
					return true
				}
			}
		case f.Kind == "timing" && f.Reason == "Decoded video presentations and end match":
			for _, key := range []string{"sourceOffset", "resultOffset"} {
				if _, ok := raw[key]; ok {
					return true
				}
			}
		}
	}
	return false
}

func reviewDigest(r reader, id int64) (string, error) {
	var e ReviewEvidence
	if _, err := e.readReport(r, id); err != nil || e.Digest == "" {
		return "", ErrConflict
	}
	return e.Digest, nil
}

func (s *Store) ReviewDigest(id int64) (string, error) { return reviewDigest(s.db, id) }

func validateReviewEvidence(r reader, id int64, digest string) error {
	e, err := loadReviewEvidence(r, id)
	if err != nil || digest != e.Digest {
		return ErrConflict
	}
	return e.readPages(r, id, 0, e.Quality.Count, nil)
}

func (s *Store) ReviewEvidence(id int64) (ReviewEvidence, error) {
	e, err := loadReviewEvidence(s.db, id)
	if err != nil {
		return ReviewEvidence{}, err
	}
	return e, e.readPages(s.db, id, 0, e.Quality.Count, nil)
}

func (s *Store) AttachReviewEvidence(ctx context.Context, v ChangeSource, reportHash string, findings []engine.Finding, frames *FramePages) (ReviewEvidence, error) {
	id := v.Artifact.ID
	var raw string
	if err := s.db.QueryRow(`SELECT report_json FROM artifact_checks WHERE artifact_id=?`, id).Scan(&raw); err != nil {
		return ReviewEvidence{}, lookup(err)
	}
	p, err := prepareEvidence(v.Check, raw, findings, frames, true)
	if err != nil {
		return ReviewEvidence{}, err
	}
	if p.beforeBytes != v.Current.Size || p.afterBytes != v.Artifact.Size {
		return ReviewEvidence{}, ErrConflict
	}
	err = s.write(func(tx *sql.Tx) error {
		pending, err := pendingReplacement(tx, id)
		if err != nil {
			return err
		}
		live, err := loadChange(tx, id, 0)
		if err != nil || !pending || live.reportHash != reportHash || live.AttemptID != v.AttemptID || live.JobID != v.JobID ||
			live.Check.SourceSHA256 != v.Check.SourceSHA256 || live.Check.OutputSHA256 != v.Check.OutputSHA256 {
			return ErrConflict
		}
		if _, err := loadReviewEvidence(tx, id); !errors.Is(err, ErrLegacyEvidence) {
			return ErrConflict
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := p.insert(tx, id); err != nil {
			return err
		}
		return ctx.Err()
	})
	if err != nil {
		return ReviewEvidence{}, err
	}
	return p.ReviewEvidence, nil
}
