package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"conduit/internal/engine"
)

const currentWorkflows = `SELECT v.definition FROM workflows w JOIN workflow_versions v ON v.workflow_id=w.id AND v.version=w.version WHERE NOT w.archived`

func (s *Store) Workflows() ([]engine.Workflow, error) {
	rows, err := s.db.Query(currentWorkflows + ` ORDER BY w.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []engine.Workflow{}
	for rows.Next() {
		var w engine.Workflow
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &w); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) SaveWorkflow(w engine.Workflow) (engine.Workflow, error) {
	w.Name = strings.TrimSpace(w.Name)
	if err := s.registry.ValidateWorkflow(w); err != nil {
		return w, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if w.Rules == nil {
		w.Rules = []engine.Condition{}
	}
	for i := range w.Steps {
		if w.Steps[i].When == nil {
			w.Steps[i].When = []engine.Condition{}
		}
		if w.Steps[i].Config == nil {
			w.Steps[i].Config = engine.Config{}
		}
	}
	err := s.write(func(tx *sql.Tx) error {
		if w.LibraryID != 0 {
			var id int64
			if err := tx.QueryRow(`SELECT id FROM libraries WHERE id=? AND NOT archived`, w.LibraryID).Scan(&id); err != nil {
				return lookup(err)
			}
		}
		if w.ID == 0 {
			w.Version = 1
			if err := tx.QueryRow(`INSERT INTO workflows(version) VALUES(1) RETURNING id`).Scan(&w.ID); err != nil {
				return err
			}
		} else {
			if err := changed(tx.Exec(`UPDATE workflows SET version=version+1 WHERE id=? AND version=? AND NOT archived`, w.ID, w.Version)); err != nil {
				return err
			}
			w.Version++
		}
		_, err := tx.Exec(`INSERT INTO workflow_versions(workflow_id,version,definition) VALUES(?,?,?)`, w.ID, w.Version, encode(w))
		return err
	})
	return w, err
}

func (s *Store) ArchiveWorkflow(id int64) error {
	return changed(s.db.Exec(`UPDATE workflows SET archived=1 WHERE id=? AND NOT archived`, id))
}

func (s *Store) Enqueue(fileID, workflowID int64) (int64, error) {
	var id int64
	err := s.write(func(tx *sql.Tx) error {
		var w engine.Workflow
		var f File
		var definition, meta string
		if err := tx.QueryRow(currentWorkflows+` AND w.id=?`, workflowID).Scan(&definition); err != nil {
			return lookup(err)
		}
		if err := json.Unmarshal([]byte(definition), &w); err != nil {
			return err
		}
		if err := tx.QueryRow(`SELECT id,library_id,revision,metadata FROM files WHERE id=? AND present`, fileID).Scan(&f.ID, &f.LibraryID, &f.Revision, &meta); err != nil {
			return lookup(err)
		}
		if err := json.Unmarshal([]byte(meta), &f.Metadata); err != nil {
			return err
		}
		if _, err := s.registry.Plan(w, f.LibraryID, f.Metadata); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		var err error
		id, err = insertJob(tx, f, w, s.millis(), false)
		if err == nil && id == 0 {
			return fmt.Errorf("%w: already queued or processed; retry the existing job or save a new workflow version", ErrConflict)
		}
		return err
	})
	return id, err
}

// AutoQueueFiltered checks for no-ops outside transactions. The SQL guard rejects
// versions edited or archived during a scan, and excludes promoted revisions.
func (s *Store) AutoQueueFiltered(f File, workflows []engine.Workflow, skip func(engine.Plan) bool) error {
	for _, w := range workflows {
		if !w.Automatic {
			continue
		}
		plan, err := s.registry.Plan(w, f.LibraryID, f.Metadata)
		if err == engine.ErrNotApplicable {
			continue
		} else if err != nil {
			return err
		}
		if skip != nil && skip(plan) {
			continue
		}
		if _, err := insertJob(s.db, f, w, s.millis(), true); err != nil {
			return err
		}
	}
	return nil
}

func insertJob(db reader, f File, w engine.Workflow, now int64, automatic bool) (int64, error) {
	var id int64
	err := db.QueryRow(`INSERT INTO jobs(file_id,revision,metadata,workflow_id,version,status,priority,created)
		SELECT ?,?,?,?,?,'queued',coalesce((SELECT max(priority) FROM jobs WHERE status='queued'),0)+1,?
		WHERE EXISTS(SELECT 1 FROM workflows WHERE id=? AND version=? AND NOT archived)
		AND EXISTS(SELECT 1 FROM files f WHERE f.id=? AND f.present AND f.revision=?
			AND NOT EXISTS(SELECT 1 FROM fenced_files WHERE file_id=f.id)
			AND NOT (? AND EXISTS(SELECT 1 FROM managed_revisions WHERE file_id=f.id AND revision=f.revision)))
		ON CONFLICT(file_id,revision,workflow_id,version) DO NOTHING RETURNING id`,
		f.ID, f.Revision, encode(f.Metadata), w.ID, w.Version, now, w.ID, w.Version, f.ID, f.Revision, automatic).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return id, err
}
