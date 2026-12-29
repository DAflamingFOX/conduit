package server

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"conduit/internal/store"
)

const (
	equalSizeBlocker         = "Replacement would not produce a distinct indexed revision"
	budgetUnavailableBlocker = "Installation capacity and limits could not be verified"
)

// installBlocker combines structural and advisory budget checks for one
// candidate after persisted and deployment blockers have already been applied.
func installBlocker(budget store.InstallBudget, budgetErr error, before, after int64) string {
	if after == before {
		return equalSizeBlocker
	}
	if budgetErr != nil {
		return budgetUnavailableBlocker
	}
	if err := budget.Check(after); err != nil {
		return err.Error()
	}
	return ""
}

// Keep only immutable bindings, not open descriptors, reports or approval state.
// Restart, eviction and expiry all require fresh verification.
type comparison struct {
	user, digest string
	expires      time.Time
	snapshot     comparisonSnapshot
	pins         comparisonPins
}

type comparisonSnapshot struct {
	artifact, job, attempt, file, library int64
	workflow                              int64
	version                               int
	path, result, revision, report        string
	sourceHash, resultHash                string
	sourceSize, resultSize                int64
}

func snapshotOf(v store.ChangeSource, report string) comparisonSnapshot {
	return comparisonSnapshot{
		artifact: v.Artifact.ID, job: v.JobID, attempt: v.AttemptID,
		file: v.Source.ID, library: v.Source.LibraryID, workflow: v.Workflow.ID, version: v.Workflow.Version,
		path: v.Source.Path, result: v.Artifact.Path, revision: v.Source.Revision, report: report,
		sourceHash: v.Check.SourceSHA256, resultHash: v.Check.OutputSHA256,
		sourceSize: v.Source.Size, resultSize: v.Artifact.Size,
	}
}

type comparisonSessions struct {
	mu        sync.Mutex
	verifying map[int64]bool
	live      map[string]*comparison
}

func (c *comparisonSessions) begin(id int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.verifying) >= 2 || c.verifying[id] {
		return false
	}
	if c.verifying == nil {
		c.verifying = make(map[int64]bool)
	}
	c.verifying[id] = true
	return true
}

func (c *comparisonSessions) end(id int64) {
	c.mu.Lock()
	delete(c.verifying, id)
	c.mu.Unlock()
}

func (c *comparisonSessions) add(pair *comparison) string {
	handle := rand.Text()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.live == nil {
		c.live = make(map[string]*comparison)
	}
	now := time.Now()
	var oldest string
	for key, entry := range c.live {
		if !now.Before(entry.expires) {
			delete(c.live, key)
		} else if oldest == "" || entry.expires.Before(c.live[oldest].expires) {
			oldest = key
		}
	}
	if len(c.live) >= 64 {
		delete(c.live, oldest)
	}
	c.live[handle] = pair
	return handle
}

func (c *comparisonSessions) lookup(user string, id int64, handle string, consume bool) *comparison {
	c.mu.Lock()
	defer c.mu.Unlock()
	pair := c.live[handle]
	if pair == nil || user == "" || pair.user != user || pair.snapshot.artifact != id {
		return nil
	}
	if !time.Now().Before(pair.expires) {
		delete(c.live, handle)
		return nil
	}
	if consume {
		delete(c.live, handle)
	}
	return pair
}

func (s *Server) comparisonRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/replacements/{id}/compare", s.admin(s.compare))
	mux.HandleFunc("GET /api/replacements/{id}/{handle}/frames", s.admin(s.comparisonFrames))
	for _, side := range []string{"source", "result"} {
		mux.HandleFunc("GET /api/replacements/{id}/{handle}/"+side, func(w http.ResponseWriter, r *http.Request) {
			s.serveComparison(w, r, side)
		})
	}
}

