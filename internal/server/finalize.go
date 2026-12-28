package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"syscall"

	"conduit/internal/engine"
	"conduit/internal/protocol"
	"conduit/internal/safefile"
	"conduit/internal/store"
)

var errRejected = errors.New("output rejected")

func (s *Server) complete(ctx context.Context, r protocol.Report) error {
	if r.Token == "" || r.Error != "" {
		return store.ErrInvalid
	}
	if _, loaded := s.finalizing.LoadOrStore(r.Token, true); loaded {
		return store.ErrLease
	}
	defer s.finalizing.Delete(r.Token)
	x, err := s.db.Execution(r)
	if err != nil {
		return err
	}
	if err = s.accept(ctx, r, x); err == nil {
		return nil
	}
	if errors.Is(err, store.ErrLease) || errors.Is(err, store.ErrSession) || ctx.Err() != nil {
		return err
	}
	// Do not expose an attempt's private token through UI-visible filesystem errors.
	r.Error = "Output validation failed: " + strings.ReplaceAll(err.Error(), r.Token, "<lease>")
	if err := s.db.Finish(r, nil); err != nil {
		return err
	}
	return fmt.Errorf("%w: %s", errRejected, r.Error)
}

func (s *Server) currentSource(f store.File) (*os.File, os.FileInfo, error) {
	file, info, err := safefile.OpenIn(s.media, f.Path)
	if err != nil {
		return nil, nil, err
	}
	if revision(info) != f.Revision {
		file.Close()
		return nil, nil, errors.New("source changed since indexing")
	}
	return file, info, nil
}

func (s *Server) unchanged(f store.File, previous os.FileInfo) error {
	current, err := s.media.Lstat(f.Path)
	if err != nil || !os.SameFile(previous, current) || revision(current) != f.Revision {
		return errors.New("source changed during validation")
	}
	return nil
}

// A process killed during upload or validation cannot run deferred cleanup.
// Only reclaim private attempt directories; never traverse accepted results.
func (s *Server) cleanUploads() error {
	for _, root := range []string{"incoming", ".validating"} {
		dir, err := s.stage.Open(root)
		if err != nil {
			return err
		}
		entries, err := dir.ReadDir(-1)
		dir.Close()
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			discard, err := s.db.DiscardableUpload(entry.Name())
			if err != nil {
				return err
			}
			if discard {
				if err := s.stage.RemoveAll(path.Join(root, entry.Name())); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (s *Server) accept(ctx context.Context, r protocol.Report, x store.Execution) error {
	source, info, err := s.currentSource(x.Source)
	if err != nil {
		return err
	}
	defer source.Close()
	plan, err := s.registry.Plan(x.Workflow, x.Source.LibraryID, x.Source.Metadata)
	if err != nil {
		return err
	}
	// Move the entire upload out of the worker-visible subtree before inspection.
	// No worker-supplied paths or filenames are used to construct result paths.
	incoming := path.Join("incoming", r.Token)
	base := fmt.Sprintf("job-%d-attempt-%d", x.JobID, x.AttemptID)
	checking := path.Join(".validating", r.Token)
	result := path.Join("results", base)
	// A reconnect with the same live lease can resume a validation interrupted
	// by a server restart, without submitting a second upload.
	if _, err := s.stage.Lstat(checking); errors.Is(err, os.ErrNotExist) {
		if dir, err := s.stage.Lstat(incoming); err != nil || !dir.IsDir() {
			return errors.New("missing incoming directory")
		}
		if err := s.stage.Rename(incoming, checking); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	cleanup := checking
	defer func() {
		if cleanup != "" && !(ctx.Err() != nil && cleanup == checking) {
			s.stage.RemoveAll(cleanup)
		}
	}()
	dir, err := s.stage.OpenFile(checking, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	expected := 0
	for _, op := range plan {
		if op.Publish {
			expected++
		}
	}
	entries, err := dir.ReadDir(expected + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if len(entries) != expected {
		return fmt.Errorf("expected %d published outputs", expected)
	}
	outputs := make([]store.Artifact, 0, expected)
	for _, op := range plan {
		if !op.Publish {
			continue
		}
		name := op.Filename()
		out := path.Join(safefile.Path(dir), name)
		if err := s.registry.ValidateOutput(ctx, plan, op, safefile.Path(source), out, x.Source.Metadata); err != nil {
			return fmt.Errorf("%s: %w", op.ID, err)
		}
		info, err := os.Lstat(out)
		if err != nil {
			return err
		}
		outputs = append(outputs, store.Artifact{Step: op.ID, Path: path.Join(result, name), Size: info.Size(),
			Replaceable: op.Replaceable && strings.EqualFold(op.Extension, path.Ext(x.Source.Path))})
	}
	if err := s.unchanged(x.Source, info); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.stage.Rename(checking, result); err != nil {
		return err
	}
	cleanup = result
	if err := s.db.Finish(r, outputs); err != nil {
		return err
	}
	cleanup = ""
	return nil
}

func replacementStep(plan engine.Plan, v store.Replacement) (engine.Operation, error) {
	for _, op := range plan {
		if op.ID == v.Artifact.Step && op.Publish && op.Replaceable && strings.EqualFold(op.Extension, path.Ext(v.Source.Path)) {
			return op, nil
		}
	}
	return engine.Operation{}, errors.New("not a replaceable output")
}
