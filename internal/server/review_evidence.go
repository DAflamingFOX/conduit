package server

import (
	"context"
	"errors"

	"conduit/internal/engine"
	"conduit/internal/store"
)

// The comparison handler has authenticated the operator, serialized verification
// for this artifact and hashed both pinned files. Never revalidate a corrupt
// manifest as if it were an older report.
func (s *Server) reviewEvidence(ctx context.Context, v store.ChangeSource, reportHash string, files comparisonFiles) (store.ReviewEvidence, error) {
	e, err := s.db.ReviewEvidence(v.Artifact.ID)
	if !errors.Is(err, store.ErrLegacyEvidence) {
		return e, err
	}
	plan, op, err := s.changePlan(v)
	if err != nil {
		return store.ReviewEvidence{}, err
	}
	frames := &store.FramePages{}
	var findings []engine.Finding
	record := func(f engine.Finding) { findings = append(findings, f) }
	validation := engine.WithFrameCollector(ctx, frames)
	if err := s.registry.ValidatePinnedOutput(validation, plan, op, files.source, files.result, v.Source.Metadata, record); err != nil {
		return store.ReviewEvidence{}, err
	}
	if artifactDecision(plan, op, findings, false) != v.Check.Decision {
		return store.ReviewEvidence{}, store.ErrConflict
	}
	current, err := s.openComparison(ctx, snapshotOf(v, reportHash))
	if err != nil {
		return store.ReviewEvidence{}, err
	}
	defer current.close()
	if current.pins != files.pins {
		return store.ReviewEvidence{}, store.ErrConflict
	}
	return s.db.AttachReviewEvidence(ctx, v, reportHash, findings, frames)
}
