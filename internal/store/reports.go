package store

import (
	"encoding/hex"
	"encoding/json"

	"conduit/internal/engine"
	"conduit/internal/protocol"
)

type FinishEvidence struct {
	Server      []engine.Finding
	Checks      map[string]ArtifactCheck
	Frames      map[string]*FramePages
	FailureKind string
	Sampled     bool
}

type ArtifactCheck struct {
	SourceSHA256 string           `json:"sourceSHA256"`
	OutputSHA256 string           `json:"outputSHA256"`
	Decision     string           `json:"decision"`
	Report       []engine.Finding `json:"report"`
}

type evidenceJSON struct {
	Version         int              `json:"version"`
	Findings        []engine.Finding `json:"findings"`
	PeakMemoryBytes *int64           `json:"peakMemoryBytes,omitempty"`
	Sampled         bool             `json:"sampled,omitempty"`
}

type storedCheck struct {
	ArtifactCheck
	raw    string
	review *preparedEvidence
}

type preparedReports struct {
	worker, server, failureKind string
	checks                      map[string]storedCheck
}

const maxOutputReport = 256 << 10

func digestValid(s string) bool {
	var digest [32]byte
	if len(s) != hex.EncodedLen(len(digest)) {
		return false
	}
	_, err := hex.Decode(digest[:], []byte(s))
	return err == nil
}

// Encode before taking the SQLite writer. Only server measurements participate
// in eligibility. Oversized evidence may be staged, but never promoted.
func prepareReports(r protocol.Report, e FinishEvidence) (preparedReports, error) {
	p := preparedReports{failureKind: e.FailureKind}
	if r.Error != "" && p.failureKind == "" {
		p.failureKind = r.FailureKind
		if p.failureKind == "" {
			p.failureKind = "processor"
		}
	}
	worker, err := json.Marshal(evidenceJSON{Version: 1, Findings: r.Telemetry, PeakMemoryBytes: r.PeakMemoryBytes})
	if err != nil {
		return p, err
	}
	p.worker = string(worker)
	server, err := json.Marshal(evidenceJSON{Version: 1, Findings: e.Server, Sampled: e.Sampled})
	if err != nil {
		return p, err
	}
	overflow := len(server) > max(1, len(e.Checks))*maxOutputReport
	if overflow {
		p.server = overflowReport("", e.Sampled)
	} else {
		p.server = string(server)
	}
	p.checks = make(map[string]storedCheck, len(e.Checks))
	for step, check := range e.Checks {
		raw, err := json.Marshal(evidenceJSON{Version: 1, Findings: check.Report})
		if err != nil {
			return p, err
		}
		if overflow || !digestValid(check.SourceSHA256) || !digestValid(check.OutputSHA256) {
			check.Decision = "ineligible"
		}
		var summary string
		if len(raw) > maxOutputReport {
			check.Decision = "ineligible"
			summary = overflowReport(step, false)
		} else {
			summary = string(raw)
		}
		var review *preparedEvidence
		if frames := e.Frames[step]; frames != nil && !overflow && len(raw) <= maxOutputReport && r.Error == "" {
			review, err = prepareEvidence(check, summary, check.Report, frames, false)
			if err != nil {
				check.Decision = "ineligible"
			}
		}
		p.checks[step] = storedCheck{check, summary, review}
	}
	return p, nil
}

func overflowReport(step string, sampled bool) string {
	return encode(evidenceJSON{Version: 1, Sampled: sampled, Findings: []engine.Finding{{
		Step: step, Kind: "integrity", Status: "warning", Reason: "Evidence exceeded storage limit; staging only",
	}}})
}

type JobReport struct {
	JobID      int64            `json:"jobId"`
	FileID     int64            `json:"fileId"`
	WorkflowID int64            `json:"workflowId"`
	Version    int              `json:"version"`
	InputBytes *int64           `json:"inputBytes,omitempty"`
	Status     string           `json:"status"`
	Attempts   []AttemptReport  `json:"attempts"`
	Artifacts  []ArtifactReport `json:"artifacts"`
}

