package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"conduit/internal/engine"
	"conduit/internal/protocol"
	"conduit/internal/store"
)

func jsonResponse(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if status != http.StatusNoContent {
		json.NewEncoder(w).Encode(body)
	}
}

func problem(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	message := err.Error()
	switch {
	case errors.Is(err, store.ErrInvalid):
		status = http.StatusBadRequest
	case errors.Is(err, store.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, store.ErrConflict), errors.Is(err, store.ErrLease):
		status = http.StatusConflict
	case errors.Is(err, store.ErrSession), errors.Is(err, errDisabled):
		status = http.StatusForbidden
	case errors.Is(err, errRejected):
		status = http.StatusUnprocessableEntity
	default:
		slog.Error("request failed", "error", err)
		message = "Operation failed; see the server log"
	}
	jsonResponse(w, status, map[string]string{"error": message})
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%w: %v", store.ErrInvalid, err)
	}
	if dec.Decode(new(any)) != io.EOF {
		return fmt.Errorf("%w: expected one JSON object", store.ErrInvalid)
	}
	return nil
}

func params(r *http.Request) (q string, limit, offset int, err error) {
	values := r.URL.Query()
	limit = 50
	page := 1
	if v := values.Get("limit"); v != "" {
		limit, _ = strconv.Atoi(v)
	}
	if v := values.Get("page"); v != "" {
		page, _ = strconv.Atoi(v)
	}
	if page < 1 || page > 1_000_000_000 || limit < 1 || limit > 200 {
		return "", 0, 0, store.ErrInvalid
	}
	return values.Get("q"), limit, (page - 1) * limit, nil
}

type endpoint func(*http.Request) (any, error)

func (s *Server) admin(fn endpoint) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := fn(r)
		if err != nil {
			problem(w, err)
			return
		}
		if v == nil {
			v = struct{}{}
		}
		if r.Method != http.MethodGet {
			s.events.send()
		}
		jsonResponse(w, http.StatusOK, v)
	}
}

func (s *Server) action(fn func(id int64) error) http.HandlerFunc {
	return s.admin(func(r *http.Request) (any, error) {
		id, err := resourceID(r)
		if err != nil {
			return nil, err
		}
		return nil, fn(id)
	})
}

func resourceID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, store.ErrInvalid
	}
	return id, nil
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	s.analysisRoutes(mux)
	s.safetyRoutes(mux)
	mux.HandleFunc("GET /api/jobs/{id}/report", s.admin(s.jobReport))
	mux.HandleFunc("GET /api/workers/usage", s.admin(func(*http.Request) (any, error) {
		return s.usage.snapshot(time.Now()), nil
	}))
	mux.HandleFunc("POST /api/workers/{id}/credential", s.admin(s.credential))
	mux.HandleFunc("GET /api/events", s.stream)
	mux.HandleFunc("GET /api/state", s.admin(func(_ *http.Request) (any, error) {
		state, err := s.db.State()
		state.Settings.ReplacementEnabled = s.cfg.EnableReplacement && s.cfg.MediaCheckPath != ""
		return state, err
	}))
	mux.HandleFunc("GET /api/files", s.admin(func(r *http.Request) (any, error) {
		q, limit, offset, err := params(r)
		if err != nil {
			return nil, err
		}
		var id int64
		if raw := r.URL.Query().Get("libraryId"); raw != "" {
			id, err = strconv.ParseInt(raw, 10, 64)
			if err != nil || id < 0 {
				return nil, store.ErrInvalid
			}
		}
		return s.db.Files(id, q, limit, offset)
	}))
	mux.HandleFunc("GET /api/replacements", s.admin(func(r *http.Request) (any, error) {
		q, limit, offset, err := params(r)
		if err != nil {
			return nil, err
		}
		p, err := s.db.Replacements(q, limit, offset)
		if err == nil && len(p.Items) > 0 {
			ready := s.changeReady("install", 0)
			budget, budgetErr := s.db.InstallBudget(s.mediaHealth.Snapshot())
			if budgetErr != nil {
				slog.Error("install budget unavailable", "error", budgetErr)
			}
			for i := range p.Items {
				item := &p.Items[i]
				if item.Blocked != "" {
					continue
				}
				if ready != nil {
					item.Blocked = ready.Error()
					continue
				}
				item.Blocked = installBlocker(budget, budgetErr, item.BeforeBytes, item.AfterBytes)
			}
		}
		return p, err
	}))
	mux.HandleFunc("GET /api/history", s.admin(func(r *http.Request) (any, error) {
		q, limit, offset, err := params(r)
		if err != nil {
			return nil, err
		}
		filter, err := changeFilter(r)
		if err != nil {
			return nil, err
		}
		return s.db.FilteredHistory(q, limit, offset, filter)
	}))
	mux.HandleFunc("POST /api/libraries", s.admin(func(r *http.Request) (any, error) {
		var v struct {
			Name, Path string
			Extensions []string
		}
		if err := decode(r, &v); err != nil {
			return nil, err
		}
		return s.addLibrary(v.Name, v.Path, v.Extensions)
	}))
	mux.HandleFunc("PUT /api/libraries/{id}", s.admin(func(r *http.Request) (any, error) {
		id, err := resourceID(r)
		if err != nil {
			return nil, err
		}
		var v struct{ Extensions []string }
		if err := decode(r, &v); err != nil {
			return nil, err
		}
		return s.db.SetLibraryExtensions(id, v.Extensions)
	}))
	mux.HandleFunc("POST /api/libraries/{id}/scan", s.admin(func(r *http.Request) (any, error) {
		id, err := resourceID(r)
		if err != nil {
			return nil, err
		}
		var v struct{ ConfirmEmpty bool }
		if err := decode(r, &v); err != nil {
			return nil, err
		}
		return nil, s.startScan(id, v.ConfirmEmpty)
	}))
	mux.HandleFunc("DELETE /api/libraries/{id}", s.action(s.db.ArchiveLibrary))
	mux.HandleFunc("POST /api/workflows", s.admin(func(r *http.Request) (any, error) {
		var v engine.Workflow
		if err := decode(r, &v); err != nil {
			return nil, err
		}
		return s.db.SaveWorkflow(v)
	}))
	mux.HandleFunc("DELETE /api/workflows/{id}", s.action(s.db.ArchiveWorkflow))
	mux.HandleFunc("POST /api/jobs", s.admin(func(r *http.Request) (any, error) {
		var v struct{ FileID, WorkflowID int64 }
		if err := decode(r, &v); err != nil {
			return nil, err
		}
		id, err := s.db.Enqueue(v.FileID, v.WorkflowID)
		return map[string]int64{"id": id}, err
	}))
	mux.HandleFunc("POST /api/jobs/{id}/cancel", s.action(s.db.Cancel))
	mux.HandleFunc("POST /api/jobs/{id}/retry", s.action(s.db.Retry))
	mux.HandleFunc("POST /api/jobs/{id}/move", s.admin(func(r *http.Request) (any, error) {
		id, err := resourceID(r)
		if err != nil {
			return nil, err
		}
		var v struct{ Direction string }
		if err := decode(r, &v); err != nil {
			return nil, err
		}
		return nil, s.db.Move(id, v.Direction)
	}))
	mux.HandleFunc("POST /api/workers/{id}/pause", s.admin(func(r *http.Request) (any, error) {
		var v struct{ Paused *bool }
		if err := decode(r, &v); err != nil {
			return nil, err
		}
		if v.Paused == nil {
			return nil, store.ErrInvalid
		}
		return nil, s.db.Pause(r.PathValue("id"), *v.Paused)
	}))
	mux.HandleFunc("PUT /api/settings", s.admin(func(r *http.Request) (any, error) {
		var v struct{ ScanInterval, MaxAttempts int }
		if err := decode(r, &v); err != nil {
			return nil, err
		}
		return nil, s.db.SetSettings(store.Settings{ScanInterval: v.ScanInterval, MaxAttempts: v.MaxAttempts})
	}))
	s.comparisonRoutes(mux)
	s.changeRoutes(mux)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) { problem(w, store.ErrNotFound) })
	if s.cfg.Web != nil {
		mux.Handle("/", http.FileServerFS(s.cfg.Web))
	}
	return s.surface(mux)
}

