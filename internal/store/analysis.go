package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"conduit/internal/engine"
)

type Analysis struct {
	ID         int64          `json:"id"`
	LibraryID  int64          `json:"libraryId"`
	Generation int64          `json:"generation"`
	WorkflowID int64          `json:"workflowId"`
	Version    int            `json:"version"`
	Status     string         `json:"status"`
	Created    int64          `json:"created"`
	Finished   int64          `json:"finished"`
	Error      string         `json:"error"`
	Total      int            `json:"total"`
	Processed  int            `json:"processed"`
	Totals     map[string]int `json:"totals"`
	Bytes      int64          `json:"bytes"`
	Current    bool           `json:"current"`
	Estimate   Estimate       `json:"estimate"`
}

type AnalysisDetails struct {
	Operations  json.RawMessage `json:"operations"`
	Required    []string        `json:"required"`
	Workers     []string        `json:"workers"`
	Reasons     []string        `json:"reasons"`
	Protected   bool            `json:"protected"`
	NeedsReview bool            `json:"needsReview"`
	Provisional bool            `json:"provisional"`
	Duplicate   bool            `json:"duplicate"`
	Correctable bool            `json:"correctable"`

	CacheBudgetBytes *int64 `json:"cacheBudgetBytes,omitempty"`
	StageBudgetBytes *int64 `json:"stageBudgetBytes,omitempty"`
}

type AnalysisOverrides struct {
	KeepIndices     []int  `json:"keepIndices"`
	NativeLanguages string `json:"nativeLanguages"`
}

type AnalysisItem struct {
	AnalysisID int64             `json:"analysisId"`
	FileID     int64             `json:"fileId"`
	Revision   string            `json:"revision"`
	Path       string            `json:"path"`
	Size       int64             `json:"size"`
	Category   string            `json:"category"`
	Details    AnalysisDetails   `json:"details"`
	Excluded   bool              `json:"excluded"`
	Reviewed   bool              `json:"reviewed"`
	Overrides  AnalysisOverrides `json:"overrides"`
	JobID      int64             `json:"jobId"`
	Metadata   engine.Metadata   `json:"-"`
}

const analysisSources = ` FROM analyses a JOIN libraries l ON l.id=a.library_id JOIN workflows w ON w.id=a.workflow_id `
const analysisCurrent = `NOT l.archived AND NOT l.scanning AND l.generation=a.generation AND l.error='' AND NOT w.archived AND w.version=a.version`
const sourceCurrent = `f.present AND f.library_id=a.library_id AND f.revision=i.revision AND f.path=i.path AND f.size=i.size`

