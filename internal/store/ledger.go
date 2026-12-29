package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path"
)

const changeColumns = `id,batch_id,artifact_id,file_id,workflow_id,version,analysis_id,path,action,phase,
	old_revision,new_revision,old_hash,new_hash,old_identity,new_identity,metadata_json,relative_backup,
	before_bytes,after_bytes,reserved_bytes,created,finished,backup_expires,backup_state,error,warnings,removed,blocked,report_hash`

func scanChange(r interface{ Scan(...any) error }) (ChangeItem, error) {
	var i ChangeItem
	var warnings, removed string
	err := r.Scan(&i.ID, &i.BatchID, &i.ArtifactID, &i.FileID, &i.WorkflowID, &i.Version, &i.AnalysisID, &i.Path, &i.Action, &i.Phase,
		&i.OldRevision, &i.NewRevision, &i.OldHash, &i.NewHash, &i.OldIdentity, &i.NewIdentity, &i.MetadataJSON, &i.RelativeBackup,
		&i.BeforeBytes, &i.AfterBytes, &i.ReservedBytes, &i.Created, &i.Finished, &i.BackupExpires, &i.BackupState, &i.Error,
		&warnings, &removed, &i.Blocked, &i.ReportHash)
	if err != nil {
		return i, err
	}
	if err := json.Unmarshal([]byte(warnings), &i.Warnings); err != nil {
		return i, err
	}
	return i, json.Unmarshal([]byte(removed), &i.Removed)
}

func reserveChange(tx *sql.Tx, i *ChangeItem) error {
	i.Phase = "reserved"
	err := tx.QueryRow(`INSERT INTO file_changes(batch_id,artifact_id,file_id,workflow_id,version,analysis_id,path,action,phase,
		old_revision,new_revision,old_hash,new_hash,old_identity,new_identity,metadata_json,relative_backup,
		before_bytes,after_bytes,reserved_bytes,created,backup_expires,warnings,removed,report_hash)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) RETURNING id`,
		i.BatchID, i.ArtifactID, i.FileID, i.WorkflowID, i.Version, i.AnalysisID, i.Path, i.Action, i.Phase,
		i.OldRevision, i.NewRevision, i.OldHash, i.NewHash, i.OldIdentity, i.NewIdentity, i.MetadataJSON, i.RelativeBackup,
		i.BeforeBytes, i.AfterBytes, i.ReservedBytes, i.Created, i.BackupExpires, encode(i.Warnings), encode(i.Removed), i.ReportHash).Scan(&i.ID)
	if err != nil || i.Action != "install" {
		return err
	}
	i.RelativeBackup = path.Join(path.Dir(i.Path), fmt.Sprintf(".conduit-swap-%d", i.ID))
	return changed(tx.Exec(`UPDATE file_changes SET relative_backup=? WHERE id=?`, i.RelativeBackup, i.ID))
}

