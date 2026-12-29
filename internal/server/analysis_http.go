package server

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"conduit/internal/store"
)

func (s *Server) analysisRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/analyses", s.admin(func(r *http.Request) (any, error) {
		var v struct {
			LibraryID, WorkflowID int64
			Version               int
		}
		if err := decode(r, &v); err != nil {
			return nil, err
		}
		return s.startAnalysis(v.LibraryID, v.WorkflowID, v.Version)
	}))
	mux.HandleFunc("GET /api/analyses", s.admin(func(r *http.Request) (any, error) {
		_, limit, offset, err := params(r)
		if err != nil {
			return nil, err
		}
		return s.db.Analyses(limit, offset)
	}))
	route := func(pattern string, fn func(*http.Request, int64) (any, error)) {
		mux.HandleFunc(pattern, s.admin(func(r *http.Request) (any, error) {
			id, err := resourceID(r)
			if err != nil {
				return nil, err
			}
			return fn(r, id)
		}))
	}
	route("GET /api/analyses/{id}", func(_ *http.Request, id int64) (any, error) { return s.db.Analysis(id) })
	route("POST /api/analyses/{id}/cancel", func(r *http.Request, id int64) (any, error) {
		if err := decode(r, &struct{}{}); err != nil {
			return nil, err
		}
		if err := s.db.FinishAnalysis(id, "cancelled", ""); err != nil {
			return nil, err
		}
		if cancel, ok := s.analysisCancels.Load(id); ok {
			cancel.(context.CancelFunc)()
		}
		return nil, nil
	})
	route("GET /api/analyses/{id}/items", func(r *http.Request, id int64) (any, error) {
		q, limit, offset, err := params(r)
		if err != nil {
			return nil, err
		}
		values := r.URL.Query()
		return s.db.AnalysisItems(id, values.Get("category"), values.Get("flag"), q, limit, offset)
	})
	for _, method := range []string{"GET", "PUT"} {
		route(method+" /api/analyses/{id}/items/{fileId}", s.analysisItem)
	}
	route("POST /api/analyses/{id}/queue", s.queueAnalysis)
}

func (s *Server) analysisItem(r *http.Request, id int64) (any, error) {
	fileID, err := strconv.ParseInt(r.PathValue("fileId"), 10, 64)
	if err != nil || fileID <= 0 {
		return nil, store.ErrInvalid
	}
	before, err := s.db.AnalysisItem(id, fileID)
	if err != nil || r.Method == "GET" {
		return before, err
	}
	var v struct {
		Excluded, Reviewed *bool
		KeepIndices        []int
		NativeLanguages    string
	}
	if err := decode(r, &v); err != nil {
		return nil, err
	}
	if v.Excluded == nil || v.Reviewed == nil {
		return nil, store.ErrInvalid
	}
	slices.Sort(v.KeepIndices)
	v.KeepIndices = slices.Compact(v.KeepIndices)
	next := before
	if !slices.Equal(v.KeepIndices, before.Overrides.KeepIndices) || v.NativeLanguages != before.Overrides.NativeLanguages {
		if !before.Details.Correctable {
			return nil, store.ErrInvalid
		}
		f, err := s.db.AnalysisFile(id, fileID)
		if err != nil {
			return nil, err
		}
		w, err := s.db.AnalysisWorkflow(id)
		if err != nil {
			return nil, err
		}
		workers, err := s.db.Workers()
		if err != nil {
			return nil, err
		}
		next, err = s.projectFile(r.Context(), w, f, workers, store.AnalysisOverrides{KeepIndices: v.KeepIndices, NativeLanguages: strings.TrimSpace(v.NativeLanguages)})
		if err != nil {
			return nil, err
		}
		next.AnalysisID = id
		next.Reviewed = false
	} else {
		next.Reviewed = *v.Reviewed
	}
	next.Excluded = *v.Excluded
	if err := s.db.EditAnalysis(before, next); err != nil {
		return nil, err
	}
	return s.db.AnalysisItem(id, fileID)
}

func (s *Server) queueAnalysis(r *http.Request, id int64) (any, error) {
	var v struct{ FileIDs []int64 }
	if err := decode(r, &v); err != nil {
		return nil, err
	}
	if len(v.FileIDs) < 1 || len(v.FileIDs) > 100 {
		return nil, store.ErrInvalid
	}
	seen := map[int64]bool{}
	for _, file := range v.FileIDs {
		if file <= 0 || seen[file] {
			return nil, store.ErrInvalid
		}
		seen[file] = true
	}
	w, err := s.db.AnalysisWorkflow(id)
	if err != nil {
		return nil, err
	}
	items := make([]store.AnalysisItem, 0, len(v.FileIDs))
	var stale []int64
	for _, file := range v.FileIDs {
		before, err := s.db.AnalysisItem(id, file)
		if err != nil {
			return nil, err
		}
		f, err := s.db.AnalysisFile(id, file)
		if err != nil {
			return nil, err
		}
		current, err := s.projectFile(r.Context(), w, f, nil, before.Overrides)
		if err != nil || current.Category != before.Category || !bytes.Equal(current.Details.Operations, before.Details.Operations) {
			stale = append(stale, file)
			continue
		}
		before.Metadata = current.Metadata
		items = append(items, before)
	}
	if len(stale) > 0 {
		return nil, fmt.Errorf("%w: stale rows %v", store.ErrConflict, stale)
	}
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	jobs, err := s.db.QueueAnalysis(id, items)
	return map[string][]int64{"jobIds": jobs}, err
}
