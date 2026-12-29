package store

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"conduit/internal/protocol"
	"conduit/internal/safefile"
)

func (s *Store) SaveReview(actor string, items []ChangeItem) (Review, error) {
	if strings.TrimSpace(actor) == "" || len(items) == 0 || len(items) > 100 {
		return Review{}, ErrInvalid
	}
	action := items[0].Action
	switch action {
	case "install", "restore", "purge", "retire":
	default:
		return Review{}, ErrInvalid
	}
	seen := make(map[int64]bool, len(items))
	for _, item := range items {
		if item.ID != 0 || item.BatchID != 0 || item.Action != action || item.ArtifactID <= 0 || item.FileID <= 0 || seen[item.FileID] {
			return Review{}, ErrInvalid
		}
		seen[item.FileID] = true
	}
	v := Review{ReviewID: token(), Items: items}
	err := s.write(func(tx *sql.Tx) error {
		now := s.millis()
		v.Expires = now + (10 * time.Minute).Milliseconds()
		if _, err := tx.Exec(`DELETE FROM reviews WHERE expires<=?`, now); err != nil {
			return err
		}
		if action == "restore" {
			type order struct{ finished, id int64 }
			commits := make(map[int64]order, len(items))
			for _, item := range items {
				var o order
				err := tx.QueryRow(`SELECT finished,id FROM file_changes WHERE artifact_id=? AND action='install' AND phase='committed'`, item.ArtifactID).Scan(&o.finished, &o.id)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				commits[item.ArtifactID] = o
			}
			slices.SortStableFunc(items, func(a, b ChangeItem) int {
				x, y := commits[a.ArtifactID], commits[b.ArtifactID]
				return cmp.Or(cmp.Compare(y.finished, x.finished), cmp.Compare(y.id, x.id))
			})
		}
		_, err := tx.Exec(`INSERT INTO reviews(id,actor,expires,items_json) VALUES(?,?,?,?)`, v.ReviewID, actor, v.Expires, encode(items))
		return err
	})
	return v, err
}

func reviewByID(r reader, actor, id string, now int64) (Review, error) {
	var raw string
	v := Review{ReviewID: id}
	err := r.QueryRow(`SELECT expires,items_json FROM reviews WHERE id=? AND actor=? AND NOT used AND expires>?`, id, actor, now).Scan(&v.Expires, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Review{}, fmt.Errorf("%w: review is unavailable or expired", ErrConflict)
	}
	if err != nil {
		return Review{}, err
	}
	err = json.Unmarshal([]byte(raw), &v.Items)
	return v, err
}

func (s *Store) ReviewByID(actor, id string) (Review, error) {
	return reviewByID(s.db, actor, id, s.millis())
}

func checkAcknowledgments(items []ChangeItem, acks []int64) error {
	seen := make(map[int64]bool, len(acks))
	for _, id := range acks {
		if id <= 0 || seen[id] {
			return ErrInvalid
		}
		seen[id] = true
	}
	for _, item := range items {
		if len(item.Warnings)+len(item.Removed) > 0 {
			if !seen[item.ArtifactID] {
				return fmt.Errorf("%w: acknowledge artifact %d", ErrConflict, item.ArtifactID)
			}
			delete(seen, item.ArtifactID)
		}
	}
	if len(seen) != 0 {
		return ErrInvalid
	}
	return nil
}

// Filesystem-specific observations are bound in the server-issued review and
// rechecked against pinned descriptors by the caller, never inside Store.write.
func checkReviewed(r reader, item ChangeItem, now int64) error {
	x, err := previewChange(r, item.Action, item.ArtifactID, item.ID, now)
	if err != nil {
		return err
	}
	if item.Blocked != "" || x.Blocked != "" || x.ReportHash != item.ReportHash || x.FileID != item.FileID || x.Path != item.Path ||
		x.WorkflowID != item.WorkflowID || x.Version != item.Version || x.AnalysisID != item.AnalysisID ||
		x.OldHash != item.OldHash || x.NewHash != item.NewHash || x.OldRevision != item.OldRevision ||
		x.BeforeBytes != item.BeforeBytes || x.AfterBytes != item.AfterBytes || x.ReservedBytes != item.ReservedBytes ||
		!slices.Equal(x.Removed, item.Removed) || !slices.Equal(x.Warnings, item.Warnings) {
		return fmt.Errorf("%w: blocked or stale artifact %d", ErrConflict, item.ArtifactID)
	}
	if item.Action == "restore" || item.Action == "purge" {
		if x.NewRevision != item.NewRevision || x.RelativeBackup != item.RelativeBackup || x.OldIdentity != item.OldIdentity ||
			x.NewIdentity != item.NewIdentity || x.MetadataJSON != item.MetadataJSON || x.BackupExpires != item.BackupExpires {
			return fmt.Errorf("%w: backup changed", ErrConflict)
		}
	}
	return nil
}