func (s *Server) compare(r *http.Request) (any, error) {
	ctx := r.Context()
	if actor(ctx) == "" {
		return nil, errDisabled
	}
	id, err := resourceID(r)
	if err != nil {
		return nil, err
	}
	if err := decode(r, &struct{}{}); err != nil {
		return nil, err
	}
	if !s.comparisons.begin(id) {
		return nil, fmt.Errorf("%w: comparison verification busy; try again", store.ErrConflict)
	}
	defer s.comparisons.end(id)
	v, report, _, err := s.db.PendingReplacement(id)
	if err != nil {
		return nil, err
	}
	_, op, err := s.changePlan(v)
	if err != nil || v.Artifact.Path != fmt.Sprintf("results/job-%d-attempt-%d/%s", v.JobID, v.AttemptID, op.Filename()) {
		return nil, fmt.Errorf("%w: replacement plan no longer matches the verified output", store.ErrConflict)
	}
	pair := &comparison{user: actor(ctx), snapshot: snapshotOf(v, report)}
	files, err := s.openComparison(ctx, pair.snapshot)
	if err != nil {
		return nil, staleComparison
	}
	defer files.close()
	pair.pins = files.pins
	if got, err := digestFile(ctx, files.source); err != nil || got != v.Check.SourceSHA256 {
		return nil, staleComparison
	}
	if got, err := digestFile(ctx, files.result); err != nil || got != v.Check.OutputSHA256 {
		return nil, staleComparison
	}
	evidence, err := s.reviewEvidence(ctx, v, report, files)
	if err != nil || evidence.Digest == "" {
		return nil, fmt.Errorf("%w: complete review evidence could not be verified; result remains staged", store.ErrConflict)
	}
	pair.digest = evidence.Digest
	current, blocked, err := s.currentComparison(ctx, pair)
	if err != nil {
		return nil, err
	}
	current.close()
	if blocked == "" {
		if ready := s.changeReady("install", v.Artifact.Size); ready != nil {
			blocked = ready.Error()
		}
	}
	if blocked == "" {
		budget, err := s.db.InstallBudget(s.mediaHealth.Snapshot())
		if err != nil {
			slog.Error("install budget unavailable", "error", err)
		}
		blocked = installBlocker(budget, err, v.Source.Size, v.Artifact.Size)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pair.expires = time.Now().Add(6 * time.Hour)
	return map[string]any{
		"handle": s.comparisons.add(pair), "expires": pair.expires.UnixMilli(), "path": v.Source.Path,
		"blocked": blocked, "findings": evidence.Findings, "quality": evidence.Quality,
		"sourceOffset": evidence.SourceOffset, "resultOffset": evidence.ResultOffset,
	}, nil
}

var staleComparison = fmt.Errorf("%w: comparison expired or files or evidence changed; compare again", store.ErrConflict)

func (s *Server) currentComparison(ctx context.Context, pair *comparison) (comparisonFiles, string, error) {
	id := pair.snapshot.artifact
	v, report, blocked, err := s.db.PendingReplacement(id)
	if err != nil || snapshotOf(v, report) != pair.snapshot {
		return comparisonFiles{}, "", staleComparison
	}
	digest, err := s.db.ReviewDigest(id)
	if err != nil || digest != pair.digest {
		return comparisonFiles{}, "", staleComparison
	}
	files, err := s.openComparison(ctx, pair.snapshot)
	if err != nil {
		return comparisonFiles{}, "", staleComparison
	}
	if files.pins != pair.pins || ctx.Err() != nil {
		files.close()
		return comparisonFiles{}, "", staleComparison
	}
	return files, blocked, nil
}

func (s *Server) resolveComparison(ctx context.Context, id int64, handle string, consume bool) (*comparison, comparisonFiles, error) {
	user := actor(ctx)
	pair := s.comparisons.lookup(user, id, handle, false)
	if pair == nil {
		return nil, comparisonFiles{}, staleComparison
	}
	files, _, err := s.currentComparison(ctx, pair)
	if err != nil {
		// Seeking frequently cancels the preceding browser request.
		if ctx.Err() == nil {
			s.comparisons.lookup(user, id, handle, true)
		}
		return nil, comparisonFiles{}, err
	}
	if s.comparisons.lookup(user, id, handle, consume) != pair {
		files.close()
		return nil, comparisonFiles{}, staleComparison
	}
	return pair, files, nil
}

func (s *Server) checkComparison(ctx context.Context, id int64, handle string, consume bool) (string, string, error) {
	pair, files, err := s.resolveComparison(ctx, id, handle, consume)
	if err != nil {
		return "", "", err
	}
	files.close()
	return pair.snapshot.report, pair.digest, nil
}

func (s *Server) comparisonFrames(r *http.Request) (any, error) {
	id, err := resourceID(r)
	if err != nil {
		return nil, err
	}
	_, limit, offset, err := params(r)
	if err != nil {
		return nil, err
	}
	if query := r.URL.Query(); query.Has("offset") {
		offset, err = strconv.Atoi(query.Get("offset"))
		if err != nil || offset < 0 || query.Has("page") {
			return nil, store.ErrInvalid
		}
	}
	handle := r.PathValue("handle")
	_, digest, err := s.checkComparison(r.Context(), id, handle, false)
	if err != nil {
		return nil, err
	}
	page, err := s.db.ReviewFrames(id, digest, offset, limit)
	if err != nil {
		s.comparisons.lookup(actor(r.Context()), id, handle, true)
		return nil, staleComparison
	}
	return page, nil
}
