package store

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// SeedWorker imports the old shared token exactly once. Revoked rows also
// count: retaining the original token file can never undo a revocation.
func (s *Store) SeedWorker(id, token string) error {
	if (id != "" && !workerID.MatchString(id)) || strings.TrimSpace(token) == "" {
		return fmt.Errorf("%w: invalid bootstrap worker ID or token", ErrInvalid)
	}
	return s.write(func(tx *sql.Tx) error {
		var seeded, legacy, known bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM worker_credentials),
			EXISTS(SELECT 1 FROM workers),EXISTS(SELECT 1 FROM workers WHERE id=?)`, id).Scan(&seeded, &legacy, &known); err != nil || seeded {
			return err
		}
		if legacy && (id == "" || !known) {
			return fmt.Errorf("%w: set BOOTSTRAP_WORKER_ID to one existing worker ID before importing the shared key", ErrInvalid)
		}
		if id == "" {
			id = "worker-1"
		}
		digest := sha256.Sum256([]byte(token))
		_, err := tx.Exec(`INSERT INTO worker_credentials(worker_id,digest,created) VALUES(?,?,?)`, id, digest[:], s.millis())
		return err
	})
}

func (s *Store) AuthenticateWorker(id, token string) (int64, error) {
	var stored []byte
	var generation int64
	err := s.db.QueryRow(`SELECT digest,generation FROM worker_credentials WHERE worker_id=? AND revoked IS NULL`, id).Scan(&stored, &generation)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrSession
	}
	if err != nil {
		return 0, err
	}
	digest := sha256.Sum256([]byte(token))
	if subtle.ConstantTimeCompare(stored, digest[:]) != 1 {
		return 0, ErrSession
	}
	return generation, nil
}

func (s *Store) Credential(id, action string) (string, error) {
	if !workerID.MatchString(id) || (action != "issue" && action != "rotate" && action != "revoke") {
		return "", ErrInvalid
	}
	var key string
	var digest [sha256.Size]byte
	if action != "revoke" {
		var raw [32]byte
		rand.Read(raw[:])
		key = hex.EncodeToString(raw[:])
		digest = sha256.Sum256([]byte(key))
	}
	err := s.write(func(tx *sql.Tx) error {
		now := s.millis()
		var err error
		switch action {
		case "issue":
			return changed(tx.Exec(`INSERT INTO worker_credentials(worker_id,digest,created) VALUES(?,?,?)
				ON CONFLICT(worker_id) DO UPDATE SET digest=excluded.digest,created=excluded.created,
				generation=generation+1,revoked=NULL WHERE revoked IS NOT NULL`, id, digest[:], now))
		case "rotate":
			err = changed(tx.Exec(`UPDATE worker_credentials SET digest=?,created=?,generation=generation+1
				WHERE worker_id=? AND revoked IS NULL`, digest[:], now, id))
		case "revoke":
			err = changed(tx.Exec(`UPDATE worker_credentials SET revoked=?,generation=generation+1
				WHERE worker_id=? AND revoked IS NULL`, now, id))
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE workers SET paused=1,session='',last_seen=0,measured=0,admission='{}',blocked='' WHERE id=?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE jobs SET status='cancelled',finished=?,error='Worker credential invalidated'
			WHERE worker_id=? AND status='running'`, now, id); err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE attempts SET status='cancelled',finished=?,error='Worker credential invalidated'
			WHERE worker_id=? AND status='running'`, now, id)
		return err
	})
	if err != nil {
		return "", err
	}
	return key, nil
}

func (s *Store) Audit(actor, method, route, ids string, status int) error {
	_, err := s.db.Exec(`INSERT INTO audit_events(created,actor,method,route,ids,status) VALUES(?,?,?,?,?,?)`,
		s.millis(), actor, method, route, ids, status)
	return err
}
