package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func (s *Store) Cancel(id int64) error {
	return s.write(func(tx *sql.Tx) error {
		now := s.millis()
		if err := changed(tx.Exec(`UPDATE jobs SET status='cancelled',finished=?,error='Cancelled by operator' WHERE id=? AND status IN ('queued','running')`, now, id)); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE attempts SET status='cancelled',finished=?,error='Cancelled by operator' WHERE job_id=? AND status='running'`, now, id)
		return err
	})
}

func (s *Store) Retry(id int64) error {
	err := changed(s.db.Exec(`UPDATE jobs AS j SET status='queued',finished=0,progress=0,worker_id='',step='',error='',expirations=0,
		priority=coalesce((SELECT max(priority) FROM jobs WHERE status='queued'),0)+1
		WHERE id=? AND status IN ('failed','cancelled') AND EXISTS(SELECT 1 FROM files WHERE id=j.file_id AND present AND revision=j.revision)
		AND NOT EXISTS(SELECT 1 FROM fenced_files WHERE file_id=j.file_id)`, id))
	if errors.Is(err, ErrConflict) {
		return fmt.Errorf("%w: retry requires a failed or cancelled job with an unchanged source", err)
	}
	return err
}

func (s *Store) Move(id int64, direction string) error {
	return s.write(func(tx *sql.Tx) error {
		var priority int64
		if err := tx.QueryRow(`SELECT priority FROM jobs WHERE id=? AND status='queued'`, id).Scan(&priority); err != nil {
			return lookup(err)
		}
		switch direction {
		case "top":
			return changed(tx.Exec(`UPDATE jobs SET priority=(SELECT min(priority)-1 FROM jobs WHERE status='queued') WHERE id=?`, id))
		case "bottom":
			return changed(tx.Exec(`UPDATE jobs SET priority=(SELECT max(priority)+1 FROM jobs WHERE status='queued') WHERE id=?`, id))
		case "up", "down":
			query := `SELECT id,priority FROM jobs WHERE status='queued' AND priority<? ORDER BY priority DESC LIMIT 1`
			if direction == "down" {
				query = `SELECT id,priority FROM jobs WHERE status='queued' AND priority>? ORDER BY priority LIMIT 1`
			}
			var other, next int64
			err := tx.QueryRow(query, priority).Scan(&other, &next)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			_, err = tx.Exec(`UPDATE jobs SET priority=CASE id WHEN ? THEN ? ELSE ? END WHERE id IN (?,?)`, id, next, priority, id, other)
			return err
		default:
			return ErrInvalid
		}
	})
}

func (s *Store) History(q string, limit, offset int) (Page[Job], error) {
	return s.FilteredHistory(q, limit, offset, ChangeFilter{})
}

func (s *Store) FilteredHistory(q string, limit, offset int, filter ChangeFilter) (Page[Job], error) {
	var v Page[Job]
	where := ` WHERE j.finished>0 AND instr(lower(f.path),lower(?))>0
		AND (?=0 OR j.workflow_id=?) AND (?=0 OR j.version=?)
		AND (?=0 OR EXISTS(SELECT 1 FROM analysis_items i WHERE i.analysis_id=? AND i.file_id=j.file_id AND i.job_id=j.id))`
	args := []any{q, filter.WorkflowID, filter.WorkflowID, filter.Version, filter.Version, filter.AnalysisID, filter.AnalysisID}
	if len(filter.Statuses) > 0 {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(filter.Statuses)), ",")
		where += ` AND j.status IN (` + placeholders + `)`
		for _, status := range filter.Statuses {
			args = append(args, status)
		}
	}
	if err := s.db.QueryRow(`SELECT count(*) FROM jobs j JOIN files f ON f.id=j.file_id`+where, args...).Scan(&v.Total); err != nil {
		return v, err
	}
	items, err := s.jobs(where+` ORDER BY j.finished DESC,j.id DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	v.Items = items
	return v, err
}

// Both correlated aggregates use job-indexed child rows. They keep secrets out
// of the read model and avoid one query per attempt or artifact.
func (s *Store) jobs(filter string, args ...any) ([]Job, error) {
	rows, err := s.db.Query(`SELECT j.id,j.file_id,f.path,j.workflow_id,json_extract(v.definition,'$.name'),j.version,
		j.status,j.progress,j.step,j.worker_id,j.error,j.created,j.finished,
		(SELECT json_group_array(json_object('id',a.id,'workerId',a.worker_id,'status',a.status,'started',a.started,
			'finished',a.finished,'error',a.error) ORDER BY a.id) FROM attempts a WHERE a.job_id=j.id),
		(SELECT json_group_array(json_object('id',r.id,'step',r.step,'path',r.path,'size',r.size,
			'replaceable',json(iif(r.replaceable AND NOT r.replaced AND NOT r.retired AND f.present AND f.revision=j.revision
				AND NOT EXISTS(SELECT 1 FROM fenced_files WHERE file_id=f.id)
				AND NOT EXISTS(SELECT 1 FROM jobs active WHERE active.file_id=f.id AND active.finished=0)
				AND EXISTS(SELECT 1 FROM libraries WHERE id=f.library_id AND NOT scanning AND NOT archived)
				AND EXISTS(SELECT 1 FROM workflows WHERE id=j.workflow_id AND version=j.version AND NOT archived)
				AND EXISTS(SELECT 1 FROM artifact_checks WHERE artifact_id=r.id AND decision IN ('verified','review')),'true','false')),
			'retired',json(iif(r.retired,'true','false')),
			'backupState',coalesce(i.backup_state,''),'backupExpires',coalesce(i.backup_expires,0),
			'replaced',json(iif(r.replaced,'true','false'))) ORDER BY r.id) FROM artifacts r
			LEFT JOIN file_changes i ON i.artifact_id=r.id AND i.action='install' AND i.phase='committed' WHERE r.job_id=j.id)
		FROM jobs j JOIN files f ON f.id=j.file_id JOIN workflow_versions v ON v.workflow_id=j.workflow_id AND v.version=j.version `+filter, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Job{}
	for rows.Next() {
		var j Job
		var attempts, artifacts string
		if err := rows.Scan(&j.ID, &j.FileID, &j.Path, &j.WorkflowID, &j.WorkflowName, &j.Version, &j.Status, &j.Progress, &j.Step, &j.WorkerID, &j.Error, &j.Created, &j.Finished, &attempts, &artifacts); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(attempts), &j.Attempts); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(artifacts), &j.Artifacts); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}
