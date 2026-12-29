package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"conduit/internal/engine"
	"conduit/internal/protocol"
)

func addReviewEvidence(t *testing.T, e FinishEvidence) FinishEvidence {
	t.Helper()
	return withReviewFrames(e, &FramePages{})
}

func withReviewFrames(e FinishEvidence, p *FramePages) FinishEvidence {
	return withReviewFramesState(e, p, p.count == 0)
}

// withReviewFramesState builds one canonical producer mapping using the
// fixture's 32-byte source and 17-byte result and an action matching whether
// the primary video was copied.
func withReviewFramesState(e FinishEvidence, p *FramePages, copied bool) FinishEvidence {
	return withReviewFramesTracks(e, p, copied)
}

func withReviewFramesTracks(e FinishEvidence, p *FramePages, copied bool, extra ...string) FinishEvidence {
	return withReviewMapping(e, p, copied, reviewMapping(copied, extra...))
}

func withReviewMapping(e FinishEvidence, p *FramePages, copied bool, mapping string) FinishEvidence {
	e.Checks = maps.Clone(e.Checks)
	c := e.Checks["convert"]
	q := engine.Quality{Version: 1, Digest: p.Digest(), Count: p.count, Copied: copied, Worst: p.worst}
	if !copied {
		q.Mean = .86
		if p.count == 0 {
			q.Mean = .93
			q.Worst = engine.Frame{Score: .8}
		}
	}
	c.Report = append(c.Report,
		engine.Finding{Step: "convert", Kind: "quality", Status: "pass", Reason: "Measured replacement quality", Data: json.RawMessage(encode(q))},
		engine.Finding{Step: "convert", Kind: "timing", Status: "pass", Reason: "Decoded video presentations and end match", Data: json.RawMessage(`{"frames":1000000,"sourceOffset":0.01,"resultOffset":0}`)},
		engine.Finding{Step: "convert", Kind: "streams", Status: "pass", Reason: "Stream selection and metadata", Data: json.RawMessage(mapping)},
	)
	e.Frames = map[string]*FramePages{"convert": p}
	e.Checks["convert"] = c
	e.Server = c.Report
	return e
}

func reviewMapping(copied bool, extra ...string) string {
	action := "encode"
	if copied {
		action = "copy"
	}
	primary := fmt.Sprintf(`{"index":0,"outputIndex":0,"kind":"video","action":%q,"reason":"Primary video","before":{"index":0,"codec":"h264"},"after":{"index":0,"codec":"h264"},"beforeBytes":20,"afterBytes":17}`, action)
	tracks := append([]string{primary}, extra...)
	return fmt.Sprintf(`{"beforeBytes":32,"afterBytes":17,"beforeChapters":0,"afterChapters":0,"tracks":[%s]}`, strings.Join(tracks, ","))
}

func replaceReviewMapping(e FinishEvidence, mapping string) FinishEvidence {
	e.Checks = maps.Clone(e.Checks)
	c := e.Checks["convert"]
	c.Report = slices.Clone(c.Report)
	for i := range c.Report {
		if c.Report[i].Kind == "streams" && c.Report[i].Status == "pass" && c.Report[i].Reason == "Stream selection and metadata" {
			c.Report[i].Data = json.RawMessage(mapping)
		}
	}
	e.Checks["convert"] = c
	e.Server = c.Report
	return e
}

func duplicateFinding(e FinishEvidence, kind string) FinishEvidence {
	e.Checks = maps.Clone(e.Checks)
	c := e.Checks["convert"]
	c.Report = slices.Clone(c.Report)
	for _, f := range c.Report {
		if f.Kind == kind && f.Status == "pass" {
			c.Report = append(c.Report, f)
			break
		}
	}
	e.Checks["convert"] = c
	e.Server = c.Report
	return e
}

