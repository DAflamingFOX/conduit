package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"conduit/internal/engine"
	"conduit/internal/protocol"
	"conduit/internal/safefile"
	"conduit/internal/store"
)

type projectedOperation struct {
	ID      string         `json:"id"`
	Kind    string         `json:"kind"`
	Config  engine.Config  `json:"config"`
	Preview engine.Preview `json:"preview"`
	Outputs []string       `json:"outputs"`
}

func (s *Server) project(ctx context.Context, f store.File, plan engine.Plan, workers []store.Worker, overrides store.AnalysisOverrides) (store.AnalysisItem, error) {
	item := store.AnalysisItem{FileID: f.ID, Revision: f.Revision, Path: f.Path, Size: f.Size, Category: "other", Metadata: f.Metadata, Overrides: overrides}
	source, info, err := s.currentSource(f)
	if err != nil {
		return item, errors.New("source unavailable or changed since indexing")
	}
	defer source.Close()
	d := &item.Details
	cache, stage, err := protocol.Budget(plan, f.Size)
	if err != nil {
		return item, err
	}
	d.CacheBudgetBytes, d.StageBudgetBytes = &cache, &stage
	d.Workers = []string{}
	for _, worker := range workers {
		if worker.Online && plan.Compatible(worker.Capabilities) {
			d.Workers = append(d.Workers, worker.ID)
		}
	}
	ops := make([]projectedOperation, 0, len(plan))
	for _, op := range plan {
		d.Required = append(d.Required, op.Processor)
		d.Required = append(d.Required, op.Requires...)
		p := engine.Preview{Category: "other", Reasons: []string{"No source preview available; output changes unknown"}}
		adapter := s.registry[op.Processor]
		if previewer, ok := adapter.(engine.Previewer); ok && op.Input == "source" {
			task := engine.Task{Input: safefile.Path(source), Original: true, Config: op.Config, Metadata: f.Metadata}
			if reviewer, ok := adapter.(engine.Reviewer); ok && len(plan) == 1 && op.Publish {
				if len(overrides.KeepIndices) > 0 || overrides.NativeLanguages != "" {
					task.Metadata, err = reviewer.Review(ctx, task, overrides.KeepIndices, overrides.NativeLanguages)
					if err != nil {
						return item, fmt.Errorf("%w: %v", store.ErrInvalid, err)
					}
					item.Metadata = task.Metadata
					item.Overrides.NativeLanguages = task.Metadata["media.reviewNative"]
				}
				d.Correctable = true
			}
			p, err = previewer.Preview(ctx, task)
			if err != nil {
				return item, err
			}
			var flags struct{ Protected, NeedsReview, Provisional bool }
			if len(p.Details) > 0 {
				if err = json.Unmarshal(p.Details, &flags); err != nil {
					return item, err
				}
			}
			d.Protected = d.Protected || flags.Protected
			d.NeedsReview = d.NeedsReview || flags.NeedsReview
			d.Provisional = d.Provisional || flags.Provisional || p.Category == "sample"
			if len(plan) == 1 && op.Publish {
				item.Category = p.Category
			}
		} else {
			d.NeedsReview = true
		}
		d.Reasons = append(d.Reasons, p.Reasons...)
		ops = append(ops, projectedOperation{op.ID, op.Processor, op.Config, p, []string{op.Filename()}})
	}
	d.Correctable = d.Correctable && !d.Provisional
	if !d.Correctable && (len(overrides.KeepIndices) > 0 || overrides.NativeLanguages != "") {
		return item, store.ErrInvalid
	}
	slices.Sort(d.Required)
	d.Required = slices.Compact(d.Required)
	d.Operations, err = json.Marshal(ops)
	if err != nil {
		return item, err
	}
	return item, s.unchanged(f, info)
}

func (s *Server) projectFile(ctx context.Context, w engine.Workflow, f store.File, workers []store.Worker, o store.AnalysisOverrides) (store.AnalysisItem, error) {
	plan, err := s.registry.Plan(w, f.LibraryID, f.Metadata)
	if reason := f.Metadata["media.error"]; reason != "" && (slices.ContainsFunc(w.Rules, func(c engine.Condition) bool { return strings.HasPrefix(c.Field, "media.") }) || slices.ContainsFunc(plan, func(op engine.Operation) bool { return strings.HasPrefix(op.Processor, "media.") })) {
		return store.AnalysisItem{}, errors.New(reason)
	}
	if errors.Is(err, engine.ErrNotApplicable) {
		return store.AnalysisItem{Category: "skipped", Details: store.AnalysisDetails{Reasons: []string{err.Error()}}}, nil
	}
	if err != nil {
		return store.AnalysisItem{}, err
	}
	return s.project(ctx, f, plan, workers, o)
}

func (s *Server) runAnalysis(ctx context.Context, id int64) error {
	w, err := s.db.AnalysisWorkflow(id)
	if err != nil {
		return err
	}
	var after int64
	for ctx.Err() == nil {
		files, err := s.db.AnalysisFiles(id, after)
		if err != nil || len(files) == 0 {
			return err
		}
		workers, err := s.db.Workers()
		if err != nil {
			return err
		}
		for n, f := range files {
			if err := ctx.Err(); err != nil {
				return err
			}
			item, err := s.projectFile(ctx, w, f, workers, store.AnalysisOverrides{})
			if err != nil {
				reason := err.Error()
				item = store.AnalysisItem{Category: "blocked", Details: store.AnalysisDetails{Reasons: []string{reason[:min(512, len(reason))]}, NeedsReview: true}}
			}
			item.AnalysisID = id
			item.FileID = f.ID
			item.Revision = f.Revision
			item.Path = f.Path
			item.Size = f.Size
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := s.db.RecordAnalysis(item); err != nil {
				return err
			}
			after = f.ID
			if (n+1)%25 == 0 {
				s.events.send()
			}
		}
	}
	return ctx.Err()
}

func (s *Server) startAnalysis(library, workflow int64, version int) (any, error) {
	if library <= 0 || workflow <= 0 || version <= 0 {
		return nil, store.ErrInvalid
	}
	id, err := s.db.BeginAnalysis(library, workflow, version)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.analysisCancels.Store(id, cancel)
	s.wg.Go(func() {
		defer s.events.send()
		defer cancel()
		defer s.analysisCancels.Delete(id)
		err := s.runAnalysis(ctx, id)
		if ctx.Err() != nil {
			return
		}
		status, message := "completed", ""
		if err != nil {
			status, message = "failed", "Analysis interrupted; check scan and workflow version"
			slog.Warn("analysis failed", "id", id, "error", err)
		}
		err = s.db.FinishAnalysis(id, status, message)
		if status == "completed" && err != nil {
			err = s.db.FinishAnalysis(id, "failed", "Analysis snapshot no longer current")
		}
		if err != nil && !errors.Is(err, store.ErrConflict) {
			slog.Error("finish analysis", "error", err)
		}
	})
	return map[string]int64{"id": id}, nil
}
