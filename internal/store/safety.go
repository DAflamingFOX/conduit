package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

type SafetySettings struct {
	FreePercent         int  `json:"freePercent"`
	CacheFloorGB        int  `json:"cacheFloorGB"`
	FailureLimit        int  `json:"failureLimit"`
	RejectionPercent    int  `json:"rejectionPercent"`
	FailedRetentionDays int  `json:"failedRetentionDays"`
	DailyReplacements   int  `json:"dailyReplacements"`
	BackupDays          int  `json:"backupDays"`
	AutoPurgeBackups    bool `json:"autoPurgeBackups"`
}

// PUT is a complete policy replacement. In particular, omission must never
// silently lower the cache floor to zero or turn off an existing protection.
func (v *SafetySettings) UnmarshalJSON(data []byte) error {
	var fields map[string]*json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	keys := [...]string{"freePercent", "cacheFloorGB", "failureLimit", "rejectionPercent", "failedRetentionDays", "dailyReplacements", "backupDays", "autoPurgeBackups"}
	if len(fields) != len(keys) {
		return ErrInvalid
	}
	for _, key := range keys {
		if fields[key] == nil {
			return fmt.Errorf("%w: %s is required", ErrInvalid, key)
		}
	}
	type policy SafetySettings
	return json.Unmarshal(data, (*policy)(v))
}

func safety(r reader) (v SafetySettings, err error) {
	err = r.QueryRow(`SELECT free_percent,cache_floor_gb,failure_limit,rejection_percent,failed_retention_days,
		daily_replacements,backup_days,auto_purge_backups FROM safety_settings`).Scan(&v.FreePercent, &v.CacheFloorGB,
		&v.FailureLimit, &v.RejectionPercent, &v.FailedRetentionDays, &v.DailyReplacements, &v.BackupDays, &v.AutoPurgeBackups)
	return
}

func (s *Store) Safety() (SafetySettings, error) { return safety(s.db) }

func (s *Store) SetSafety(v SafetySettings) error {
	if v.FreePercent < 1 || v.FreePercent > 90 || v.CacheFloorGB < 0 || v.CacheFloorGB > 10000 ||
		v.FailureLimit < 1 || v.FailureLimit > 20 || v.RejectionPercent < 1 || v.RejectionPercent > 100 ||
		v.FailedRetentionDays < 1 || v.FailedRetentionDays > 365 || v.DailyReplacements < 1 || v.DailyReplacements > 1000 ||
		v.BackupDays < 1 || v.BackupDays > 3650 {
		return ErrInvalid
	}
	return changed(s.db.Exec(`UPDATE safety_settings SET free_percent=?,cache_floor_gb=?,failure_limit=?,rejection_percent=?,
		failed_retention_days=?,daily_replacements=?,backup_days=?,auto_purge_backups=?,revision=revision+1`,
		v.FreePercent, v.CacheFloorGB, v.FailureLimit, v.RejectionPercent, v.FailedRetentionDays, v.DailyReplacements,
		v.BackupDays, v.AutoPurgeBackups))
}

type SafetyEvent struct {
	ID      int64  `json:"id"`
	Created int64  `json:"created"`
	Scope   string `json:"scope"`
	Subject string `json:"subject"`
	Kind    string `json:"kind"`
	Reason  string `json:"reason"`
	Cleared int64  `json:"cleared"`
}

func (s *Store) events(filter string, args ...any) ([]SafetyEvent, error) {
	rows, err := s.db.Query(`SELECT id,created,scope,subject,kind,reason,cleared FROM safety_events `+filter, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []SafetyEvent{}
	for rows.Next() {
		var e SafetyEvent
		if err := rows.Scan(&e.ID, &e.Created, &e.Scope, &e.Subject, &e.Kind, &e.Reason, &e.Cleared); err != nil {
			return nil, err
		}
		items = append(items, e)
	}
	return items, rows.Err()
}

func (s *Store) SafetyEvents(limit, offset int) (v Page[SafetyEvent], err error) {
	if err = s.db.QueryRow(`SELECT count(*) FROM safety_events`).Scan(&v.Total); err != nil {
		return
	}
	v.Items, err = s.events(`ORDER BY id DESC LIMIT ? OFFSET ?`, limit, offset)
	return
}

func (s *Store) Holds() ([]SafetyEvent, error) {
	return s.events(`WHERE cleared=0 ORDER BY id DESC`)
}

func (s *Store) Held() (held bool, err error) {
	err = s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM safety_holds WHERE scope='server')`).Scan(&held)
	return
}

func trip(tx *sql.Tx, now int64, scope, subject, kind, reason string) error {
	_, err := tx.Exec(`INSERT INTO safety_events(created,scope,subject,kind,reason) VALUES(?,?,?,?,?)
		ON CONFLICT(scope,subject) WHERE cleared=0 DO NOTHING`, now, scope, subject, kind, reason)
	return err
}

func (s *Store) TripStorage(reason string) error {
	return s.write(func(tx *sql.Tx) error {
		return trip(tx, s.millis(), "server", "storage", "storage", reason)
	})
}

func (s *Store) SetHold(paused bool) error {
	return s.write(func(tx *sql.Tx) error {
		if paused {
			return trip(tx, s.millis(), "server", "drain", "operator", "Server drained by operator")
		}
		_, err := tx.Exec(`UPDATE safety_events SET cleared=? WHERE scope='server' AND subject='drain' AND cleared=0`, s.millis())
		return err
	})
}

func (s *Store) Resume(scope, id string, healthy bool) error {
	if id == "" || !(scope == "worker" || scope == "workflow" || scope == "server" && id == "storage") {
		return ErrInvalid
	}
	if !healthy {
		return fmt.Errorf("%w: server storage is not healthy", ErrConflict)
	}
	return s.write(func(tx *sql.Tx) error {
		now := s.millis()
		if scope == "worker" {
			var raw string
			err := tx.QueryRow(`SELECT w.admission FROM workers w JOIN safety_events e ON e.subject=w.id
				WHERE w.id=? AND e.scope='worker' AND e.cleared=0 AND w.measured>=e.created
				AND w.measured BETWEEN ? AND ?`, id, now-15000, now).Scan(&raw)
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: fresh worker reading required", ErrConflict)
			}
			if err != nil {
				return err
			}
			var a Admission
			if err := json.Unmarshal([]byte(raw), &a); err != nil {
				return err
			}
			v, err := safety(tx)
			if err != nil {
				return err
			}
			if !a.Healthy(v) {
				return fmt.Errorf("%w: worker storage is not healthy", ErrConflict)
			}
		}
		if err := changed(tx.Exec(`UPDATE safety_events SET cleared=? WHERE scope=? AND subject=? AND cleared=0`, now, scope, id)); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM safety_counters WHERE scope=? AND subject=?`, scope, id)
		return err
	})
}