func TestReviewFramesAtThreshold(t *testing.T) {
	p := &FramePages{}
	e := withReviewFramesState(verifiedEvidence(), p, false)
	q := engine.Quality{Version: 1, Mean: .93, Worst: engine.Frame{Score: .8}, Digest: p.Digest()}
	s, f, w := fixture(t)
	id := reviewArtifactsWithFrames(t, s, f, w, e)
	stored := must(s.ReviewEvidence(id))
	if stored.Quality != q || stored.Quality.Copied {
		t.Fatalf("zero dips confused with copied video: %+v", stored.Quality)
	}
	if page := must(s.ReviewFrames(id, stored.Digest, 0, 5)); page.Total != 0 || page.Items == nil {
		t.Fatalf("wrong threshold page: %+v", page)
	}
}

func reviewArtifactsWithFrames(t *testing.T, s *Store, f File, w engine.Workflow, e FinishEvidence) int64 {
	t.Helper()
	job := must(s.Enqueue(f.ID, w.ID))
	worker := register(t, s, "review", "h264")
	r := protocol.Report{Session: worker, Token: must(s.Claim(worker, ample())).Token}
	ok(t, s.Finish(r, []Artifact{{Step: "convert", Path: "out", Size: 17, Replaceable: true}}, e))
	return must(s.JobReport(job)).Artifacts[0].ID
}

func TestReviewRejectsIncompleteCollection(t *testing.T) {
	var p FramePages
	if p.Add(engine.Frame{Score: .8}) == nil {
		t.Fatal("included threshold tie")
	}
	ok(t, p.Add(engine.Frame{Ordinal: 7, Time: .68, Score: .72}))
	if p.Add(engine.Frame{Ordinal: 7, Time: .77, Score: .71}) == nil {
		t.Fatal("duplicate ordinal accepted")
	}
	e := withReviewFrames(verifiedEvidence(), &p)
	ok(t, p.Add(engine.Frame{Ordinal: 8, Time: .81, Score: .71}))
	if c := must(prepareReports(protocol.Report{}, e)).checks["convert"]; c.Decision != "ineligible" || c.review != nil {
		t.Fatal("mismatched summary and frame sequence eligible")
	}
	full := FramePages{count: maxPages * framesPerPage}
	ok(t, full.Add(engine.Frame{Ordinal: full.count, Time: 1, Score: .7}))
	e = withReviewFrames(verifiedEvidence(), &full)
	if c := must(prepareReports(protocol.Report{}, e)).checks["convert"]; c.Decision != "ineligible" || c.review != nil {
		t.Fatal("oversized collection eligible")
	}
}

