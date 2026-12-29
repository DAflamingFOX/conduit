package store

import "time"

func (s *Store) ExpiredRejections() ([]UploadIntent, error) {
	rows, err := s.db.Query(`SELECT r.attempt_id,r.relative_dir,r.inventory,r.state FROM rejections r JOIN attempts a ON a.id=r.attempt_id JOIN safety_settings cfg ON cfg.id=1 WHERE a.status IN ('failed','expired') AND r.state='retained' AND r.created<=?-cfg.failed_retention_days*? ORDER BY r.created LIMIT 50`, s.millis(), (24 * time.Hour).Milliseconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []UploadIntent
	for rows.Next() {
		var u UploadIntent
		if err := rows.Scan(&u.AttemptID, &u.Path, &u.Inventory, &u.State); err != nil {
			return nil, err
		}
		list = append(list, u)
	}
	return list, rows.Err()
}

const dueBackups = ` FROM file_changes i JOIN files f ON f.id=i.file_id
	JOIN libraries l ON l.id=f.library_id
	JOIN managed_revisions m ON m.file_id=f.id AND m.revision=f.revision AND m.digest=i.new_hash AND m.artifact_id=i.artifact_id
	WHERE i.phase='committed' AND i.action='install' AND i.backup_state='installed' AND m.kind='install'
	AND f.present AND f.revision=i.new_revision AND NOT l.archived AND NOT l.scanning
	AND NOT EXISTS(SELECT 1 FROM fenced_files WHERE file_id=f.id)
	AND NOT EXISTS(SELECT 1 FROM jobs WHERE file_id=f.id AND finished=0)
	AND i.backup_expires<=? AND i.finished<=`

func (s *Store) PurgePreview(days int) (count int, cutoff int64, err error) {
	if days < 1 || days > 3650 {
		return 0, 0, ErrInvalid
	}
	now := s.millis()
	cutoff = now - int64(days)*86400000
	err = s.db.QueryRow(`SELECT count(*)`+dueBackups+`?`, now, cutoff).Scan(&count)
	return
}

func (s *Store) DuePurges() ([]int64, error) {
	now := s.millis()
	rows, err := s.db.Query(`SELECT i.artifact_id`+dueBackups+`?-(SELECT backup_days FROM safety_settings)*86400000
		AND (SELECT auto_purge_backups FROM safety_settings) AND NOT EXISTS(SELECT 1 FROM safety_holds)
		ORDER BY i.finished,i.id LIMIT 100`, now, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
