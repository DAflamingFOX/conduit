package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"conduit/internal/protocol"
	"conduit/internal/store"
)

var errDisabled = errors.New("reviewed file change requires authenticated access and an enabled, verified deployment")

type actorKey struct{}

func actor(ctx context.Context) string { v, _ := ctx.Value(actorKey{}).(string); return v }

func (s *Server) changeReady(action string, bytes int64) error {
	if action != "retire" && (!s.cfg.EnableReplacement || s.cfg.MediaCheckPath == "") {
		return errDisabled
	}
	if err := s.storageReady(); err != nil {
		return err
	}
	if held, err := s.db.Held(); err != nil {
		return err
	} else if held {
		return fmt.Errorf("%w: server on hold", store.ErrConflict)
	}
	if action == "install" {
		cfg, err := s.db.Safety()
		if err != nil {
			return err
		}
		if !protocol.Fits(s.mediaHealth.Snapshot(), bytes, cfg.FreePercent, 0) {
			return fmt.Errorf("%w: insufficient media capacity", store.ErrConflict)
		}
	}
	return nil
}

func (s *Server) previewInstall(ctx context.Context, id int64, handle string) (store.Review, error) {
	report, digest, err := s.checkComparison(ctx, id, handle, false)
	if err != nil {
		return store.Review{}, err
	}
	if !s.comparisons.begin(id) {
		return store.Review{}, store.ErrConflict
	}
	defer s.comparisons.end(id)
	item, err := s.db.PreviewChange("install", id)
	if err != nil {
		return store.Review{}, err
	}
	if item.Blocked != "" || item.ReportHash != report {
		return store.Review{}, fmt.Errorf("%w: replacement blocked or comparison stale", store.ErrConflict)
	}
	if err := s.changeReady("install", item.ReservedBytes); err != nil {
		return store.Review{}, err
	}
	if item.AfterBytes == item.BeforeBytes {
		return store.Review{}, fmt.Errorf("%w: %s", store.ErrConflict, equalSizeBlocker)
	}
	budget, err := s.db.InstallBudget(s.mediaHealth.Snapshot())
	if err != nil {
		slog.Error("install budget unavailable", "error", err)
		return store.Review{}, fmt.Errorf("%w: %s", store.ErrConflict, budgetUnavailableBlocker)
	}
	if err := budget.Check(item.ReservedBytes); err != nil {
		return store.Review{}, err
	}
	if err := s.checkChange(ctx, &item); err != nil {
		return store.Review{}, fmt.Errorf("%w: file, permissions or digest changed", store.ErrConflict)
	}
	// Hashing both files may outlive the comparison. Consume it only after
	// checking the pinned identities and snapshot again.
	if _, _, err := s.checkComparison(ctx, id, handle, true); err != nil {
		return store.Review{}, err
	}
	if err := ctx.Err(); err != nil {
		return store.Review{}, err
	}
	return s.db.SaveInstallReview(actor(ctx), item, digest, s.mediaHealth.Snapshot())
}

func (s *Server) previewChanges(ctx context.Context, user, action string, ids []int64) (store.Review, error) {
	if user == "" {
		return store.Review{}, errDisabled
	}
	if len(ids) < 1 || len(ids) > 100 || !slices.Contains([]string{"restore", "purge", "retire"}, action) {
		return store.Review{}, store.ErrInvalid
	}
	seen := map[int64]bool{}
	files := map[int64]bool{}
	items := make([]store.ChangeItem, 0, len(ids))
	ready := s.changeReady(action, 0)
	for _, id := range ids {
		if id <= 0 || seen[id] {
			return store.Review{}, store.ErrInvalid
		}
		seen[id] = true
		item, err := s.db.PreviewChange(action, id)
		if err != nil {
			return store.Review{}, err
		}
		if files[item.FileID] {
			return store.Review{}, store.ErrInvalid
		}
		files[item.FileID] = true
		if ready != nil {
			item.Blocked = ready.Error()
		} else if item.Blocked == "" {
			if err := s.checkChange(ctx, &item); err != nil {
				item.Blocked = "File, metadata or digest no longer matches verified evidence"
			}
		}
		items = append(items, item)
	}
	if err := ctx.Err(); err != nil {
		return store.Review{}, err
	}
	return s.db.SaveReview(user, items)
}

func (s *Server) confirmChanges(ctx context.Context, user, id string, acks []int64) (store.ChangeBatch, error) {
	if user == "" {
		return store.ChangeBatch{}, errDisabled
	}
	review, err := s.db.ReviewByID(user, id)
	if err != nil {
		return store.ChangeBatch{}, err
	}
	for _, item := range review.Items {
		if err := s.changeReady(item.Action, item.ReservedBytes); err != nil {
			return store.ChangeBatch{}, err
		}
		if item.Blocked != "" {
			return store.ChangeBatch{}, store.ErrConflict
		}
		before, after := item.OldIdentity, item.NewIdentity
		if err := s.checkChange(ctx, &item); err != nil || item.Blocked != "" || before != item.OldIdentity || after != item.NewIdentity {
			return store.ChangeBatch{}, fmt.Errorf("%w: file state changed, preview again", store.ErrConflict)
		}
	}
	if err := ctx.Err(); err != nil {
		return store.ChangeBatch{}, err
	}
	return s.db.StartBatch(user, id, acks, s.mediaHealth.Snapshot())
}