func TestReviewFramesFencedAndPaged(t *testing.T) {
	s, f, w := fixture(t)
	job := must(s.Enqueue(f.ID, w.ID))
	worker := register(t, s, "review", "h264")
	r := protocol.Report{Session: worker, Token: must(s.Claim(worker, ample())).Token}
	p := &FramePages{}
	frame := func(i int) engine.Frame {
		return engine.Frame{Ordinal: i * 2, Time: float64(i) * .077, Score: .7999999999}
	}
	for i := range 17*framesPerPage + 1 {
		ok(t, p.Add(frame(i)))
	}
	e := withReviewFrames(verifiedEvidence(), p)
	out := []Artifact{{Step: "convert", Path: "out", Size: 17, Replaceable: true}}
	stale := r
	stale.Token = "expired"
	if err := s.Finish(stale, out, e); !errors.Is(err, ErrLease) {
		t.Fatal(err)
	}
	var pages int
	ok(t, s.db.QueryRow(`SELECT count(*) FROM review_pages`).Scan(&pages))
	if pages != 0 {
		t.Fatal("stale lease published frame records")
	}
	ok(t, s.Finish(r, out, e))
	id := must(s.JobReport(job)).Artifacts[0].ID
	var seq int
	var name, path string
	ok(t, s.db.QueryRow(`PRAGMA database_list`).Scan(&seq, &name, &path))
	ok(t, s.Close())
	db := must(Open(path, s.registry))
	defer db.Close()
	stored := must(db.ReviewEvidence(id))
	if stored.Quality.Worst != frame(0) || stored.SourceOffset != .01 || stored.Quality.Count != p.count {
		t.Fatalf("wrong summary: %+v", stored)
	}
	for _, offset := range []int{0, framesPerPage - 1, p.count - 1, p.count} {
		page := must(db.ReviewFrames(id, stored.Digest, offset, 3))
		if page.Total != p.count || page.Items == nil || len(page.Items) != min(3, p.count-offset) {
			t.Fatalf("wrong pagination: %+v", page)
		}
		for i, got := range page.Items {
			if got != frame(offset+i) {
				t.Fatalf("wrong frame at %d: %+v", offset+i, got)
			}
		}
	}
	must(db.db.Exec(`UPDATE review_pages SET frames=zeroblob(length(frames)) WHERE page=1`))
	if _, err := db.ReviewDigest(id); !errors.Is(err, ErrConflict) {
		t.Fatal("media handle remained valid after evidence changed")
	}
	// Even damage not signaled by the trigger must fail the page hashes.
	must(db.db.Exec(`UPDATE review_evidence SET invalid=0`))
	if _, err := db.ReviewFrames(id, stored.Digest, framesPerPage-1, 2); !errors.Is(err, ErrConflict) {
		t.Fatal("served a corrupt page")
	}
	if validateReviewEvidence(db.db, id, stored.Digest) == nil {
		t.Fatal("corrupt evidence allowed installation")
	}
	must(db.db.Exec(`DELETE FROM review_pages WHERE page=1`))
	must(db.db.Exec(`UPDATE review_evidence SET invalid=0`))
	if _, err := db.ReviewEvidence(id); !errors.Is(err, ErrConflict) {
		t.Fatal("missing frames treated as complete")
	}
	must(db.db.Exec(`DELETE FROM review_evidence`))
	if _, err := db.ReviewEvidence(id); !errors.Is(err, ErrConflict) {
		t.Fatal("missing manifest treated as legacy")
	}
}

const (
	audioCopy     = `{"index":1,"outputIndex":1,"kind":"audio","action":"copy","reason":"Selected audio language","before":{"index":1,"codec":"pcm_s16le"},"after":{"index":1,"codec":"pcm_s16le"}}`
	attachment    = `{"index":5,"outputIndex":5,"kind":"attachment","action":"copy","reason":"Preserve extra stream","before":{"index":5,"codec":""},"after":{"index":5,"codec":""}}`
	audioMix      = `{"index":1,"outputIndex":2,"kind":"audio","action":"mix","reason":"Add stereo copy","before":{"index":1,"codec":"pcm_s16le"},"after":{"index":2,"codec":"aac"}}`
	audioDrop     = `{"index":7,"kind":"audio","action":"drop","reason":"Audio outside selection","before":{"index":7,"codec":"aac"}}`
	audioCopy2    = `{"index":1,"outputIndex":2,"kind":"audio","action":"copy","reason":"Selected audio language","before":{"index":1,"codec":"pcm_s16le"},"after":{"index":2,"codec":"pcm_s16le"}}`
	audioOut0     = `{"index":2,"outputIndex":0,"kind":"audio","action":"copy","reason":"Selected audio language","before":{"index":2,"codec":"aac"},"after":{"index":0,"codec":"aac"}}`
	dropOut       = `{"index":7,"outputIndex":3,"kind":"audio","action":"drop","reason":"Audio outside selection","before":{"index":7,"codec":"aac"},"after":{"index":3,"codec":"aac"}}`
	dropAfter     = `{"index":7,"kind":"audio","action":"drop","reason":"Audio outside selection","before":{"index":7,"codec":"aac"},"after":{"index":3,"codec":"aac"}}`
	noAfter       = `{"index":1,"outputIndex":1,"kind":"audio","action":"copy","reason":"Selected audio language","before":{"index":1,"codec":"aac"}}`
	mixVideo      = `{"index":1,"outputIndex":1,"kind":"video","action":"mix","reason":"Add stereo copy","before":{"index":1,"codec":"h264"},"after":{"index":1,"codec":"h264"}}`
	convertAudio  = `{"index":1,"outputIndex":1,"kind":"audio","action":"convert","reason":"Subtitle container compatibility","before":{"index":1,"codec":"aac"},"after":{"index":1,"codec":"mov_text"}}`
	encodeAudio   = `{"index":1,"outputIndex":1,"kind":"audio","action":"encode","reason":"Primary video","before":{"index":1,"codec":"aac"},"after":{"index":1,"codec":"aac"}}`
	secondPrimary = `{"index":1,"outputIndex":1,"kind":"video","action":"copy","reason":"Primary video","before":{"index":1,"codec":"h264"},"after":{"index":1,"codec":"h264"}}`
)

