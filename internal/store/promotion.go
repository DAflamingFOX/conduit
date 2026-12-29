package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// changeSnapshot keeps the job inputs distinct from the current index. In
// particular, validation after an exchange needs the original review metadata.
type changeSnapshot struct {
	ChangeSource
	analysisID int64
	reportHash string
	blocked    string
	indexed    bool
	current    bool
	single     bool
	managed    bool
	sampled    bool
}

func loadChange(r reader, id, reservation int64) (changeSnapshot, error) {
	var v changeSnapshot
	var meta, live, definition, report string
	var generation int64
	err := r.QueryRow(`SELECT j.id,coalesce(t.id,0),f.id,f.library_id,f.path,j.revision,j.metadata,w.definition,
		f.size,f.modified,f.revision,f.metadata,l.generation,a.id,a.step,a.path,a.size,a.replaceable,a.replaced,
		coalesce(c.source_sha256,''),coalesce(c.output_sha256,''),coalesce(c.decision,'unavailable'),coalesce(c.report_json,'{}'),
		coalesce(ai.analysis_id,0),NOT l.archived AND f.present,NOT wf.archived AND wf.version=j.version,
		(SELECT count(*) FROM artifacts WHERE job_id=j.id)=1,coalesce(ar.sampled,0),
		EXISTS(SELECT 1 FROM managed_revisions m WHERE m.file_id=f.id AND m.revision=f.revision AND m.digest=c.output_sha256
			AND (m.artifact_id=a.id OR m.kind='restore')),
		CASE WHEN j.status!='succeeded' OR ar.attempt_id IS NULL OR c.artifact_id IS NULL THEN 'No independent validation report'
		WHEN a.retired THEN 'Staged output already retired'
		WHEN EXISTS(SELECT 1 FROM safety_holds) THEN 'Safety hold active'
		WHEN l.scanning THEN 'Library scan in progress'
		WHEN f.managed_conflict THEN 'Managed file identity conflict'
		WHEN EXISTS(SELECT 1 FROM jobs WHERE file_id=f.id AND finished=0) THEN 'File has active jobs'
		WHEN EXISTS(SELECT 1 FROM pending_changes WHERE file_id=f.id AND id<>?) THEN 'File has an unsettled change'
		ELSE '' END
		FROM artifacts a JOIN jobs j ON j.id=a.job_id JOIN files f ON f.id=j.file_id JOIN libraries l ON l.id=f.library_id
		JOIN workflow_versions w ON w.workflow_id=j.workflow_id AND w.version=j.version JOIN workflows wf ON wf.id=j.workflow_id
		LEFT JOIN attempts t ON t.job_id=j.id AND t.status='succeeded' LEFT JOIN attempt_reports ar ON ar.attempt_id=t.id
		LEFT JOIN artifact_checks c ON c.artifact_id=a.id LEFT JOIN analysis_items ai ON ai.job_id=j.id WHERE a.id=?`, reservation, id).
		Scan(&v.JobID, &v.AttemptID, &v.Source.ID, &v.Source.LibraryID, &v.Source.Path, &v.Source.Revision, &meta, &definition,
			&v.Current.Size, &v.Current.Modified, &v.Current.Revision, &live, &generation, &v.Artifact.ID, &v.Artifact.Step, &v.Artifact.Path,
			&v.Artifact.Size, &v.Artifact.Replaceable, &v.Artifact.Replaced, &v.Check.SourceSHA256, &v.Check.OutputSHA256, &v.Check.Decision,
			&report, &v.analysisID, &v.indexed, &v.current, &v.single, &v.sampled, &v.managed, &v.blocked)
	if err != nil {
		return v, lookup(err)
	}
	v.Current.ID, v.Current.LibraryID, v.Current.Path = v.Source.ID, v.Source.LibraryID, v.Source.Path
	if err := json.Unmarshal([]byte(meta), &v.Source.Metadata); err != nil {
		return v, err
	}
	if err := json.Unmarshal([]byte(live), &v.Current.Metadata); err != nil {
		return v, err
	}
	if err := json.Unmarshal([]byte(definition), &v.Workflow); err != nil {
		return v, err
	}
	if v.Source.Revision == v.Current.Revision {
		v.Source.Size, v.Source.Modified = v.Current.Size, v.Current.Modified
	} else {
		v.Source.Size, _ = strconv.ParseInt(v.Source.Metadata["file.size"], 10, 64)
		v.Source.Modified, _ = strconv.ParseInt(v.Source.Metadata["file.modified"], 10, 64)
	}
	var evidence evidenceJSON
	if err := json.Unmarshal([]byte(report), &evidence); err != nil {
		return v, err
	}
	v.Check.Report = evidence.Findings
	if v.blocked == "" && (evidence.Version != 1 || len(evidence.Findings) == 0 || !digestValid(v.Check.SourceSHA256) || !digestValid(v.Check.OutputSHA256)) {
		v.blocked = "Incomplete server evidence"
	}
	// Bind even a same-revision rescan and the exact validated input, output
	// path, graph and report. No mutable client fields enter this fingerprint.
	h := sha256.New()
	fmt.Fprintf(h, "%d\x00%d\x00", v.JobID, v.AttemptID)
	fmt.Fprintf(h, "%d\x00%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00%s", generation, v.Current.Revision, live, meta, definition, v.Artifact.Path, v.Artifact.Step, v.Check.Decision, report)
	v.reportHash = fmt.Sprintf("%x", h.Sum(nil))
	install, err := scanChange(r.QueryRow(`SELECT `+changeColumns+` FROM file_changes WHERE artifact_id=? AND action='install' AND phase='committed'`, id))
	if err == nil {
		v.Install = &install
	} else if !errors.Is(err, sql.ErrNoRows) {
		return v, err
	}
	return v, nil
}

