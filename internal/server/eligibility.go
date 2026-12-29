package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"

	"conduit/internal/engine"
	"conduit/internal/safefile"
	"conduit/internal/store"
)

func (s *Server) changePlan(v store.ChangeSource) (engine.Plan, engine.Operation, error) {
	plan, err := s.registry.Plan(v.Workflow, v.Source.LibraryID, v.Source.Metadata)
	if err != nil {
		return nil, engine.Operation{}, err
	}
	op, err := replacementStep(plan, v)
	return plan, op, err
}

// The exchange protocol pins the parent of outputPath and checks both
// identities and digests around validation, including after the exchange.
func (s *Server) validateChange(ctx context.Context, v store.ChangeSource, source *os.File, outputPath string) (string, error) {
	plan, op, err := s.changePlan(v)
	if err != nil {
		return "", err
	}
	var findings []engine.Finding
	var mixes string
	record := func(f engine.Finding) {
		findings = append(findings, f)
		if f.Kind == "integrity" && f.Reason == "Full render verified" && string(f.Data) != "null" {
			mixes = string(f.Data)
		}
	}
	if err := s.registry.ValidateOutput(ctx, plan, op, safefile.Path(source), outputPath, v.Source.Metadata, record); err != nil {
		return "", err
	}
	if artifactDecision(plan, op, findings, false) != v.Check.Decision {
		return "", errors.New("render no longer meets the reviewed replacement policy")
	}
	return mixes, nil
}

// Fill identities only on preview. Execution must verify, not adopt, what
// the operator saw. Hash via the open descriptor, then resolve the path again.
func reviewedFile(ctx context.Context, dir *os.File, name string, identity, metadata *string, rev, hash string) (os.FileInfo, error) {
	f, err := changeOpen(dir, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if *identity == "" {
		id, data, err := changeIdentity(f)
		if err != nil {
			return nil, err
		}
		*identity = id
		if metadata != nil {
			*metadata = data
		}
	}
	var data string
	if metadata != nil {
		data = *metadata
	}
	if err := verifyChangeFile(ctx, f, *identity, data, rev, hash); err != nil {
		return nil, err
	}
	current, err := changeOpen(dir, name)
	if err != nil {
		return nil, err
	}
	defer current.Close()
	if err := checkChangeFile(current, *identity, data, rev); err != nil {
		return nil, err
	}
	return current.Stat()
}

func (s *Server) checkChange(ctx context.Context, item *store.ChangeItem) error {
	v, err := s.db.ChangeSource(item.ArtifactID)
	if err != nil {
		return err
	}
	if item.Path != v.Source.Path || item.FileID != v.Source.ID || (item.ID != 0 && (item.OldIdentity == "" || item.MetadataJSON == "" || (item.Action != "retire" && item.NewIdentity == ""))) {
		return store.ErrConflict
	}
	if item.Action == "install" || item.Action == "retire" {
		staged := v.Artifact.Path
		if staged != fmt.Sprintf("results/job-%d-attempt-%d/%s", v.JobID, v.AttemptID, path.Base(staged)) {
			return store.ErrConflict
		}
		dir, err := changeParent(s.stage, staged)
		if err != nil {
			return err
		}
		defer dir.Close()
		identity, metadata := &item.NewIdentity, (*string)(nil)
		if item.Action == "retire" {
			if item.OldHash != v.Check.OutputSHA256 || item.BeforeBytes != v.Artifact.Size {
				return store.ErrConflict
			}
			identity, metadata = &item.OldIdentity, &item.MetadataJSON
		}
		info, err := reviewedFile(ctx, dir, path.Base(staged), identity, metadata, "", v.Check.OutputSHA256)
		if err != nil {
			return err
		}
		if info.Size() != v.Artifact.Size {
			return store.ErrConflict
		}
		if item.Action == "retire" {
			return nil
		}
	}
	if _, _, err := s.changePlan(v); err != nil {
		return err
	}
	if item.OldRevision != v.Current.Revision {
		return store.ErrConflict
	}
	dir, err := changeParent(s.media, item.Path)
	if err != nil {
		return err
	}
	defer dir.Close()
	var space int64
	if item.Action == "install" {
		space = v.Artifact.Size
	}
	if err := s.writableChange(dir, space); err != nil {
		return err
	}
	info, err := reviewedFile(ctx, dir, path.Base(item.Path), &item.OldIdentity, &item.MetadataJSON, item.OldRevision, item.OldHash)
	if err != nil {
		return err
	}
	switch item.Action {
	case "install":
		if item.OldRevision != v.Source.Revision || item.OldHash != v.Check.SourceSHA256 || item.NewHash != v.Check.OutputSHA256 || item.AfterBytes != space {
			return store.ErrConflict
		}
		next := fmt.Sprintf("%d:%d", info.ModTime().UnixNano(), space)
		if item.OldRevision == next || item.NewHash == item.OldHash {
			return errors.New("replacement would not produce a distinct indexed revision")
		}
		if item.ID != 0 && item.NewRevision != next {
			return store.ErrConflict
		}
		item.NewRevision = next
		return nil
	case "restore", "purge":
		if v.Install == nil || item.OldHash != v.Check.OutputSHA256 || item.NewHash != v.Check.SourceSHA256 || item.RelativeBackup != v.Install.RelativeBackup || path.Dir(item.RelativeBackup) != path.Dir(item.Path) || item.NewIdentity == "" || item.OldIdentity != v.Install.NewIdentity || item.NewIdentity != v.Install.OldIdentity {
			return store.ErrConflict
		}
		_, err := reviewedFile(ctx, dir, path.Base(item.RelativeBackup), &item.NewIdentity, &item.MetadataJSON, item.NewRevision, item.NewHash)
		return err
	default:
		return store.ErrInvalid
	}
}
