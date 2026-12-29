package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"

	"conduit/internal/safefile"
	"conduit/internal/store"
	"golang.org/x/sys/unix"
)

// Legacy intents predate digest and inode evidence. Even a plausible rename
// cannot be distinguished from a substitution, so only report the inventory.
func legacyInventory(dir *os.File, item store.ChangeItem) error {
	observe := func(name string) string {
		info, err := os.Lstat(path.Join(safefile.Path(dir), name))
		switch {
		case errors.Is(err, os.ErrNotExist):
			return "absent"
		case err != nil:
			return "inaccessible"
		case !info.Mode().IsRegular():
			return "not regular"
		case revision(info) == item.OldRevision && item.OldRevision == item.NewRevision:
			return "ambiguous revision"
		case revision(info) == item.OldRevision:
			return "original revision"
		case revision(info) == item.NewRevision:
			return "target revision"
		default:
			return "unknown revision"
		}
	}
	return fmt.Errorf("legacy change lacks identity proof: live=%s, next=%s, backup=%s",
		observe(path.Base(item.Path)), observe(fmt.Sprintf(".conduit-next-%d", item.ArtifactID)),
		observe(fmt.Sprintf(".conduit-backup-%d", item.ArtifactID)))
}

func recoveryOpen(dir *os.File, name string) (*os.File, error) {
	f, err := changeOpen(dir, name)
	if err != nil {
		return nil, err
	}
	if err := changeLock(f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// The caller holds indexMu and leaves any error fenced in attention. Never
// resume an unperformed exchange or deletion, even with a valid review.
func (s *Server) recoverChange(ctx context.Context, item store.ChangeItem) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if item.BackupState == "legacy" {
		dir, err := changeParent(s.media, item.Path)
		if err != nil {
			return err
		}
		defer dir.Close()
		return legacyInventory(dir, item)
	}
	v, err := s.db.ChangeSource(item.ArtifactID)
	if err != nil {
		return err
	}
	prior := item.Phase
	if prior == "attention" {
		prior, err = s.db.PreAttention(item.ID)
		if err != nil {
			return err
		}
	}
	root, livePath := s.media, item.Path
	if item.Action == "retire" {
		root, livePath = s.stage, v.Artifact.Path
	}
	dir, err := changeParent(root, livePath)
	if err != nil {
		return err
	}
	defer dir.Close()
	if item.Action != "retire" {
		if err := changeWritableDir(dir); err != nil {
			return err
		}
	}
	// Recheck names after potentially long descriptor reads, including the
	// directory itself: a missing leaf in a different directory proves nothing.
	checkParent := func() error {
		current, err := changeParent(root, livePath)
		if err != nil {
			return err
		}
		defer current.Close()
		a, err := current.Stat()
		if err != nil {
			return err
		}
		b, err := dir.Stat()
		if err != nil || !os.SameFile(a, b) {
			return store.ErrConflict
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return s.changeReady(item.Action, 0)
	}
	if item.Action == "retire" {
		return s.recoverDeletion(ctx, item, prior, dir, path.Base(livePath), checkParent)
	}
	liveName := path.Base(item.Path)
	live, err := recoveryOpen(dir, liveName)
	if err != nil {
		return err
	}
	defer live.Close()
	checkLive := func() error {
		if err := checkParent(); err != nil {
			return err
		}
		return recoveryName(dir, liveName, live)
	}
	if path.Dir(item.RelativeBackup) != path.Dir(item.Path) {
		return store.ErrConflict
	}
	backup := path.Base(item.RelativeBackup)
	if item.Action == "purge" {
		if err := verifyChangeFile(ctx, live, item.OldIdentity, item.MetadataJSON, item.OldRevision, item.OldHash); err != nil {
			return err
		}
		return s.recoverDeletion(ctx, item, prior, dir, backup, checkLive)
	}
	if item.Action != "install" && item.Action != "restore" {
		return store.ErrInvalid
	}
	return s.recoverPair(ctx, item, v, prior, dir, live, backup, checkLive)
}

func (s *Server) recoverPair(ctx context.Context, item store.ChangeItem, v store.ChangeSource, prior string, dir, live *os.File, backup string, checkLive func() error) error {
	id, _, err := changeIdentity(live)
	if err != nil {
		return err
	}
	swapped := id != item.OldIdentity
	old, next := item.OldIdentity, item.NewIdentity
	oldRev, nextRev := item.OldRevision, item.NewRevision
	oldHash, nextHash := item.OldHash, item.NewHash
	if swapped {
		if prior == "reserved" {
			return store.ErrConflict
		}
		old, next = next, old
		oldRev, nextRev = nextRev, oldRev
		oldHash, nextHash = nextHash, oldHash
	}
	if err := verifyChangeFile(ctx, live, old, item.MetadataJSON, oldRev, oldHash); err != nil {
		return err
	}
	other, err := recoveryOpen(dir, backup)
	if errors.Is(err, os.ErrNotExist) && item.Action == "install" && !swapped && (prior == "reserved" || prior == "prepared") {
		if err := checkLive(); err != nil {
			return err
		}
		return s.db.Advance(item, "failed", "interrupted before exchange")
	}
	if err != nil {
		return err
	}
	defer other.Close()
	// Before prepare, the recorded second inode belongs to staging. A sibling
	// found here could be foreign or half-written, never delete it.
	if prior == "reserved" && item.Action == "install" {
		return errors.New("unidentified swap file before preparation")
	}
	if err := verifyChangeFile(ctx, other, next, item.MetadataJSON, nextRev, nextHash); err != nil {
		return err
	}
	if err := checkLive(); err != nil {
		return err
	}
	if err := checkChangeFile(live, old, item.MetadataJSON, oldRev); err != nil {
		return err
	}
	if err := recoveryName(dir, backup, other); err != nil {
		return err
	}
	if !swapped {
		if prior == "exchanged" || prior == "verified" {
			return s.db.Advance(item, "reverted", "recovered reverse exchange; displaced file retained")
		}
		if item.Action == "install" {
			if prior != "prepared" || backup != fmt.Sprintf(".conduit-swap-%d", item.ID) {
				return store.ErrConflict
			}
			if err := checkChangeFile(other, next, item.MetadataJSON, nextRev); err != nil {
				return err
			}
			if err := unix.Unlinkat(int(dir.Fd()), backup, 0); err != nil {
				return err
			}
			if err := dir.Sync(); err != nil {
				return err
			}
		}
		return s.db.Advance(item, "failed", "interrupted before exchange")
	}
	if item.Phase != "exchanged" && item.Phase != "verified" {
		if err := s.db.Advance(item, "exchanged", ""); err != nil {
			return err
		}
		item.Phase = "exchanged"
	}
	err = s.finishExchange(ctx, item, v, dir)
	if errors.Is(err, errChangeReverted) {
		return nil
	}
	return err
}

func recoveryName(dir *os.File, name string, f *os.File) error {
	current, err := os.Lstat(path.Join(safefile.Path(dir), name))
	if err != nil {
		return err
	}
	pinned, err := f.Stat()
	if err != nil || !singleRegular(current) || !os.SameFile(current, pinned) {
		return store.ErrConflict
	}
	return nil
}

func (s *Server) recoverDeletion(ctx context.Context, item store.ChangeItem, prior string, dir *os.File, name string, check func() error) error {
	if prior != "reserved" {
		if err := verifyChangeParent(dir, item.MetadataJSON); err != nil {
			return err
		}
	}
	target, err := recoveryOpen(dir, name)
	if err == nil {
		defer target.Close()
		if prior != "reserved" && prior != "prepared" {
			return errors.New("file reappeared after deletion")
		}
		id, rev, hash := item.NewIdentity, item.NewRevision, item.NewHash
		if item.Action == "retire" {
			id, rev, hash = item.OldIdentity, "", item.OldHash
		}
		if err := verifyChangeFile(ctx, target, id, item.MetadataJSON, rev, hash); err != nil {
			return err
		}
		if err := check(); err != nil {
			return err
		}
		if err := recoveryName(dir, name, target); err != nil {
			return err
		}
		return s.db.Advance(item, "failed", "interrupted before deletion")
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if prior != "prepared" && prior != "exchanged" && prior != "verified" {
		return errors.New("file missing before deletion was prepared")
	}
	if err := dir.Sync(); err != nil {
		return err
	}
	if err := check(); err != nil {
		return err
	}
	if _, err := os.Lstat(path.Join(safefile.Path(dir), name)); !errors.Is(err, os.ErrNotExist) {
		return store.ErrConflict
	}
	if item.Phase != "verified" {
		if err := s.db.Advance(item, "verified", ""); err != nil {
			return err
		}
		item.Phase = "verified"
	}
	return s.db.CommitChange(item, store.ChangeCommit{})
}