func TestReviewMeasurementIntegrity(t *testing.T) {
	base := func() FinishEvidence {
		return withReviewFramesState(verifiedEvidence(), &FramePages{}, true)
	}
	encoded := func() FinishEvidence {
		return withReviewFramesState(verifiedEvidence(), &FramePages{}, false)
	}
	cases := []struct {
		name  string
		build func() FinishEvidence
		valid bool
	}{
		{"copy mix and drop", func() FinishEvidence {
			return withReviewMapping(verifiedEvidence(), &FramePages{}, true, reviewMapping(true, audioCopy, audioMix, audioDrop))
		}, true},
		{"attachment with empty codec", func() FinishEvidence {
			return withReviewMapping(verifiedEvidence(), &FramePages{}, true, reviewMapping(true, attachment))
		}, true},
		{"duplicate timing", func() FinishEvidence { return duplicateFinding(base(), "timing") }, false},
		{"duplicate mapping", func() FinishEvidence { return duplicateFinding(base(), "streams") }, false},
		{"duplicate quality", func() FinishEvidence { return duplicateFinding(base(), "quality") }, false},
		{"unknown action", func() FinishEvidence {
			return replaceReviewMapping(base(), strings.Replace(reviewMapping(true), `"action":"copy"`, `"action":"transcode"`, 1))
		}, false},
		{"empty kind", func() FinishEvidence {
			return replaceReviewMapping(base(), strings.Replace(reviewMapping(true), `"kind":"video"`, `"kind":""`, 1))
		}, false},
		{"empty reason", func() FinishEvidence {
			return replaceReviewMapping(base(), strings.Replace(reviewMapping(true), `"reason":"Primary video"`, `"reason":""`, 1))
		}, false},
		{"empty codec", func() FinishEvidence {
			return replaceReviewMapping(base(), strings.Replace(reviewMapping(true), `"codec":"h264"`, `"codec":""`, 1))
		}, false},
		{"before label index", func() FinishEvidence {
			return replaceReviewMapping(base(), strings.Replace(reviewMapping(true), `"before":{"index":0`, `"before":{"index":9`, 1))
		}, false},
		{"after label index", func() FinishEvidence {
			return replaceReviewMapping(base(), strings.Replace(reviewMapping(true), `"after":{"index":0`, `"after":{"index":9`, 1))
		}, false},
		{"negative index", func() FinishEvidence {
			return replaceReviewMapping(base(), strings.Replace(reviewMapping(true), `"index":0,"outputIndex":0`, `"index":-1,"outputIndex":0`, 1))
		}, false},
		{"negative output index", func() FinishEvidence {
			return replaceReviewMapping(base(), strings.Replace(reviewMapping(true), `"outputIndex":0`, `"outputIndex":-1`, 1))
		}, false},
		{"duplicate output index", func() FinishEvidence {
			return withReviewMapping(verifiedEvidence(), &FramePages{}, true, reviewMapping(true, audioOut0))
		}, false},
		{"negative chapters", func() FinishEvidence {
			return replaceReviewMapping(base(), strings.Replace(reviewMapping(true), `"beforeChapters":0`, `"beforeChapters":-1`, 1))
		}, false},
		{"missing chapters", func() FinishEvidence {
			return replaceReviewMapping(base(), strings.Replace(reviewMapping(true), `,"beforeChapters":0`, ``, 1))
		}, false},
		{"zero before bytes", func() FinishEvidence {
			return replaceReviewMapping(base(), strings.Replace(reviewMapping(true), `"beforeBytes":32`, `"beforeBytes":0`, 1))
		}, false},
		{"missing after bytes", func() FinishEvidence {
			return replaceReviewMapping(base(), strings.Replace(reviewMapping(true), `,"afterBytes":17`, ``, 1))
		}, false},
		{"empty tracks", func() FinishEvidence {
			return replaceReviewMapping(base(), `{"beforeBytes":32,"afterBytes":17,"beforeChapters":0,"afterChapters":0,"tracks":[]}`)
		}, false},
		{"drop with output", func() FinishEvidence {
			return withReviewMapping(verifiedEvidence(), &FramePages{}, true, reviewMapping(true, dropOut))
		}, false},
		{"drop with after", func() FinishEvidence {
			return withReviewMapping(verifiedEvidence(), &FramePages{}, true, reviewMapping(true, dropAfter))
		}, false},
		{"non-drop missing after", func() FinishEvidence {
			return withReviewMapping(verifiedEvidence(), &FramePages{}, true, reviewMapping(true, noAfter))
		}, false},
		{"mix on video", func() FinishEvidence {
			return withReviewMapping(verifiedEvidence(), &FramePages{}, true, reviewMapping(true, mixVideo))
		}, false},
		{"convert on audio", func() FinishEvidence {
			return withReviewMapping(verifiedEvidence(), &FramePages{}, true, reviewMapping(true, convertAudio))
		}, false},
		{"encode on audio", func() FinishEvidence {
			return withReviewMapping(verifiedEvidence(), &FramePages{}, true, reviewMapping(true, encodeAudio))
		}, false},
		{"duplicate primary", func() FinishEvidence {
			return withReviewMapping(verifiedEvidence(), &FramePages{}, true, reviewMapping(true, secondPrimary))
		}, false},
		{"missing primary", func() FinishEvidence {
			return withReviewMapping(verifiedEvidence(), &FramePages{}, true, `{"beforeBytes":32,"afterBytes":17,"beforeChapters":0,"afterChapters":0,"tracks":[`+audioCopy+`]}`)
		}, false},
		{"duplicate audio source", func() FinishEvidence {
			return withReviewMapping(verifiedEvidence(), &FramePages{}, true, reviewMapping(true, audioCopy, audioCopy2))
		}, false},
		{"mix without retained copy", func() FinishEvidence {
			return withReviewMapping(verifiedEvidence(), &FramePages{}, true, reviewMapping(true, audioMix))
		}, false},
		{"copied quality encode mapping", func() FinishEvidence {
			return replaceReviewMapping(base(), reviewMapping(false))
		}, false},
		{"encoded quality copy mapping", func() FinishEvidence {
			return replaceReviewMapping(encoded(), reviewMapping(true))
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := must(prepareReports(protocol.Report{}, tc.build())).checks["convert"]
			if tc.valid {
				if c.Decision != "verified" || c.review == nil {
					t.Fatalf("valid mapping rejected: %+v", c.Decision)
				}
			} else if c.Decision != "ineligible" || c.review != nil {
				t.Fatalf("invalid mapping produced a review: %+v", c.Decision)
			}
		})
	}

	t.Run("finish binds source and output sizes", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			mapping string
			outSize int64
		}{
			{"source", strings.Replace(reviewMapping(true), `"beforeBytes":32`, `"beforeBytes":20`, 1), 17},
			{"output", strings.Replace(reviewMapping(true), `"afterBytes":17`, `"afterBytes":18`, 1), 17},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s, f, w := fixture(t)
				job := must(s.Enqueue(f.ID, w.ID))
				worker := register(t, s, "review", "h264")
				r := protocol.Report{Session: worker, Token: must(s.Claim(worker, ample())).Token}
				e := replaceReviewMapping(base(), tc.mapping)
				ok(t, s.Finish(r, []Artifact{{Step: "convert", Path: "out", Size: tc.outSize, Replaceable: true}}, e))
				id := must(s.JobReport(job)).Artifacts[0].ID
				var decision string
				var replaceable bool
				ok(t, s.db.QueryRow(`SELECT decision FROM artifact_checks WHERE artifact_id=?`, id).Scan(&decision))
				ok(t, s.db.QueryRow(`SELECT replaceable FROM artifacts WHERE id=?`, id).Scan(&replaceable))
				var reviews, pages int
				ok(t, s.db.QueryRow(`SELECT count(*) FROM review_evidence`).Scan(&reviews))
				ok(t, s.db.QueryRow(`SELECT count(*) FROM review_pages`).Scan(&pages))
				if decision != "ineligible" || replaceable || reviews != 0 || pages != 0 {
					t.Fatalf("mismatched bytes stayed eligible: %s %v %d %d", decision, replaceable, reviews, pages)
				}
				if _, _, _, err := s.PendingReplacement(id); !errors.Is(err, ErrConflict) {
					t.Fatalf("mismatched evidence produced replacement: %v", err)
				}
				if _, err := s.ReviewEvidence(id); err == nil {
					t.Fatal("mismatched evidence produced a review")
				}
			})
		}
	})

	t.Run("malformed evidence cannot produce a review", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			e    FinishEvidence
		}{
			{"invalid mapping", replaceReviewMapping(base(), strings.Replace(reviewMapping(true), `"action":"copy"`, `"action":"transcode"`, 1))},
			{"duplicate timing", duplicateFinding(base(), "timing")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s, f, w := fixture(t)
				job := must(s.Enqueue(f.ID, w.ID))
				worker := register(t, s, "review", "h264")
				r := protocol.Report{Session: worker, Token: must(s.Claim(worker, ample())).Token}
				ok(t, s.Finish(r, []Artifact{{Step: "convert", Path: "out", Size: 17, Replaceable: true}}, tc.e))
				id := must(s.JobReport(job)).Artifacts[0].ID
				var decision string
				var replaceable bool
				var reviews, pages int
				ok(t, s.db.QueryRow(`SELECT decision FROM artifact_checks WHERE artifact_id=?`, id).Scan(&decision))
				ok(t, s.db.QueryRow(`SELECT replaceable FROM artifacts WHERE id=?`, id).Scan(&replaceable))
				ok(t, s.db.QueryRow(`SELECT count(*) FROM review_evidence WHERE artifact_id=?`, id).Scan(&reviews))
				ok(t, s.db.QueryRow(`SELECT count(*) FROM review_pages WHERE artifact_id=?`, id).Scan(&pages))
				if decision != "ineligible" || replaceable || reviews != 0 || pages != 0 {
					t.Fatalf("malformed evidence produced review: %s %v %d %d", decision, replaceable, reviews, pages)
				}
				if _, _, _, err := s.PendingReplacement(id); !errors.Is(err, ErrConflict) {
					t.Fatalf("malformed evidence produced replacement: %v", err)
				}
			})
		}
	})

	t.Run("missing modern evidence never looks legacy", func(t *testing.T) {
		s, f, w := fixture(t)
		id := reviewArtifactsWithFrames(t, s, f, w, base())
		var raw string
		ok(t, s.db.QueryRow(`SELECT report_json FROM artifact_checks WHERE artifact_id=?`, id).Scan(&raw))
		must(s.db.Exec(`DELETE FROM review_evidence WHERE artifact_id=?`, id))
		var data evidenceJSON
		ok(t, json.Unmarshal([]byte(raw), &data))
		kept := data.Findings[:0]
		for _, finding := range data.Findings {
			if finding.Kind == "quality" && finding.Reason == "Measured replacement quality" {
				continue
			}
			kept = append(kept, finding)
		}
		data.Findings = kept
		updated, err := json.Marshal(data)
		ok(t, err)
		must(s.db.Exec(`UPDATE artifact_checks SET report_json=? WHERE artifact_id=?`, string(updated), id))
		if _, err := s.ReviewEvidence(id); !errors.Is(err, ErrConflict) {
			t.Fatalf("modern evidence without manifest treated as legacy: %v", err)
		}
		for i := range data.Findings {
			if data.Findings[i].Kind == "streams" || data.Findings[i].Kind == "timing" {
				data.Findings[i].Data = nil
			}
		}
		legacy, err := json.Marshal(data)
		ok(t, err)
		must(s.db.Exec(`UPDATE artifact_checks SET report_json=? WHERE artifact_id=?`, string(legacy), id))
		if _, err := s.ReviewEvidence(id); !errors.Is(err, ErrLegacyEvidence) {
			t.Fatalf("true legacy report not recognized: %v", err)
		}
	})

	t.Run("ineligible conversion stays ineligible", func(t *testing.T) {
		s, f, w := fixture(t)
		job := must(s.Enqueue(f.ID, w.ID))
		worker := register(t, s, "review", "h264")
		r := protocol.Report{Session: worker, Token: must(s.Claim(worker, ample())).Token}
		e := base()
		c := e.Checks["convert"]
		c.Decision = "ineligible"
		e.Checks["convert"] = c
		ok(t, s.Finish(r, []Artifact{{Step: "convert", Path: "out", Size: 17, Replaceable: true}}, e))
		id := must(s.JobReport(job)).Artifacts[0].ID
		var decision string
		var replaceable bool
		var reviews int
		ok(t, s.db.QueryRow(`SELECT decision FROM artifact_checks WHERE artifact_id=?`, id).Scan(&decision))
		ok(t, s.db.QueryRow(`SELECT replaceable FROM artifacts WHERE id=?`, id).Scan(&replaceable))
		ok(t, s.db.QueryRow(`SELECT count(*) FROM review_evidence`).Scan(&reviews))
		if decision != "ineligible" || replaceable || reviews != 0 {
			t.Fatalf("ineligible conversion became installable: %s %v %d", decision, replaceable, reviews)
		}
	})

	t.Run("backfill binds source and output sizes", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			mapping string
		}{
			{"source", strings.Replace(reviewMapping(true), `"beforeBytes":32`, `"beforeBytes":20`, 1)},
			{"output", strings.Replace(reviewMapping(true), `"afterBytes":17`, `"afterBytes":18`, 1)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s, f, w := fixture(t)
				id := reviewArtifactsWithFrames(t, s, f, w, verifiedEvidence())
				v, hash, _, err := s.PendingReplacement(id)
				ok(t, err)
				fresh := replaceReviewMapping(base(), tc.mapping)
				if _, err := s.AttachReviewEvidence(t.Context(), v, hash, fresh.Server, fresh.Frames["convert"]); !errors.Is(err, ErrConflict) {
					t.Fatalf("mismatched backfill accepted: %v", err)
				}
				if _, err := s.ReviewEvidence(id); !errors.Is(err, ErrLegacyEvidence) {
					t.Fatalf("mismatched backfill attached: %v", err)
				}
			})
		}
	})

	t.Run("loading complete evidence verifies sizes", func(t *testing.T) {
		s, f, w := fixture(t)
		id := reviewArtifactsWithFrames(t, s, f, w, base())
		stored := must(s.ReviewEvidence(id))
		must(s.db.Exec(`UPDATE artifacts SET size=18 WHERE id=?`, id))
		if _, err := s.ReviewEvidence(id); !errors.Is(err, ErrConflict) {
			t.Fatalf("artifact size mismatch accepted: %v", err)
		}
		if err := validateReviewEvidence(s.db, id, stored.Digest); !errors.Is(err, ErrConflict) {
			t.Fatalf("artifact size mismatch allowed installation: %v", err)
		}
		must(s.db.Exec(`UPDATE artifacts SET size=17 WHERE id=?`, id))
		must(s.db.Exec(`UPDATE files SET size=33 WHERE id=?`, f.ID))
		if _, err := s.ReviewEvidence(id); !errors.Is(err, ErrConflict) {
			t.Fatalf("source size mismatch accepted: %v", err)
		}
		must(s.db.Exec(`UPDATE files SET size=32 WHERE id=?`, f.ID))
		// A changed current source revision or absence must not hide a
		// historical job report; only a same-revision size binds.
		must(s.db.Exec(`UPDATE files SET revision='changed' WHERE id=?`, f.ID))
		if _, err := s.ReviewEvidence(id); err != nil {
			t.Fatalf("historical evidence required a current source: %v", err)
		}
		must(s.db.Exec(`UPDATE files SET revision=?,present=0 WHERE id=?`, f.Revision, f.ID))
		if _, err := s.ReviewEvidence(id); err != nil {
			t.Fatalf("absent source hid historical evidence: %v", err)
		}
	})

	t.Run("post reservation report and page changes block exchange", func(t *testing.T) {
		s, f, w := fixture(t)
		p := &FramePages{}
		ok(t, p.Add(engine.Frame{Ordinal: 0, Time: .5, Score: .7}))
		id := reviewArtifactsWithFrames(t, s, f, w, withReviewFramesState(verifiedEvidence(), p, false))
		item := must(s.PreviewChange("install", id))
		item.OldIdentity, item.NewIdentity, item.NewRevision, item.MetadataJSON = "old", "new", "v2", "{}"
		rev := must(s.SaveInstallReview("owner", item, must(s.ReviewDigest(id)), ample().Stage))
		batch := must(s.StartBatch("owner", rev.ReviewID, nil, ample().Stage))
		var original string
		ok(t, s.db.QueryRow(`SELECT report_json FROM artifact_checks WHERE artifact_id=?`, id).Scan(&original))
		must(s.db.Exec(`UPDATE artifact_checks SET report_json=json_set(report_json,'$.findings[1].reason','changed') WHERE artifact_id=?`, id))
		if !errors.Is(s.RecheckChange(batch.Items[0]), ErrConflict) {
			t.Fatal("report change after reservation allowed exchange")
		}
		must(s.db.Exec(`UPDATE artifact_checks SET report_json=? WHERE artifact_id=?`, original, id))
		ok(t, s.RecheckChange(batch.Items[0]))
		must(s.db.Exec(`UPDATE review_pages SET frames=zeroblob(length(frames)) WHERE artifact_id=? AND page=0`, id))
		must(s.db.Exec(`UPDATE review_evidence SET invalid=0 WHERE artifact_id=?`, id))
		if !errors.Is(s.RecheckChange(batch.Items[0]), ErrConflict) {
			t.Fatal("page change after reservation allowed exchange")
		}
	})
}

