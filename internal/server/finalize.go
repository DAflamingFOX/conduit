package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strconv"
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
	if err := s.storageReady(); err != nil {
		return err
	}
	evidence := store.FinishEvidence{
		Checks: make(map[string]store.ArtifactCheck), Frames: make(map[string]*store.FramePages), FailureKind: "validation",
	}
	if err = s.accept(ctx, r, x, &evidence); err == nil {
		return nil
	}
	if errors.Is(err, store.ErrLease) || errors.Is(err, store.ErrSession) || ctx.Err() != nil {
		return err
	}
	// Do not expose an attempt's private token through UI-visible filesystem errors.
	r.Error = "Output validation failed: " + strings.ReplaceAll(err.Error(), r.Token, "<lease>")
	if strings.Contains(r.Error, "/") || len(r.Error) > 512 {
		r.Error = "Output validation failed; inspect staged inventory and server checks"
	}
	evidence.Server = append(evidence.Server, engine.Finding{Kind: "integrity", Status: "fail", Reason: r.Error})
	if err := s.db.Finish(r, nil, evidence); err != nil {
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
	if err := s.reconcileUploads(); err != nil {
		return err
	}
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

func (s *Server) accept(ctx context.Context, r protocol.Report, x store.Execution, evidence *store.FinishEvidence) error {
	source, info, err := s.currentSource(x.Source)
	if err != nil {
		evidence.FailureKind = "sourceChanged"
		return err
	}
	defer source.Close()
	if !singleRegular(info) {
		return errors.New("source has hard-link aliases")
	}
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
		if err := s.moveUpload(incoming, checking); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	names := make(map[string]uploadIdentity)
	for _, op := range plan {
		if n, _ := strconv.Atoi(op.Config["sampleDuration"]); n > 0 {
			evidence.Sampled = true
		}
		if op.Publish {
			names[op.Filename()] = uploadIdentity{}
		}
	}
	inventory, size, err := s.inventory(checking, names)
	if err != nil {
		return err
	}
	_, budget, err := protocol.Budget(plan, info.Size())
	if err != nil || size > budget {
		evidence.FailureKind = "storage"
		return errors.New("upload exceeded staging budget")
	}
	u := store.UploadIntent{AttemptID: x.AttemptID, Token: r.Token, Inventory: inventory, Bytes: size}
	dir, err := s.stage.OpenFile(checking, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	sourceHash, err := digestFile(ctx, source)
	if err != nil {
		return err
	}
	outputs := make([]store.Artifact, 0, len(names))
	for _, op := range plan {
		if !op.Publish {
			continue
		}
		name := op.Filename()
		out := path.Join(safefile.Path(dir), name)
		candidate, opened, err := safefile.OpenIn(s.stage, path.Join(checking, name))
		if err != nil {
			return err
		}
		defer candidate.Close()
		if !singleRegular(opened) || fileIdentity(opened) != names[name] {
			return errors.New("substituted upload")
		}
		start := len(evidence.Server)
		record := func(f engine.Finding) { evidence.Server = append(evidence.Server, f) }
		frames := &store.FramePages{}
		validation := engine.WithFrameCollector(ctx, frames)
		if err := s.registry.ValidateOutput(validation, plan, op, safefile.Path(source), out, x.Source.Metadata, record); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if s.matchesUpload(checking, u) {
				u.Path = rejectedPath(x.AttemptID)
				u.State = "intent"
				if e := s.db.BeginUploadMove(u); e != nil {
					return e
				}
				if e := s.moveUpload(checking, u.Path); e != nil {
					return e
				}
				if e := s.db.SetUploadState(u, "moved"); e != nil {
					return e
				}
			}
			return fmt.Errorf("%s: %w", op.ID, err)
		}
		hash, err := digestFile(ctx, candidate)
		if err != nil {
			return err
		}
		current, err := candidate.Stat()
		if err != nil || !singleRegular(current) || fileIdentity(current) != names[name] {
			return errors.New("output changed during verification")
		}
		record(engine.Finding{Step: op.ID, Kind: "integrity", Status: "pass", Reason: "Output validated and hashed"})
		findings := evidence.Server[start:]
		decision := artifactDecision(plan, op, findings, evidence.Sampled)
		evidence.Frames[op.ID] = frames
		evidence.Checks[op.ID] = store.ArtifactCheck{SourceSHA256: sourceHash, OutputSHA256: hash, Decision: decision, Report: findings}
		outputs = append(outputs, store.Artifact{Step: op.ID, Path: path.Join(result, name), Size: opened.Size(), Replaceable: op.Replaceable && strings.EqualFold(op.Extension, path.Ext(x.Source.Path))})
	}
	if err := s.unchanged(x.Source, info); err != nil {
		evidence.FailureKind = "sourceChanged"
		return err
	}
	if current, err := source.Stat(); err != nil || !singleRegular(current) || fileIdentity(info) != fileIdentity(current) {
		return errors.New("source changed during verification")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.matchesUpload(checking, u) {
		return errors.New("upload changed during verification")
	}
	if err := s.storageReady(); err != nil {
		evidence.FailureKind = "storage"
		return err
	}
	settings, err := s.db.Safety()
	if err != nil {
		return err
	}
	if !protocol.Fits(s.stageHealth.Snapshot(), 0, settings.FreePercent, 0) {
		evidence.FailureKind = "storage"
		return errors.New("staging free-space floor reached")
	}
	u.Path = result
	u.State = "publishing"
	if err := s.db.BeginUploadMove(u); err != nil {
		return err
	}
	if err := s.moveUpload(checking, result); err != nil {
		return err
	}
	if !s.matchesUpload(result, u) {
		return errors.New("publication identity mismatch")
	}
	evidence.FailureKind = ""
	return s.db.Finish(r, outputs, *evidence)
}

func artifactDecision(plan engine.Plan, op engine.Operation, findings []engine.Finding, sampled bool) string {
	if sampled || len(plan) != 1 || !op.Publish || !op.Replaceable || op.Passthrough || op.Input != "source" || op.Processor != "media.render" {
		return "ineligible"
	}
	decision := "verified"
	full := false
	for _, f := range findings {
		if f.Step != op.ID {
			return "ineligible"
		}
		if f.Kind == "streams" && f.Status == "warning" && f.Reason == "Reviewed track removal" {
			decision = "review"
			continue
		}
		if f.Status != "pass" {
			return "ineligible"
		}
		if f.Kind == "integrity" && f.Reason == "Full render verified" {
			full = true
		}
	}
	if !full {
		return "ineligible"
	}
	return decision
}

func replacementStep(plan engine.Plan, v store.ChangeSource) (engine.Operation, error) {
	if len(plan) == 1 {
		op := plan[0]
		decision := artifactDecision(plan, op, v.Check.Report, false)
		if op.ID == v.Artifact.Step && decision != "ineligible" && decision == v.Check.Decision && strings.EqualFold(op.Extension, path.Ext(v.Source.Path)) {
			return op, nil
		}
	}
	return engine.Operation{}, errors.New("not a replaceable output")
}