func (s *Store) BeginAnalysis(libraryID, workflowID int64, version int) (int64, error) {
	if libraryID <= 0 || workflowID <= 0 || version <= 0 {
		return 0, ErrInvalid
	}
	var id int64
	err := s.write(func(tx *sql.Tx) error {
		var generation int64
		var ready, busy bool
		var definition string
		err := tx.QueryRow(`SELECT l.generation, NOT l.archived AND NOT l.scanning AND l.last_scan>0 AND l.error='' AND NOT w.archived AND w.version=?,
			EXISTS(SELECT 1 FROM analyses WHERE status='running'),v.definition
			FROM libraries l JOIN workflows w ON w.id=? JOIN workflow_versions v ON v.workflow_id=w.id AND v.version=w.version WHERE l.id=?`, version, workflowID, libraryID).Scan(&generation, &ready, &busy, &definition)
		if err != nil {
			return lookup(err)
		}
		if busy {
			return fmt.Errorf("%w: another analysis is running", ErrConflict)
		}
		var w engine.Workflow
		if err := json.Unmarshal([]byte(definition), &w); err != nil {
			return err
		}
		if !ready || w.LibraryID != 0 && w.LibraryID != libraryID {
			return fmt.Errorf("%w: choose a current workflow for this library and complete a successful scan", ErrConflict)
		}
		if err := tx.QueryRow(`INSERT INTO analyses(library_id,generation,workflow_id,version,status,created) VALUES(?,?,?,?,'running',?) RETURNING id`, libraryID, generation, workflowID, version, s.millis()).Scan(&id); err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO analysis_items(analysis_id,file_id,revision,path,size) SELECT ?,id,revision,path,size FROM files WHERE library_id=? AND present`, id, libraryID)
		return err
	})
	return id, err
}

func (s *Store) AnalysisWorkflow(id int64) (engine.Workflow, error) {
	var w engine.Workflow
	var raw string
	err := s.db.QueryRow(`SELECT v.definition FROM analyses a JOIN workflow_versions v ON v.workflow_id=a.workflow_id AND v.version=a.version WHERE a.id=?`, id).Scan(&raw)
	if err != nil {
		return w, lookup(err)
	}
	err = json.Unmarshal([]byte(raw), &w)
	return w, err
}

func (s *Store) AnalysisFiles(id, after int64) ([]File, error) {
	return s.analysisFiles(id, ` AND i.file_id>? AND a.status='running' ORDER BY i.file_id LIMIT 50`, after)
}

func (s *Store) AnalysisFile(id, fileID int64) (File, error) {
	files, err := s.analysisFiles(id, ` AND i.file_id=?`, fileID)
	if err != nil {
		return File{}, err
	}
	if len(files) == 0 {
		return File{}, ErrNotFound
	}
	return files[0], nil
}

func (s *Store) analysisFiles(id int64, filter string, arg int64) ([]File, error) {
	rows, err := s.db.Query(`SELECT f.id,f.library_id,f.path,f.size,f.modified,f.revision,f.metadata,`+analysisCurrent+` AND `+sourceCurrent+analysisSources+`
		JOIN analysis_items i ON i.analysis_id=a.id JOIN files f ON f.id=i.file_id WHERE a.id=?`+filter, id, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var files []File
	for rows.Next() {
		var f File
		var raw string
		var current bool
		if err := rows.Scan(&f.ID, &f.LibraryID, &f.Path, &f.Size, &f.Modified, &f.Revision, &raw, &current); err != nil {
			return nil, err
		}
		if !current {
			return nil, fmt.Errorf("%w: stale analysis for file %d", ErrConflict, f.ID)
		}
		if err := json.Unmarshal([]byte(raw), &f.Metadata); err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	return files, rows.Err()
}

func (s *Store) RecordAnalysis(item AnalysisItem) error {
	if item.Category == "" {
		return ErrInvalid
	}
	return changed(s.db.Exec(`UPDATE analysis_items AS i SET category=?,details=? WHERE analysis_id=? AND file_id=? AND revision=? AND category=''
		AND EXISTS(SELECT 1`+analysisSources+` JOIN files f ON f.id=i.file_id WHERE a.id=i.analysis_id AND a.status='running' AND `+analysisCurrent+` AND `+sourceCurrent+`)`,
		item.Category, encode(item.Details), item.AnalysisID, item.FileID, item.Revision))
}

func (s *Store) FinishAnalysis(id int64, status, message string) error {
	if status != "completed" && status != "cancelled" && status != "failed" {
		return ErrInvalid
	}
	return s.write(func(tx *sql.Tx) error {
		var state string
		var current bool
		if err := tx.QueryRow(`SELECT a.status,`+analysisCurrent+analysisSources+`WHERE a.id=?`, id).Scan(&state, &current); err != nil {
			return lookup(err)
		}
		if state != "running" {
			return ErrConflict
		}
		if status == "completed" {
			var incomplete bool
			if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM analysis_items i JOIN files f ON f.id=i.file_id JOIN analyses a ON a.id=i.analysis_id WHERE a.id=? AND (i.category='' OR NOT (`+sourceCurrent+`)))`, id).Scan(&incomplete); err != nil {
				return err
			}
			if !current || incomplete {
				return ErrConflict
			}
		}
		return changed(tx.Exec(`UPDATE analyses SET status=?,finished=?,error=? WHERE id=?`, status, s.millis(), message, id))
	})
}