func TestReviewEvidenceLegacySnapshot(t *testing.T) {
	s, f, w := fixture(t)
	id := reviewArtifactsWithFrames(t, s, f, w, verifiedEvidence())
	v, hash, _, err := s.PendingReplacement(id)
	ok(t, err)
	fresh := addReviewEvidence(t, verifiedEvidence())
	attach := func(ctx context.Context, reportHash string) error {
		_, err := s.AttachReviewEvidence(ctx, v, reportHash, fresh.Server, fresh.Frames["convert"])
		return err
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(attach(ctx, hash), context.Canceled) || !errors.Is(attach(t.Context(), strings.Repeat("0", 64)), ErrConflict) {
		t.Fatal("cancelled or stale validation attached evidence")
	}
	if _, err := s.ReviewEvidence(id); !errors.Is(err, ErrLegacyEvidence) {
		t.Fatal(err)
	}
	ok(t, attach(t.Context(), hash))
	stored := must(s.ReviewEvidence(id))
	page := must(s.ReviewFrames(id, stored.Digest, 0, 2))
	if !stored.Quality.Copied || page.Total != 0 || page.Items == nil || len(page.Items) != 0 {
		t.Fatal("wrong copied-video summary")
	}
	if attach(t.Context(), hash) == nil || must(s.PreviewChange("install", id)).ReportHash != hash {
		t.Fatal("rewrote historical report or regenerated twice")
	}
}