func (s *Server) runChange(item store.ChangeItem, automatic bool) error {
	s.indexMu.Lock()
	defer s.indexMu.Unlock()
	if item.Action == "purge" {
		s.purgeMu.Lock()
		defer s.purgeMu.Unlock()
	}
	if automatic {
		v, err := s.db.Safety()
		if err != nil {
			return err
		}
		if !v.AutoPurgeBackups {
			return errDisabled
		}
	}
	if err := s.changeReady(item.Action, item.ReservedBytes); err != nil {
		return err
	}
	if err := s.db.RecheckChange(item); err != nil {
		return err
	}
	before, after := item.OldIdentity, item.NewIdentity
	if err := s.checkChange(s.ctx, &item); err != nil || item.Blocked != "" || before != item.OldIdentity || after != item.NewIdentity {
		return store.ErrConflict
	}
	if err := s.db.Advance(item, "reserved", ""); err != nil {
		return err
	}
	return s.executeChange(s.ctx, item)
}

func (s *Server) runBatch(batch store.ChangeBatch, automatic bool) {
	defer s.events.send()
	failed := false
	for _, item := range batch.Items {
		if err := s.runChange(item, automatic); err != nil {
			failed = true
			slog.Warn("file change stopped", "batch", batch.ID, "change", item.ID, "error", err)
			// Never overwrite a prepared, exchanged or attention record with failure.
			current, e := s.db.Batch(batch.ID)
			if e == nil {
				for _, v := range current.Items {
					if v.ID == item.ID && v.Phase == "reserved" {
						e = s.db.Advance(v, "failed", "Change preconditions failed")
					}
				}
			}
			if e != nil {
				slog.Error("record change failure", "error", e)
			}
			break
		}
		s.events.send()
	}
	if err := s.db.EndBatch(batch.ID, failed); err != nil {
		slog.Error("finish batch", "batch", batch.ID, "error", err)
	}
}

func (s *Server) reconcileChanges(batchID int64) error {
	s.indexMu.Lock()
	defer s.indexMu.Unlock()
	pending, err := s.db.PendingChanges()
	if err != nil {
		return err
	}
	if batchID == 0 {
		seen := map[int64]bool{}
		for _, item := range pending {
			if !seen[item.BatchID] {
				if err := s.db.EndBatch(item.BatchID, true); err != nil {
					return err
				}
				seen[item.BatchID] = true
			}
		}
		pending, err = s.db.PendingChanges()
		if err != nil {
			return err
		}
	}
	found := false
	for _, item := range pending {
		if batchID != 0 && (item.BatchID != batchID || item.Phase != "attention") {
			continue
		}
		found = true
		err := s.changeReady(item.Action, 0)
		if err == nil || item.BackupState == "legacy" {
			err = s.recoverChange(s.ctx, item)
		}
		if err != nil {
			slog.Warn("change needs inspection", "change", item.ID, "error", err)
			if e := s.db.Advance(item, "attention", "Recovery requires verified file identities and a healthy enabled deployment"); e != nil {
				return e
			}
		}
		if e := s.db.EndBatch(item.BatchID, err != nil); e != nil {
			return e
		}
	}
	if batchID != 0 && !found {
		return store.ErrConflict
	}
	return nil
}

// One sweep, one file at a time. No delete occurs without a second check
// of the persisted opt-in under the same mutex as policy changes.
func (s *Server) purgeSchedule() {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			if err := s.purgeDue(); err != nil {
				slog.Warn("backup sweep stopped", "error", err)
			}
		}
	}
}
func (s *Server) purgeDue() error {
	cfg, err := s.db.Safety()
	if err != nil || !cfg.AutoPurgeBackups {
		return err
	}
	if err := s.changeReady("purge", 0); err != nil {
		return err
	}
	ids, err := s.db.DuePurges()
	if err != nil {
		return err
	}
	for _, id := range ids {
		const user = "system:purge"
		review, err := s.previewChanges(s.ctx, user, "purge", []int64{id})
		if err != nil {
			return err
		}
		var acks []int64
		for _, item := range review.Items {
			if len(item.Warnings)+len(item.Removed) > 0 {
				acks = append(acks, id)
			}
		}
		batch, err := s.confirmChanges(s.ctx, user, review.ReviewID, acks)
		if err != nil {
			return err
		}
		s.runBatch(batch, true)
		done, err := s.db.Batch(batch.ID)
		if err != nil {
			return err
		}
		if len(done.Items) != 1 || done.Items[0].Phase != "committed" {
			return store.ErrConflict
		}
	}
	return nil
}