type AttemptReport struct {
	ID              int64            `json:"id"`
	WorkerID        string           `json:"workerId"`
	Status          string           `json:"status"`
	Started         int64            `json:"started"`
	Finished        int64            `json:"finished"`
	FailureKind     string           `json:"failureKind"`
	Available       bool             `json:"available"`
	PeakMemoryBytes *int64           `json:"peakMemoryBytes,omitempty"`
	Worker          []engine.Finding `json:"worker"`
	Server          []engine.Finding `json:"server"`
	RejectionState  string           `json:"rejectionState"`
}

type ArtifactReport struct {
	ID            int64  `json:"id"`
	Step          string `json:"step"`
	Size          int64  `json:"size"`
	Replaced      bool   `json:"replaced"`
	Retired       bool   `json:"retired"`
	BackupState   string `json:"backupState"`
	BackupExpires int64  `json:"backupExpires"`
	ArtifactCheck
}

func findings(raw string) (evidenceJSON, error) {
	v := evidenceJSON{Findings: []engine.Finding{}}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			return v, err
		}
		if v.Version != 1 {
			return v, ErrInvalid
		}
		if v.Findings == nil {
			v.Findings = []engine.Finding{}
		}
	}
	return v, nil
}

// Do not expose the execution (tokens, paths, raw errors and file metadata).
func (s *Store) JobReport(id int64) (JobReport, error) {
	j := JobReport{JobID: id, Attempts: []AttemptReport{}, Artifacts: []ArtifactReport{}}
	err := s.db.QueryRow(`SELECT file_id,workflow_id,version,CAST(json_extract(metadata,'$."file.size"') AS INTEGER),status FROM jobs WHERE id=?`, id).
		Scan(&j.FileID, &j.WorkflowID, &j.Version, &j.InputBytes, &j.Status)
	if err != nil {
		return j, lookup(err)
	}
	rows, err := s.db.Query(`SELECT a.id,a.worker_id,a.status,a.started,a.finished,
		coalesce(r.failure_kind,CASE WHEN a.status IN ('cancelled','expired') THEN a.status ELSE '' END),
		coalesce(r.worker_json,''),coalesce(r.server_json,''),coalesce(q.state,'')
		FROM attempts a LEFT JOIN attempt_reports r ON r.attempt_id=a.id
		LEFT JOIN rejections q ON q.attempt_id=a.id AND q.state NOT IN ('publishing','intent','moved')
		WHERE a.job_id=? ORDER BY a.id`, id)
	if err != nil {
		return j, err
	}
	defer rows.Close()
	for rows.Next() {
		var a AttemptReport
		var w, v string
		if err := rows.Scan(&a.ID, &a.WorkerID, &a.Status, &a.Started, &a.Finished, &a.FailureKind, &w, &v, &a.RejectionState); err != nil {
			return j, err
		}
		worker, err := findings(w)
		if err != nil {
			return j, err
		}
		server, err := findings(v)
		if err != nil {
			return j, err
		}
		a.Available = v != ""
		a.Worker, a.PeakMemoryBytes, a.Server = worker.Findings, worker.PeakMemoryBytes, server.Findings
		j.Attempts = append(j.Attempts, a)
	}
	if err := rows.Err(); err != nil {
		return j, err
	}
	rows, err = s.db.Query(`SELECT a.id,a.step,a.size,a.replaced,coalesce(c.source_sha256,''),coalesce(c.output_sha256,''),
		coalesce(c.decision,'unavailable'),coalesce(c.report_json,''),a.retired,coalesce(i.backup_state,''),coalesce(i.backup_expires,0)
		FROM artifacts a LEFT JOIN file_changes i ON i.artifact_id=a.id AND i.action='install' AND i.phase='committed'
		LEFT JOIN artifact_checks c ON c.artifact_id=a.id WHERE a.job_id=? ORDER BY a.id`, id)
	if err != nil {
		return j, err
	}
	defer rows.Close()
	for rows.Next() {
		var a ArtifactReport
		var raw string
		if err := rows.Scan(&a.ID, &a.Step, &a.Size, &a.Replaced, &a.SourceSHA256, &a.OutputSHA256, &a.Decision, &raw,
			&a.Retired, &a.BackupState, &a.BackupExpires); err != nil {
			return j, err
		}
		v, err := findings(raw)
		if err != nil {
			return j, err
		}
		a.Report = v.Findings
		j.Artifacts = append(j.Artifacts, a)
	}
	return j, rows.Err()
}
