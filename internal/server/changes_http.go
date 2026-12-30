package server

import (
	"net/http"
	"slices"
	"strconv"

	"conduit/internal/store"
)

func changeFilter(r *http.Request) (store.ChangeFilter, error) {
	query := r.URL.Query()
	var f store.ChangeFilter
	f.State = query.Get("state")
	for _, status := range query["status"] {
		switch status {
		case "succeeded", "failed", "cancelled":
			if !slices.Contains(f.Statuses, status) {
				f.Statuses = append(f.Statuses, status)
			}
		default:
			return f, store.ErrInvalid
		}
	}
	var version int64
	for name, dest := range map[string]*int64{"workflowId": &f.WorkflowID, "version": &version, "analysisId": &f.AnalysisID} {
		if raw := query.Get(name); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n < 0 {
				return f, store.ErrInvalid
			}
			*dest = n
		}
	}
	f.Version = int(version)
	return f, nil
}
func (s *Server) changeRoutes(mux *http.ServeMux) {
	register := func(pattern string, fn endpoint) {
		mux.HandleFunc(pattern, s.admin(func(r *http.Request) (any, error) {
			if actor(r.Context()) == "" {
				return nil, errDisabled
			}
			return fn(r)
		}))
	}
	register("POST /api/replacements/{id}/preview", func(r *http.Request) (any, error) {
		id, err := resourceID(r)
		if err != nil {
			return nil, err
		}
		var v struct {
			Handle   string
			Attested bool
		}
		if err := decode(r, &v); err != nil {
			return nil, err
		}
		if !v.Attested || v.Handle == "" {
			return nil, store.ErrInvalid
		}
		return s.previewInstall(r.Context(), id, v.Handle)
	})
	register("POST /api/changes/preview", func(r *http.Request) (any, error) {
		var v struct {
			Action      string
			ArtifactIDs []int64
		}
		if err := decode(r, &v); err != nil {
			return nil, err
		}
		return s.previewChanges(r.Context(), actor(r.Context()), v.Action, v.ArtifactIDs)
	})
	register("POST /api/changes", func(r *http.Request) (any, error) {
		var v struct {
			ReviewID                string
			AcknowledgedArtifactIDs []int64
		}
		if err := decode(r, &v); err != nil {
			return nil, err
		}
		if v.ReviewID == "" || v.AcknowledgedArtifactIDs == nil {
			return nil, store.ErrInvalid
		}
		batch, err := s.confirmChanges(r.Context(), actor(r.Context()), v.ReviewID, v.AcknowledgedArtifactIDs)
		if err != nil {
			return nil, err
		}
		s.wg.Go(func() { s.runBatch(batch, false) })
		return map[string]int64{"id": batch.ID}, nil
	})
	register("GET /api/changes", func(r *http.Request) (any, error) {
		_, limit, offset, err := params(r)
		if err != nil {
			return nil, err
		}
		filter, err := changeFilter(r)
		if err != nil {
			return nil, err
		}
		return s.db.Changes(filter, limit, offset)
	})
	register("GET /api/changes/purge-preview", func(r *http.Request) (any, error) {
		days, err := strconv.Atoi(r.URL.Query().Get("backupDays"))
		if err != nil || days < 1 || days > 3650 {
			return nil, store.ErrInvalid
		}
		count, cutoff, err := s.db.PurgePreview(days)
		return map[string]any{"count": count, "cutoff": cutoff}, err
	})
	register("GET /api/changes/{id}", func(r *http.Request) (any, error) {
		id, err := resourceID(r)
		if err != nil {
			return nil, err
		}
		return s.db.Batch(id)
	})
	register("POST /api/changes/{id}/recheck", func(r *http.Request) (any, error) {
		id, err := resourceID(r)
		if err != nil {
			return nil, err
		}
		if err := decode(r, &struct{}{}); err != nil {
			return nil, err
		}
		return nil, s.reconcileChanges(id)
	})
}
