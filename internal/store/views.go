package store

import (
	"conduit/internal/engine"
	"conduit/internal/protocol"
)

type Library struct {
	ID         int64    `json:"id"`
	Name       string   `json:"name"`
	Path       string   `json:"path"`
	FileCount  int      `json:"fileCount"`
	LastScan   int64    `json:"lastScan"`
	Scanning   bool     `json:"scanning"`
	Error      string   `json:"error"`
	Extensions []string `json:"extensions"`
}

type File struct {
	ID        int64           `json:"id"`
	LibraryID int64           `json:"libraryId"`
	Path      string          `json:"path"`
	Size      int64           `json:"size"`
	Modified  int64           `json:"modified"`
	Revision  string          `json:"-"`
	Metadata  engine.Metadata `json:"metadata"`
}

type Worker struct {
	protocol.Registration
	Credential string    `json:"credential"`
	Registered bool      `json:"registered"`
	LastSeen   int64     `json:"lastSeen"`
	Online     bool      `json:"online"`
	Paused     bool      `json:"paused"`
	Admission  Admission `json:"admission"`
	Measured   int64     `json:"measured"`
	Blocked    string    `json:"blocked"`
}

type Job struct {
	ID           int64      `json:"id"`
	FileID       int64      `json:"fileId"`
	Path         string     `json:"path"`
	WorkflowID   int64      `json:"workflowId"`
	WorkflowName string     `json:"workflowName"`
	Version      int        `json:"version"`
	Status       string     `json:"status"`
	Progress     float64    `json:"progress"`
	Step         string     `json:"step"`
	WorkerID     string     `json:"workerId"`
	Error        string     `json:"error"`
	Created      int64      `json:"created"`
	Finished     int64      `json:"finished"`
	Attempts     []Attempt  `json:"attempts"`
	Artifacts    []Artifact `json:"artifacts"`
}

type Attempt struct {
	ID       int64  `json:"id"`
	WorkerID string `json:"workerId"`
	Status   string `json:"status"`
	Started  int64  `json:"started"`
	Finished int64  `json:"finished"`
	Error    string `json:"error"`
}

type Artifact struct {
	ID            int64  `json:"id"`
	Step          string `json:"step"`
	Path          string `json:"path"`
	Size          int64  `json:"size"`
	Replaceable   bool   `json:"replaceable"`
	Replaced      bool   `json:"replaced"`
	Retired       bool   `json:"retired"`
	BackupState   string `json:"backupState"`
	BackupExpires int64  `json:"backupExpires"`
}

type Settings struct {
	ScanInterval       int  `json:"scanInterval"`
	MaxAttempts        int  `json:"maxAttempts"`
	ReplacementEnabled bool `json:"replacementEnabled"`
}

type Stats struct {
	Files       int   `json:"files"`
	Bytes       int64 `json:"bytes"`
	Queued      int   `json:"queued"`
	Running     int   `json:"running"`
	Succeeded   int   `json:"succeeded"`
	Failed      int   `json:"failed"`
	Cancelled   int   `json:"cancelled"`
	Online      int   `json:"online"`
	OutputBytes int64 `json:"outputBytes"`
}

type State struct {
	PendingReplacements int               `json:"pendingReplacements"`
	ChangeRevision      int64             `json:"changeRevision"`
	AttentionCount      int               `json:"attentionCount"`
	AnalysisRevision    int64             `json:"analysisRevision"`
	SafetyRevision      int64             `json:"safetyRevision"`
	Safety              SafetySettings    `json:"safety"`
	Holds               []SafetyEvent     `json:"holds"`
	DefaultExtensions   []string          `json:"defaultExtensions"`
	Libraries           []Library         `json:"libraries"`
	Workflows           []engine.Workflow `json:"workflows"`
	Workers             []Worker          `json:"workers"`
	Jobs                []Job             `json:"jobs"`
	Recent              []Job             `json:"recent"`
	Settings            Settings          `json:"settings"`
	Stats               Stats             `json:"stats"`
}

type Page[T any] struct {
	Items []T `json:"items"`
	Total int `json:"total"`
}

func (s *Store) Settings() (settings Settings, err error) {
	err = s.db.QueryRow(`SELECT scan_interval,max_attempts FROM settings`).Scan(&settings.ScanInterval, &settings.MaxAttempts)
	return
}

func (s *Store) SetSettings(settings Settings) error {
	if settings.ScanInterval < 0 || settings.ScanInterval > 10080 || settings.MaxAttempts < 1 || settings.MaxAttempts > 10 {
		return ErrInvalid
	}
	return changed(s.db.Exec(`UPDATE settings SET scan_interval=?,max_attempts=?`, settings.ScanInterval, settings.MaxAttempts))
}

func (s *Store) State() (v State, err error) {
	v.DefaultExtensions = DefaultExtensions()
	if err = s.db.QueryRow(`SELECT count(*)` + pendingFrom).Scan(&v.PendingReplacements); err != nil {
		return
	}
	if v.Libraries, err = s.Libraries(); err != nil {
		return
	}
	if v.Workflows, err = s.Workflows(); err != nil {
		return
	}
	if v.Workers, err = s.Workers(); err != nil {
		return
	}
	if v.Jobs, err = s.jobs(`WHERE j.finished=0 ORDER BY j.status='running' DESC,j.priority,j.id`); err != nil {
		return
	}
	if v.Recent, err = s.jobs(`WHERE j.finished>0 ORDER BY j.finished DESC,j.id DESC LIMIT 8`); err != nil {
		return
	}
	if v.Settings, err = s.Settings(); err != nil {
		return
	}
	if err = s.db.QueryRow(`SELECT revision,(SELECT change_revision FROM settings),
		(SELECT count(*) FROM pending_changes WHERE phase='attention') FROM safety_settings`).
		Scan(&v.SafetyRevision, &v.ChangeRevision, &v.AttentionCount); err != nil {
		return
	}
	if v.Safety, err = s.Safety(); err != nil {
		return
	}
	if v.Holds, err = s.Holds(); err != nil {
		return
	}
	for _, w := range v.Workers {
		if w.Online {
			v.Stats.Online++
		}
	}
	for _, j := range v.Jobs {
		if j.Status == "running" {
			v.Stats.Running++
		} else {
			v.Stats.Queued++
		}
	}
	err = s.db.QueryRow(`SELECT (SELECT analysis_revision FROM settings),count(*),coalesce(sum(size),0),
		(SELECT count(*) FROM jobs WHERE status='succeeded'),(SELECT count(*) FROM jobs WHERE status='failed'),
		(SELECT count(*) FROM jobs WHERE status='cancelled'),(SELECT coalesce(sum(size),0) FROM artifacts WHERE NOT retired)
		FROM files WHERE present=1`).Scan(&v.AnalysisRevision, &v.Stats.Files, &v.Stats.Bytes, &v.Stats.Succeeded, &v.Stats.Failed, &v.Stats.Cancelled, &v.Stats.OutputBytes)
	return
}
