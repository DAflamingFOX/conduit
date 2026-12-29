package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"conduit/internal/safefile"
	"conduit/internal/store"
	"golang.org/x/sys/unix"
)

var errChangeReverted = errors.New("installed validation failed; exchange reverted")

// The caller serializes index changes. Keep both inode locks until the journal
// commits: after RENAME_EXCHANGE the lock on the old live file follows it.
func (s *Server) executeChange(ctx context.Context, item store.ChangeItem) (err error) {
	if err := s.storageReady(); err != nil {
		return err
	}
	v, err := s.db.ChangeSource(item.ArtifactID)
	if err != nil {
		return err
	}
	if item.ID <= 0 || item.Phase != "reserved" || v.Current.ID != item.FileID || v.Current.Path != item.Path {
		return store.ErrConflict
	}
	root, relative := s.media, item.Path
	if item.Action == "retire" {
		root, relative = s.stage, v.Artifact.Path
		if !strings.HasPrefix(relative, "results/") {
			return store.ErrConflict
		}
	} else if !s.cfg.EnableReplacement || s.cfg.MediaCheckSHA256 == "" || s.cfg.StagingCheckSHA256 == "" || v.Current.Revision != item.OldRevision {
		return store.ErrConflict
	}
	dir, err := changeParent(root, relative)
	if err != nil {
		return err
	}
	defer dir.Close()
	if item.Action != "retire" {
		if err := s.writableChange(dir, item.ReservedBytes); err != nil {
			return err
		}
	} else if err := dir.Sync(); err != nil {
		return err
	}
	old, err := changeOpen(dir, path.Base(relative))
	if err != nil {
		return err
	}
	defer old.Close()
	if err := changeLock(old); err != nil {
		return err
	}
	rev := item.OldRevision
	if item.Action == "retire" {
		rev = ""
	}
	if err := verifyChangeFile(ctx, old, item.OldIdentity, item.MetadataJSON, rev, item.OldHash); err != nil {
		return err
	}
	// Once scratch exists or a prepared intent is submitted, a failed SQL
	// transition or ambiguous inventory must never be treated as a clean abort.
	unsettled := false
	defer func() {
		if unsettled && err != nil && !errors.Is(err, errChangeReverted) {
			err = errors.Join(err, s.db.Advance(item, "attention", "change interrupted; verify inventory before rechecking"))
		}
	}()
	if item.Action == "retire" {
		unsettled = true
		return s.deleteChange(ctx, item, root, dir, relative, old, nil)
	}
	backup := path.Base(item.RelativeBackup)
	if path.Dir(item.RelativeBackup) != path.Dir(relative) || !strings.HasPrefix(backup, ".conduit-swap-") || backup == path.Base(relative) {
		return store.ErrConflict
	}
	reviewed := item
	var next *os.File
	switch item.Action {
	case "install":
		if backup != fmt.Sprintf(".conduit-swap-%d", item.ID) || item.AfterBytes != v.Artifact.Size || item.AfterBytes <= 0 || item.AfterBytes == item.BeforeBytes && item.NewHash != item.OldHash {
			return store.ErrConflict
		}
		fd, err := unix.Openat(int(dir.Fd()), backup, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
		if err != nil {
			unsettled = errors.Is(err, unix.EEXIST)
			return err
		}
		unsettled = true
		next = os.NewFile(uintptr(fd), backup)
	case "restore", "purge":
		next, err = changeOpen(dir, backup)
		if err != nil {
			return err
		}
	default:
		return store.ErrConflict
	}
	defer next.Close()
	if err := changeLock(next); err != nil {
		return err
	}
	if item.Action == "install" {
		if err := s.prepareCandidate(ctx, &item, v.Artifact, old, next); err != nil {
			return err
		}
		if err := s.exchangeNames(item, dir, old, next, false); err != nil {
			return err
		}
	} else if err := verifyChangeFile(ctx, next, item.NewIdentity, item.MetadataJSON, item.NewRevision, item.NewHash); err != nil {
		return err
	}
	if item.Action == "install" {
		if _, err := s.validateChange(ctx, v, old, path.Join(safefile.Path(dir), backup)); err != nil {
			return err
		}
	} else if item.Action == "purge" {
		if _, err := s.validateChange(ctx, v, next, path.Join(safefile.Path(dir), path.Base(relative))); err != nil {
			return err
		}
		unsettled = true
		return s.deleteChange(ctx, item, root, dir, item.RelativeBackup, next, old)
	}
	if err := s.verifyExchange(ctx, item, dir, old, next, false); err != nil {
		return err
	}
	if err := s.writableChange(dir, 0); err != nil {
		return err
	}
	if err := s.db.RecheckChange(reviewed); err != nil {
		return err
	}
	unsettled = true
	if err := s.db.Advance(item, "prepared", ""); err != nil {
		return err
	}
	item.Phase = "prepared"
	if err := s.swapChange(ctx, item, dir, old, next, false); err != nil {
		return err
	}
	if err := s.db.Advance(item, "exchanged", ""); err != nil {
		return err
	}
	item.Phase = "exchanged"
	return s.finishExchange(ctx, item, v, dir)
}

func (s *Server) prepareCandidate(ctx context.Context, item *store.ChangeItem, a store.Artifact, old, next *os.File) error {
	if !strings.HasPrefix(a.Path, "results/") {
		return store.ErrConflict
	}
	dir, err := changeParent(s.stage, a.Path)
	if err != nil {
		return err
	}
	defer dir.Close()
	staged, err := changeOpen(dir, path.Base(a.Path))
	if err != nil {
		return err
	}
	defer staged.Close()
	if err := checkChangeFile(staged, item.NewIdentity, "", ""); err != nil {
		return err
	}
	h := sha256.New()
	out := io.MultiWriter(next, h)
	buf := make([]byte, 128<<10)
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := staged.Read(buf)
		if n > 0 {
			if int64(n) > a.Size-written {
				return store.ErrConflict
			}
			if _, err := out.Write(buf[:n]); err != nil {
				return err
			}
			written += int64(n)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if written != a.Size || fmt.Sprintf("%x", h.Sum(nil)) != item.NewHash {
		return store.ErrConflict
	}
	if err := changeNamed(s.stage, dir, a.Path, staged); err != nil {
		return err
	}
	if err := copyChangeMetadata(old, next, item.MetadataJSON); err != nil {
		return err
	}
	item.NewIdentity, _, err = changeIdentity(next)
	if err != nil {
		return err
	}
	info, err := next.Stat()
	if err != nil {
		return err
	}
	item.NewRevision = revision(info)
	return nil
}

// Re-resolve the full path under the pinned root, not just the final component:
// a detached parent must not be accepted because its contents still match.
func changeNamed(root *os.Root, dir *os.File, relative string, f *os.File) error {
	current, err := changeParent(root, relative)
	if err != nil {
		return err
	}
	defer current.Close()
	entry, err := changeOpen(current, path.Base(relative))
	if err != nil {
		return err
	}
	defer entry.Close()
	for _, pair := range [][2]*os.File{{dir, current}, {f, entry}} {
		a, err := pair[0].Stat()
		if err != nil {
			return err
		}
		b, err := pair[1].Stat()
		if err != nil || !os.SameFile(a, b) {
			return errors.Join(err, store.ErrConflict)
		}
	}
	return nil
}

func (s *Server) exchangeNames(item store.ChangeItem, dir, old, next *os.File, exchanged bool) error {
	if exchanged {
		old, next = next, old
	}
	if err := changeNamed(s.media, dir, item.Path, old); err != nil {
		return err
	}
	return changeNamed(s.media, dir, item.RelativeBackup, next)
}

func (s *Server) verifyExchange(ctx context.Context, item store.ChangeItem, dir, old, next *os.File, exchanged bool) error {
	if err := verifyChangeFile(ctx, old, item.OldIdentity, item.MetadataJSON, item.OldRevision, item.OldHash); err != nil {
		return err
	}
	if err := verifyChangeFile(ctx, next, item.NewIdentity, item.MetadataJSON, item.NewRevision, item.NewHash); err != nil {
		return err
	}
	if err := s.exchangeNames(item, dir, old, next, exchanged); err != nil {
		return err
	}
	if err := changeTimes(old, item.MetadataJSON); err != nil {
		return err
	}
	return changeTimes(next, item.MetadataJSON)
}

func (s *Server) swapChange(ctx context.Context, item store.ChangeItem, dir, old, next *os.File, exchanged bool) error {
	// A hold stops new exchanges, not rollback of a rejected installation.
	if exchanged {
		if err := s.storageReady(); err != nil {
			return err
		}
	} else if err := s.changeReady(item.Action, 0); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.exchangeNames(item, dir, old, next, exchanged); err != nil {
		return err
	}
	fd := int(dir.Fd())
	if err := unix.Renameat2(fd, path.Base(item.Path), fd, path.Base(item.RelativeBackup), unix.RENAME_EXCHANGE); err != nil {
		return err
	}
	return dir.Sync()
}

// Also used at startup. Never infer which way an exchange went from size or
// timestamp. Reopen the installed name and its sibling, then verify both.
func (s *Server) finishExchange(ctx context.Context, item store.ChangeItem, v store.ChangeSource, dir *os.File) error {
	old, err := changeOpen(dir, path.Base(item.RelativeBackup))
	if err != nil {
		return err
	}
	defer old.Close()
	next, err := changeOpen(dir, path.Base(item.Path))
	if err != nil {
		return err
	}
	defer next.Close()
	if err := s.verifyExchange(ctx, item, dir, old, next, true); err != nil {
		return err
	}
	var commit store.ChangeCommit
	if item.Action == "install" {
		commit.Mixes, err = s.validateChange(ctx, v, old, path.Join(safefile.Path(dir), path.Base(item.Path)))
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if e := s.verifyExchange(ctx, item, dir, old, next, true); e != nil {
				return e
			}
			if e := s.swapChange(ctx, item, dir, old, next, true); e != nil {
				return e
			}
			if e := s.verifyExchange(ctx, item, dir, old, next, false); e != nil {
				return e
			}
			if e := s.db.Advance(item, "reverted", errChangeReverted.Error()); e != nil {
				return e
			}
			return errors.Join(errChangeReverted, err)
		}
	}
	info, err := next.Stat()
	if err != nil {
		return err
	}
	file := fileRecord(item.Path, info)
	file.ID, file.LibraryID = item.FileID, v.Current.LibraryID
	s.analyze(ctx, &file, next, info)
	commit.File = &file
	if err := s.verifyExchange(ctx, item, dir, old, next, true); err != nil {
		return err
	}
	if err := s.storageReady(); err != nil {
		return err
	}
	if item.Phase != "verified" {
		if err := s.db.Advance(item, "verified", ""); err != nil {
			return err
		}
		item.Phase = "verified"
	}
	return s.db.CommitChange(item, commit)
}

func (s *Server) deleteChange(ctx context.Context, item store.ChangeItem, root *os.Root, dir *os.File, relative string, victim, live *os.File) error {
	if live != nil {
		if err := verifyChangeFile(ctx, live, item.OldIdentity, item.MetadataJSON, item.OldRevision, item.OldHash); err != nil {
			return err
		}
		if err := verifyChangeFile(ctx, victim, item.NewIdentity, item.MetadataJSON, item.NewRevision, item.NewHash); err != nil {
			return err
		}
		if err := changeTimes(live, item.MetadataJSON); err != nil {
			return err
		}
	}
	if err := s.changeReady(item.Action, 0); err != nil {
		return err
	}
	if err := s.db.RecheckChange(item); err != nil {
		return err
	}
	var err error
	item.MetadataJSON, err = deletionMetadata(dir, item.MetadataJSON)
	if err != nil {
		return err
	}
	if err := s.db.Advance(item, "prepared", ""); err != nil {
		return err
	}
	item.Phase = "prepared"
	if err := ctx.Err(); err != nil {
		return err
	}
	if live != nil {
		if err := changeNamed(root, dir, item.Path, live); err != nil {
			return err
		}
	}
	if err := changeNamed(root, dir, relative, victim); err != nil {
		return err
	}
	if err := unix.Unlinkat(int(dir.Fd()), path.Base(relative), 0); err != nil {
		return err
	}
	if err := dir.Sync(); err != nil {
		return err
	}
	if err := s.db.Advance(item, "exchanged", ""); err != nil {
		return err
	}
	item.Phase = "exchanged"
	var st unix.Stat_t
	if err := unix.Fstat(int(victim.Fd()), &st); err != nil || st.Nlink != 0 {
		return errors.Join(err, store.ErrConflict)
	}
	if live != nil {
		if err := changeNamed(root, dir, item.Path, live); err != nil {
			return err
		}
	}
	if err := s.db.Advance(item, "verified", ""); err != nil {
		return err
	}
	item.Phase = "verified"
	return s.db.CommitChange(item, store.ChangeCommit{})
}