func checkInstallBudget(tx *sql.Tx, policy SafetySettings, items []ChangeItem, media safefile.Capacity, now int64) error {
	var count int
	var reserved int64
	err := tx.QueryRow(`SELECT (SELECT count(*) FROM file_changes WHERE action='install' AND phase='committed' AND finished>?) + count(*),
		coalesce(sum(reserved_bytes),0) FROM pending_changes WHERE action='install'`, now-(24*time.Hour).Milliseconds()).Scan(&count, &reserved)
	if err != nil {
		return err
	}
	if count+len(items) > policy.DailyReplacements {
		return fmt.Errorf("%w: rolling 24-hour installation limit", ErrConflict)
	}
	for _, item := range items {
		if item.ReservedBytes <= 0 || item.ReservedBytes > math.MaxInt64-reserved {
			return fmt.Errorf("%w: invalid media reservation", ErrConflict)
		}
		reserved += item.ReservedBytes
	}
	if !protocol.Fits(media, reserved, policy.FreePercent, 0) {
		return fmt.Errorf("%w: insufficient media capacity", ErrConflict)
	}
	return nil
}

func (s *Store) StartBatch(actor, reviewID string, acks []int64, media safefile.Capacity) (ChangeBatch, error) {
	var b ChangeBatch
	err := s.write(func(tx *sql.Tx) error {
		now := s.millis()
		v, err := reviewByID(tx, actor, reviewID, now)
		if err != nil {
			return err
		}
		if err := checkAcknowledgments(v.Items, acks); err != nil {
			return err
		}
		b = ChangeBatch{Action: v.Items[0].Action, Actor: actor, State: "running", Items: v.Items}
		policy, err := safety(tx)
		if err != nil {
			return err
		}
		if actor == "system:purge" && (b.Action != "purge" || !policy.AutoPurgeBackups) {
			return ErrConflict
		}
		for _, item := range b.Items {
			if err := checkReviewed(tx, item, now); err != nil {
				return err
			}
		}
		if b.Action == "install" {
			if err := checkInstallBudget(tx, policy, b.Items, media, now); err != nil {
				return err
			}
		}
		if err := changed(tx.Exec(`UPDATE reviews SET used=1 WHERE id=? AND NOT used AND expires>?`, reviewID, s.millis())); err != nil {
			return err
		}
		if err := tx.QueryRow(`INSERT INTO change_batches(actor,action,created) VALUES(?,?,?) RETURNING id`, actor, b.Action, now).Scan(&b.ID); err != nil {
			return err
		}
		for n := range b.Items {
			item := &b.Items[n]
			item.BatchID, item.Created = b.ID, now
			if err := reserveChange(tx, item); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return ChangeBatch{}, err
	}
	return b, nil
}

func (s *Store) RecheckChange(item ChangeItem) error {
	return s.write(func(tx *sql.Tx) error {
		var actor string
		err := tx.QueryRow(`SELECT b.actor FROM pending_changes c JOIN change_batches b ON b.id=c.batch_id
			WHERE c.id=? AND c.batch_id=? AND c.artifact_id=? AND c.action=? AND c.report_hash=?
			AND c.phase='reserved' AND b.state='running' AND c.relative_backup=? AND c.old_identity=? AND c.new_identity=?
			AND c.metadata_json=? AND c.new_revision=?`,
			item.ID, item.BatchID, item.ArtifactID, item.Action, item.ReportHash, item.RelativeBackup,
			item.OldIdentity, item.NewIdentity, item.MetadataJSON, item.NewRevision).Scan(&actor)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if actor == "system:purge" {
			policy, err := safety(tx)
			if err != nil {
				return err
			}
			if !policy.AutoPurgeBackups {
				return ErrConflict
			}
		}
		return checkReviewed(tx, item, s.millis())
	})
}