// Recheck the exact report the caller projected, including operator edits that
// may have raced a probe. Duplicate jobs are matched on their full unique key.
func checkItem(tx *sql.Tx, item AnalysisItem) error {
	var valid bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1`+analysisSources+` JOIN analysis_items i ON i.analysis_id=a.id JOIN files f ON f.id=i.file_id
		WHERE a.id=? AND i.file_id=? AND i.revision=? AND i.category=? AND i.details=? AND i.overrides=? AND i.excluded=? AND i.reviewed=?
		AND a.status='completed' AND i.job_id IS NULL AND `+analysisCurrent+` AND `+sourceCurrent+`
		AND NOT EXISTS(SELECT 1 FROM jobs j WHERE j.file_id=i.file_id AND j.revision=i.revision AND j.workflow_id=a.workflow_id AND j.version=a.version)
		AND NOT EXISTS(SELECT 1 FROM fenced_files p WHERE p.file_id=i.file_id))`, item.AnalysisID, item.FileID, item.Revision, item.Category, encode(item.Details), encode(item.Overrides), item.Excluded, item.Reviewed).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return ErrConflict
	}
	return nil
}

func (s *Store) EditAnalysis(before, after AnalysisItem) error {
	if before.AnalysisID != after.AnalysisID || before.FileID != after.FileID || before.Revision != after.Revision || after.Category == "" {
		return ErrInvalid
	}
	if !slices.Equal(before.Overrides.KeepIndices, after.Overrides.KeepIndices) || before.Overrides.NativeLanguages != after.Overrides.NativeLanguages {
		if !before.Details.Correctable {
			return ErrConflict
		}
		after.Reviewed = false
	}
	return s.write(func(tx *sql.Tx) error {
		if err := checkItem(tx, before); err != nil {
			return err
		}
		return changed(tx.Exec(`UPDATE analysis_items SET category=?,details=?,excluded=?,reviewed=?,overrides=? WHERE analysis_id=? AND file_id=?`,
			after.Category, encode(after.Details), after.Excluded, after.Reviewed, encode(after.Overrides), before.AnalysisID, before.FileID))
	})
}

func (s *Store) QueueAnalysis(id int64, items []AnalysisItem) ([]int64, error) {
	if len(items) < 1 || len(items) > 100 {
		return nil, ErrInvalid
	}
	seen := make(map[int64]bool, len(items))
	for _, item := range items {
		if item.AnalysisID != id || item.FileID <= 0 || seen[item.FileID] {
			return nil, ErrInvalid
		}
		seen[item.FileID] = true
	}
	var jobs []int64
	err := s.write(func(tx *sql.Tx) error {
		var w engine.Workflow
		if err := tx.QueryRow(`SELECT workflow_id,version FROM analyses WHERE id=?`, id).Scan(&w.ID, &w.Version); err != nil {
			return lookup(err)
		}
		var stale []int64
		for _, item := range items {
			err := checkItem(tx, item)
			if err != nil && !errors.Is(err, ErrConflict) {
				return err
			}
			d := item.Details
			if err != nil || item.Metadata == nil || item.Excluded || item.JobID != 0 || d.Duplicate ||
				item.Category == "skipped" || item.Category == "compliant" || item.Category == "blocked" ||
				(!item.Reviewed && (d.NeedsReview || d.Protected || d.Provisional)) {
				stale = append(stale, item.FileID)
			}
		}
		if len(stale) != 0 {
			return fmt.Errorf("%w: stale or ineligible files %v", ErrConflict, stale)
		}
		now := s.millis()
		for _, item := range items {
			f := File{ID: item.FileID, Revision: item.Revision, Metadata: item.Metadata}
			job, err := insertJob(tx, f, w, now, false)
			if err != nil {
				return err
			}
			if job == 0 {
				return fmt.Errorf("%w: file %d", ErrConflict, f.ID)
			}
			if err := changed(tx.Exec(`UPDATE analysis_items SET job_id=? WHERE analysis_id=? AND file_id=?`, job, id, f.ID)); err != nil {
				return err
			}
			jobs = append(jobs, job)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return jobs, nil
}
