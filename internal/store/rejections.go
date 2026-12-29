package store

import "database/sql"

// UploadIntent is private to the coordinator. Never return Token to administrators.
type UploadIntent struct {
	AttemptID                             int64
	Token, Path, State, Status, Inventory string
	Bytes                                 int64
}

func (s *Store) BeginUploadMove(u UploadIntent) error {
	return s.write(func(tx *sql.Tx) error {
		return changed(tx.Exec(`INSERT INTO rejections(attempt_id,relative_dir,created,bytes,state,inventory)
 SELECT id,?,?,?,?,? FROM attempts WHERE id=? AND token=? AND status='running' AND expires>?
 ON CONFLICT(attempt_id) DO UPDATE SET relative_dir=excluded.relative_dir,state=excluded.state WHERE rejections.state='publishing' AND rejections.inventory=excluded.inventory`, u.Path, s.millis(), u.Bytes, u.State, u.Inventory, u.AttemptID, u.Token, s.millis()))
	})
}

func (s *Store) SetUploadState(u UploadIntent, state string) error {
	return changed(s.db.Exec(`UPDATE rejections SET state=?,relative_dir=? WHERE attempt_id=? AND state=? AND inventory=?`, state, u.Path, u.AttemptID, u.State, u.Inventory))
}

func (s *Store) PendingUploads() ([]UploadIntent, error) {
	rows, err := s.db.Query(`SELECT a.id,a.token,r.relative_dir,r.state,a.status,r.inventory,r.bytes FROM rejections r JOIN attempts a ON a.id=r.attempt_id WHERE r.state IN ('publishing','intent','moved','retiring')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UploadIntent
	for rows.Next() {
		var u UploadIntent
		if err := rows.Scan(&u.AttemptID, &u.Token, &u.Path, &u.State, &u.Status, &u.Inventory, &u.Bytes); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
