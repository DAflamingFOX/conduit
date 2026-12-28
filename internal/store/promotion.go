package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

type Replacement struct {
	Execution
	Artifact Artifact
}

func (s *Store) Replacement(id int64) (Replacement, error) {
	var v Replacement
	var meta, definition string
	err := s.db.QueryRow(`SELECT j.id,f.id,f.library_id,f.path,j.revision,j.metadata,w.definition,a.id,a.step,a.path,a.size
		FROM artifacts a JOIN jobs j ON j.id=a.job_id JOIN files f ON f.id=j.file_id
		JOIN workflow_versions w ON w.workflow_id=j.workflow_id AND w.version=j.version
		WHERE a.id=? AND a.replaceable AND NOT a.replaced AND f.present AND j.status='succeeded' AND f.revision=j.revision`, id).
		Scan(&v.JobID, &v.Source.ID, &v.Source.LibraryID, &v.Source.Path, &v.Source.Revision, &meta, &definition, &v.Artifact.ID, &v.Artifact.Step, &v.Artifact.Path, &v.Artifact.Size)
	if errors.Is(err, sql.ErrNoRows) {
		return v, fmt.Errorf("%w: artifact not eligible for replacement", ErrConflict)
	}
	if err != nil {
		return v, err
	}
	if err := json.Unmarshal([]byte(meta), &v.Source.Metadata); err != nil {
		return v, err
	}
	return v, json.Unmarshal([]byte(definition), &v.Workflow)
}

type Promotion struct {
	ArtifactID int64
	FileID     int64
	Path       string
	Revision   string
}

func (s *Store) StartPromotion(v Replacement, newRevision string) error {
	return changed(s.db.Exec(`INSERT INTO promotions(artifact_id,file_id,revision)
		SELECT ?,id,? FROM files WHERE id=? AND present AND revision=?
		AND NOT EXISTS(SELECT 1 FROM jobs WHERE file_id=? AND finished=0)
		AND NOT EXISTS(SELECT 1 FROM promotions WHERE file_id=? AND pending)`, v.Artifact.ID, newRevision, v.Source.ID, v.Source.Revision, v.Source.ID, v.Source.ID))
}

func (s *Store) PendingPromotions() ([]Promotion, error) {
	rows, err := s.db.Query(`SELECT p.artifact_id,p.file_id,f.path,p.revision FROM promotions p JOIN files f ON f.id=p.file_id WHERE p.pending`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pending []Promotion
	for rows.Next() {
		var v Promotion
		if err := rows.Scan(&v.ArtifactID, &v.FileID, &v.Path, &v.Revision); err != nil {
			return nil, err
		}
		pending = append(pending, v)
	}
	return pending, rows.Err()
}

// A nil file means the rename did not take place. A committed promotion records
// the new revision so even a later scan cannot trigger an automatic workflow loop.
func (s *Store) ResolvePromotion(artifactID int64, file *File) error {
	if file == nil {
		return changed(s.db.Exec(`DELETE FROM promotions WHERE artifact_id=? AND pending`, artifactID))
	}
	return s.write(func(tx *sql.Tx) error {
		if err := changed(tx.Exec(`UPDATE promotions SET pending=0 WHERE artifact_id=? AND file_id=? AND pending AND revision=?`, artifactID, file.ID, file.Revision)); err != nil {
			return err
		}
		if err := changed(tx.Exec(`UPDATE artifacts SET replaced=1 WHERE id=?`, artifactID)); err != nil {
			return err
		}
		return changed(tx.Exec(`UPDATE files SET size=?,modified=?,revision=?,metadata=? WHERE id=?`, file.Size, file.Modified, file.Revision, encode(file.Metadata), file.ID))
	})
}
