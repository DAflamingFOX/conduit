package server

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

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
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { jsonResponse(w, 200, map[string]string{"status": "ok"}) })
	mux.HandleFunc("GET /api/events", s.stream)
	mux.HandleFunc("GET /api/state", s.admin(func(_ *http.Request) (any, error) {
		state, err := s.db.State()
		state.Settings.ReplacementEnabled = s.cfg.EnableReplacement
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
	mux.HandleFunc("GET /api/history", s.admin(func(r *http.Request) (any, error) {
		q, limit, offset, err := params(r)
		if err != nil {
			return nil, err
		}
		return s.db.History(q, limit, offset)
	}))
	mux.HandleFunc("POST /api/libraries", s.admin(func(r *http.Request) (any, error) {
		var v struct{ Name, Path string }
		if err := decode(r, &v); err != nil {
			return nil, err
		}
		return s.addLibrary(v.Name, v.Path)
	}))
	mux.HandleFunc("POST /api/libraries/{id}/scan", s.action(s.startScan))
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
	mux.HandleFunc("POST /api/artifacts/{id}/replace", s.admin(func(r *http.Request) (any, error) {
		id, err := resourceID(r)
		if err != nil {
			return nil, err
		}
		return nil, s.replace(r.Context(), id)
	}))
	mux.HandleFunc("POST "+protocol.WorkerAPI+"{action}", s.workerAPI)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) { problem(w, store.ErrNotFound) })
	if s.cfg.Web != nil {
		mux.Handle("/", http.FileServerFS(s.cfg.Web))
	}
	guard := http.NewCrossOriginProtection()
	guard.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		jsonResponse(w, 403, map[string]string{"error": "Cross-origin write denied"})
	}))
	return guard.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		mux.ServeHTTP(w, r)
	}))
}

func (s *Server) workerAPI(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.cfg.WorkerToken)) != 1 {
		w.Header().Set("WWW-Authenticate", "Bearer")
		jsonResponse(w, 401, map[string]string{"error": "Worker authentication required"})
		return
	}
	action := r.PathValue("action")
	var err error
	var result any
	notify := true
	switch action {
	case "register":
		var registration protocol.Registration
		if err = decode(r, &registration); err == nil {
			result, err = s.db.Register(registration)
		}
	case "claim":
		var session protocol.Session
		var lease *protocol.Lease
		if err = decode(r, &session); err == nil {
			lease, err = s.db.Claim(session)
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
		switch action {
		case "heartbeat":
			err = s.db.Heartbeat(report)
			notify = report.Token != ""
		case "fail":
			if len(report.Error) > 16384 {
				report.Error = report.Error[:16384]
			}
			err = s.db.Finish(report, nil)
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