func (s *Store) ChangeSource(artifactID int64) (ChangeSource, error) {
	v, err := loadChange(s.db, artifactID, 0)
	return v.ChangeSource, err
}

func (s *Store) PreviewChange(action string, artifactID int64) (ChangeItem, error) {
	return previewChange(s.db, action, artifactID, 0, s.millis())
}

func removedStreams(check ArtifactCheck) ([]int, error) {
	removed := []int{}
	for _, f := range check.Report {
		if f.Kind != "streams" || f.Status != "pass" || len(f.Data) == 0 {
			continue
		}
		var data struct {
			Tracks []struct {
				Index  int
				Action string
			}
		}
		if err := json.Unmarshal(f.Data, &data); err != nil {
			return nil, err
		}
		for _, track := range data.Tracks {
			if track.Action == "drop" {
				removed = append(removed, track.Index)
			}
		}
	}
	return removed, nil
}

func previewChange(r reader, action string, artifactID, reservation, now int64) (ChangeItem, error) {
	v, err := loadChange(r, artifactID, reservation)
	if err != nil {
		return ChangeItem{}, err
	}
	i := ChangeItem{ArtifactID: artifactID, Action: action, FileID: v.Source.ID, Path: v.Source.Path,
		WorkflowID: v.Workflow.ID, Version: v.Workflow.Version, AnalysisID: v.analysisID, ReportHash: v.reportHash,
		Blocked: v.blocked, Warnings: []string{}, Removed: []int{}}
	block := func(reason string) {
		if i.Blocked == "" {
			i.Blocked = reason
		}
	}
	if action != "retire" && !v.indexed {
		block("Source is no longer indexed")
	}
	if v.Check.Decision != "verified" && v.Check.Decision != "review" {
		block("Output not independently verified for this action")
	}
	switch action {
	case "retire":
		i.BeforeBytes, i.OldHash = v.Artifact.Size, v.Check.OutputSHA256
		i.Warnings = append(i.Warnings, "Permanently delete the staged output")
		if v.Check.Decision != "verified" || v.Artifact.Replaced || v.Install != nil {
			block("Only verified, unused staged outputs can be retired")
		}
	case "install":
		i.BeforeBytes, i.AfterBytes, i.ReservedBytes = v.Source.Size, v.Artifact.Size, v.Artifact.Size
		i.OldRevision, i.OldHash, i.NewHash = v.Source.Revision, v.Check.SourceSHA256, v.Check.OutputSHA256
		switch {
		case v.Artifact.Replaced || v.Install != nil:
			block("Artifact already consumed")
		case !v.current || v.Current.Revision != v.Source.Revision:
			block("Workflow or source revision changed")
		case !v.Artifact.Replaceable || v.sampled || !v.single:
			block("Staging only: requires one full-file replaceable result")
		}
		for _, f := range v.Check.Report {
			if f.Status == "warning" {
				i.Warnings = append(i.Warnings, f.Reason)
			}
		}
		i.Removed, err = removedStreams(v.Check)
		if err != nil {
			return i, err
		}
		if v.Check.Decision == "review" && len(i.Warnings)+len(i.Removed) == 0 {
			block("Review reason missing")
		}
	case "restore", "purge":
		p := v.Install
		if p == nil || p.BackupState != "installed" || !v.managed || !v.Artifact.Replaced || p.NewRevision != v.Current.Revision ||
			p.OldHash != v.Check.SourceSHA256 || p.NewHash != v.Check.OutputSHA256 || p.OldIdentity == "" || p.NewIdentity == "" {
			block("No matching installed file and retained original")
			break
		}
		i.OldIdentity, i.NewIdentity, i.MetadataJSON = p.NewIdentity, p.OldIdentity, p.MetadataJSON
		i.OldHash, i.NewHash, i.OldRevision, i.NewRevision = p.NewHash, p.OldHash, p.NewRevision, p.OldRevision
		i.BeforeBytes, i.AfterBytes, i.RelativeBackup = p.AfterBytes, p.BeforeBytes, p.RelativeBackup
		policy, err := safety(r)
		if err != nil {
			return i, err
		}
		i.BackupExpires = max(p.BackupExpires, p.Finished+int64(policy.BackupDays)*(24*time.Hour).Milliseconds())
		if action == "purge" {
			i.Warnings = append(i.Warnings, "Permanently delete the original; restore will no longer be possible")
			if p.BackupExpires == 0 || now < i.BackupExpires {
				block("Original is still inside the retention period")
			}
		}
	default:
		return i, ErrInvalid
	}
	return i, nil
}