func (s *Store) changeItems(query string, args ...any) ([]ChangeItem, error) {
	rows, err := s.db.Query(`SELECT `+changeColumns+` FROM `+query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ChangeItem{}
	for rows.Next() {
		i, err := scanChange(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	return items, rows.Err()
}

func (s *Store) PendingChanges() ([]ChangeItem, error) {
	return s.changeItems(`pending_changes ORDER BY id`)
}

func (s *Store) Batch(id int64) (ChangeBatch, error) {
	b := ChangeBatch{ID: id}
	if err := s.db.QueryRow(`SELECT actor,action,state FROM change_batches WHERE id=?`, id).Scan(&b.Actor, &b.Action, &b.State); err != nil {
		return b, lookup(err)
	}
	var err error
	b.Items, err = s.changeItems(`file_changes WHERE batch_id=? ORDER BY id`, id)
	return b, err
}

func (s *Store) Changes(f ChangeFilter, limit, offset int) (Page[ChangeItem], error) {
	var p Page[ChangeItem]
	const where = ` WHERE (?=0 OR workflow_id=?) AND (?=0 OR version=?) AND (?=0 OR analysis_id=?)
		AND (?='' OR phase=? OR backup_state=?)`
	args := []any{f.WorkflowID, f.WorkflowID, f.Version, f.Version, f.AnalysisID, f.AnalysisID, f.State, f.State, f.State}
	if err := s.db.QueryRow(`SELECT count(*) FROM file_changes`+where, args...).Scan(&p.Total); err != nil {
		return p, err
	}
	var err error
	p.Items, err = s.changeItems(`file_changes`+where+` ORDER BY id DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	return p, err
}

func (s *Store) PreAttention(id int64) (string, error) {
	var phase string
	err := s.db.QueryRow(`SELECT CASE phase WHEN 'attention' THEN pre_attention ELSE phase END FROM file_changes WHERE id=?`, id).Scan(&phase)
	return phase, lookup(err)
}

// The reserved->reserved transition is the durable start marker. Once marked,
// even a crash before preparation may have left a sibling requiring inspection.
func (s *Store) Advance(i ChangeItem, phase, message string) error {
	var allow string
	var finished int64
	switch phase {
	case "reserved":
		allow = `phase='reserved' AND NOT started`
	case "prepared":
		allow = `phase IN ('reserved','attention') AND started`
	case "exchanged":
		allow = `phase IN ('prepared','attention')`
	case "verified":
		allow = `(phase IN ('exchanged','attention') OR (phase='prepared' AND action IN ('retire','purge')))`
	case "attention":
		allow = `started`
	case "failed", "reverted":
		finished = s.millis()
		allow = `1`
	default:
		return ErrInvalid
	}
	return changed(s.db.Exec(`UPDATE file_changes SET
		pre_attention=CASE WHEN phase<>'attention' AND ?1='attention' THEN phase ELSE pre_attention END,
		old_identity=CASE WHEN ?1='prepared' OR phase='reserved' THEN ?2 ELSE old_identity END,
		new_identity=CASE WHEN ?1='prepared' OR phase='reserved' THEN ?3 ELSE new_identity END,
		new_revision=CASE WHEN ?1='prepared' OR phase='reserved' THEN ?4 ELSE new_revision END,
		metadata_json=CASE WHEN ?1='prepared' OR phase='reserved' THEN ?5 ELSE metadata_json END,
		phase=?1,error=?6,finished=?7,started=1,
		reserved_bytes=CASE WHEN ?7<>0 THEN 0 ELSE reserved_bytes END,
		backup_state=CASE WHEN ?1='reverted' AND action='install' THEN 'quarantined' ELSE backup_state END
		WHERE id=?8 AND batch_id=?9 AND artifact_id=?10 AND file_id=?11 AND action=?12
		AND id IN (SELECT id FROM pending_changes) AND (backup_state<>'legacy' OR ?1='attention') AND `+allow,
		phase, i.OldIdentity, i.NewIdentity, i.NewRevision, i.MetadataJSON, message, finished, i.ID, i.BatchID, i.ArtifactID, i.FileID, i.Action))
}

func (s *Store) EndBatch(id int64, failed bool) error {
	return s.write(func(tx *sql.Tx) error {
		if failed {
			if _, err := tx.Exec(`UPDATE file_changes SET phase='skipped',reserved_bytes=0,finished=?,error='Batch stopped before this file'
				WHERE batch_id=? AND phase='reserved' AND NOT started`, s.millis(), id); err != nil {
				return err
			}
		}
		return changed(tx.Exec(`UPDATE change_batches SET state=CASE
			WHEN EXISTS(SELECT 1 FROM pending_changes WHERE batch_id=?) THEN 'attention'
			WHEN EXISTS(SELECT 1 FROM file_changes WHERE batch_id=? AND phase<>'committed') THEN 'failed'
			ELSE 'completed' END WHERE id=?`, id, id, id))
	})
}

func (s *Store) CommitChange(i ChangeItem, c ChangeCommit) error {
	findings, err := json.Marshal(c.Findings)
	if err != nil || len(findings) > maxOutputReport {
		return ErrInvalid
	}
	return s.write(func(tx *sql.Tx) error {
		now := s.millis()
		// Fence on the immutable reservation and the prepared identities. All
		// state below rolls back together, including release of the reservation.
		if err := changed(tx.Exec(`UPDATE file_changes SET phase='committed',finished=?,reserved_bytes=0,findings=?,error='',
			backup_state=CASE action WHEN 'install' THEN 'installed' WHEN 'restore' THEN 'restored' WHEN 'purge' THEN 'purged' ELSE '' END,
			backup_expires=CASE action WHEN 'install' THEN ?+(SELECT backup_days FROM safety_settings)*86400000 ELSE backup_expires END
			WHERE id=? AND batch_id=? AND artifact_id=? AND file_id=? AND action=? AND phase='verified'
			AND old_revision=? AND new_revision=? AND old_hash=? AND new_hash=? AND old_identity=? AND new_identity=? AND relative_backup=?`,
			now, string(findings), now, i.ID, i.BatchID, i.ArtifactID, i.FileID, i.Action, i.OldRevision, i.NewRevision, i.OldHash, i.NewHash, i.OldIdentity, i.NewIdentity, i.RelativeBackup)); err != nil {
			return err
		}
		switch i.Action {
		case "retire":
			return changed(tx.Exec(`UPDATE artifacts SET retired=1,replaceable=0 WHERE id=? AND NOT replaced AND NOT retired`, i.ArtifactID))
		case "install":
			if err := changed(tx.Exec(`UPDATE artifacts SET replaced=1,replaceable=0 WHERE id=? AND NOT replaced AND NOT retired`, i.ArtifactID)); err != nil {
				return err
			}
		case "restore", "purge":
			state := "restored"
			if i.Action == "purge" {
				state = "purged"
			}
			if err := changed(tx.Exec(`UPDATE file_changes SET backup_state=? WHERE artifact_id=? AND file_id=? AND action='install'
				AND phase='committed' AND backup_state='installed' AND new_hash=? AND old_hash=? AND relative_backup=?`,
				state, i.ArtifactID, i.FileID, i.OldHash, i.NewHash, i.RelativeBackup)); err != nil {
				return err
			}
			if i.Action == "purge" {
				return nil
			}
		}
		f := c.File
		if f == nil || f.ID != i.FileID || f.Revision != i.NewRevision || !digestValid(i.NewHash) || f.Metadata == nil {
			return ErrConflict
		}
		mixes := c.Mixes
		if mixes == "" {
			mixes = "[]"
		}
		if i.Action == "restore" {
			// The restored source may itself have been a verified installation.
			if err := tx.QueryRow(`SELECT coalesce((SELECT mixes FROM managed_revisions WHERE file_id=? AND revision=? AND digest=?),'[]')`, i.FileID, i.NewRevision, i.NewHash).Scan(&mixes); err != nil {
				return err
			}
		}
		f.Metadata["media.verifiedDigest"] = i.NewHash
		if mixes != "" && mixes != "[]" {
			f.Metadata["media.verifiedMixes"] = mixes
		} else {
			delete(f.Metadata, "media.verifiedMixes")
		}
		if err := changed(tx.Exec(`UPDATE files SET size=?,modified=?,revision=?,metadata=? WHERE id=? AND present AND revision=? AND NOT managed_conflict`,
			f.Size, f.Modified, f.Revision, encode(f.Metadata), i.FileID, i.OldRevision)); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO managed_revisions(file_id,revision,digest,artifact_id,kind,mixes) VALUES(?,?,?,?,?,?)
			ON CONFLICT(file_id,revision,digest) DO UPDATE SET artifact_id=excluded.artifact_id,kind=excluded.kind,mixes=excluded.mixes
			WHERE excluded.kind='install' OR managed_revisions.kind<>'install'`,
			i.FileID, i.NewRevision, i.NewHash, i.ArtifactID, i.Action, mixes)
		return err
	})
}
