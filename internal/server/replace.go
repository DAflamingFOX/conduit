package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"

	"conduit/internal/safefile"
	"conduit/internal/store"
)

var errDisabled = errors.New("source replacement is disabled")

type interruptibleReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r interruptibleReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

func promotionNames(file string, id int64) (string, string) {
	base := path.Dir(file)
	return path.Join(base, fmt.Sprintf(".conduit-next-%d", id)), path.Join(base, fmt.Sprintf(".conduit-backup-%d", id))
}

func (s *Server) replace(ctx context.Context, id int64) error {
	if !s.cfg.EnableReplacement {
		return errDisabled
	}
	s.indexMu.Lock()
	defer s.indexMu.Unlock()
	v, err := s.db.Replacement(id)
	if err != nil {
		return err
	}
	plan, err := s.registry.Plan(v.Workflow, v.Source.LibraryID, v.Source.Metadata)
	if err != nil {
		return err
	}
	op, err := replacementStep(plan, v)
	if err != nil {
		return err
	}
	source, original, err := s.currentSource(v.Source)
	if err != nil {
		return fmt.Errorf("%w: %v", store.ErrConflict, err)
	}
	defer source.Close()
	result, staged, err := safefile.OpenIn(s.stage, v.Artifact.Path)
	if err != nil {
		return err
	}
	defer result.Close()
	if staged.Size() != v.Artifact.Size {
		return fmt.Errorf("%w: staged size has changed", errRejected)
	}

	// Validation happens on the exact bytes that will be renamed on the source
	// filesystem, not on a mutable path under shared staging.
	tmp, backup := promotionNames(v.Source.Path, id)
	file, err := s.media.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("prepare replacement (is media writable?): %w", err)
	}
	defer file.Close()
	defer s.media.Remove(tmp)
	if _, err = io.Copy(file, interruptibleReader{ctx, result}); err != nil {
		return err
	}
	if err = file.Chmod(original.Mode().Perm()); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Size() != staged.Size() || revision(info) == v.Source.Revision {
		return fmt.Errorf("%w: ambiguous replacement revision", errRejected)
	}
	if err := s.registry.ValidateOutput(ctx, plan, op, safefile.Path(source), path.Join(s.media.Name(), tmp), v.Source.Metadata); err != nil {
		return fmt.Errorf("%w: %v", errRejected, err)
	}
	updated := fileRecord(v.Source.Path, info)
	updated.ID = v.Source.ID
	s.analyze(ctx, &updated, file, info)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.db.StartPromotion(v, updated.Revision); err != nil {
		return err
	}
	if err := s.commitRename(v.Source, original, info, tmp, backup); err != nil {
		return errors.Join(err, s.db.ResolvePromotion(id, nil))
	}
	// Never roll an already-renamed file back on a database error. The durable
	// promotion intent is reconciled against the actual revision on startup.
	return s.db.ResolvePromotion(id, &updated)
}

func (s *Server) commitRename(f store.File, original, next os.FileInfo, tmp, backup string) error {
	if err := s.unchanged(f, original); err != nil {
		return err
	}
	if err := s.media.Link(f.Path, backup); err != nil {
		return fmt.Errorf("cannot secure backup: %w", err)
	}
	if err := s.unchanged(f, original); err != nil {
		s.media.Remove(backup)
		return err
	}
	if actual, err := s.media.Lstat(tmp); err != nil || !os.SameFile(next, actual) || revision(next) != revision(actual) {
		s.media.Remove(backup)
		return errors.New("replacement changed during validation")
	}
	if err := s.media.Rename(tmp, f.Path); err != nil {
		s.media.Remove(backup)
		return err
	}
	return nil
}

func (s *Server) recoverPromotions() error {
	pending, err := s.db.PendingPromotions()
	if err != nil {
		return err
	}
	for _, p := range pending {
		if err := s.recoverOne(p); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) recoverOne(p store.Promotion) error {
	file, info, err := safefile.OpenIn(s.media, p.Path)
	if err != nil {
		return err
	}
	defer file.Close()
	if revision(info) != p.Revision {
		tmp, backup := promotionNames(p.Path, p.ArtifactID)
		if b, err := s.media.Lstat(backup); err == nil && os.SameFile(b, info) {
			s.media.Remove(backup)
		}
		if n, err := s.media.Lstat(tmp); err == nil && revision(n) == p.Revision {
			s.media.Remove(tmp)
		}
		return s.db.ResolvePromotion(p.ArtifactID, nil)
	}
	updated := fileRecord(p.Path, info)
	updated.ID = p.FileID
	s.analyze(s.ctx, &updated, file, info)
	return s.db.ResolvePromotion(p.ArtifactID, &updated)
}