func (s *Server) workerAPI(w http.ResponseWriter, r *http.Request, action string) {
	var err error
	var result any
	notify := true
	switch action {
	case "register":
		var registration protocol.Registration
		if err = decode(r, &registration); err == nil {
			gen, ok := s.authenticateWorker(w, r, registration.ID)
			if !ok {
				return
			}
			result, err = s.db.Register(registration, gen)
		}
	case "claim":
		var request protocol.ClaimRequest
		var lease *protocol.Lease
		if err = decode(r, &request); err == nil {
			gen, ok := s.authenticateWorker(w, r, request.WorkerID)
			if !ok {
				return
			}
			request.Generation = gen
			lease, err = s.db.Claim(request.Session, s.admission(request))
		}
		if lease == nil {
			notify = false
		} else {
			result = lease
		}
	case "heartbeat", "fail", "complete":
		var report protocol.Report
		if err = decode(r, &report); err != nil {
			break
		}
		gen, ok := s.authenticateWorker(w, r, report.WorkerID)
		if !ok {
			return
		}
		report.Generation = gen
		if protocol.ValidateReport(report) != nil ||
			(action == "heartbeat" && (report.Telemetry != nil || report.PeakMemoryBytes != nil || report.FailureKind != "")) ||
			(action == "complete" && report.FailureKind != "") ||
			(action != "heartbeat" && report.Usage != nil) {
			err = store.ErrInvalid
			break
		}
		switch action {
		case "heartbeat":
			err = s.db.Heartbeat(report)
			if err == nil && report.Usage != nil {
				s.usage.record(report.WorkerID, *report.Usage, time.Now())
			}
			notify = report.Token != ""
		case "fail":
			if strings.Contains(report.Error, "/") || (report.Token != "" && strings.Contains(report.Error, report.Token)) {
				report.Error = "Worker processing failed"
			}
			err = s.db.Finish(report, nil, store.FinishEvidence{FailureKind: report.FailureKind})
		case "complete":
			err = s.complete(r.Context(), report)
		}
	default:
		err = store.ErrNotFound
	}
	if notify && (err == nil || errors.Is(err, errRejected)) {
		s.events.send()
	}
	if err != nil {
		problem(w, err)
		return
	}
	if result == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	jsonResponse(w, http.StatusOK, result)
}
