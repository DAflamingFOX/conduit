package server

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"conduit/internal/protocol"
	"conduit/internal/store"
	"golang.org/x/sys/unix"
)

type adminAccess struct {
	secret []byte
	users  map[string]bool
}

func readAdmin(cfg Config) (adminAccess, error) {
	var a adminAccess
	if cfg.AdminProxyTokenFile == "" || cfg.AdminUsers == "" {
		return a, errors.New("ADMIN_PROXY_TOKEN_FILE and ADMIN_USERS required")
	}
	f, err := os.OpenFile(cfg.AdminProxyTokenFile, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return a, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return a, err
	}
	if !singleRegular(info) || info.Mode().Perm() != 0600 {
		return a, errors.New("proxy credential must be a private 0600 regular file")
	}
	if cfg.TokenFile != "" {
		worker, err := os.Stat(cfg.TokenFile)
		if err != nil {
			return a, err
		}
		if os.SameFile(worker, info) || filepath.Dir(cfg.TokenFile) == filepath.Dir(cfg.AdminProxyTokenFile) {
			return a, errors.New("proxy credential must be separate from worker authentication")
		}
	}
	raw, err := io.ReadAll(io.LimitReader(f, 66))
	if err != nil {
		return a, err
	}
	secret := strings.TrimSuffix(string(raw), "\n")
	if _, err := hex.DecodeString(secret); err != nil || len(secret) != 64 || secret == cfg.WorkerToken {
		return a, errors.New("proxy token must be a distinct 32-byte hex credential")
	}
	a.secret = []byte(secret)
	a.users = map[string]bool{}
	for name := range strings.SplitSeq(cfg.AdminUsers, ",") {
		name = strings.TrimSpace(name)
		if name == "" || name == "system:purge" || len(name) > 128 || strings.ContainsAny(name, "*\r\n\x00") || a.users[name] {
			return a, errors.New("invalid ADMIN_USERS allowlist")
		}
		a.users[name] = true
	}
	return a, nil
}

type outcome struct {
	http.ResponseWriter
	status int
}

func (w *outcome) WriteHeader(status int) { w.status = status; w.ResponseWriter.WriteHeader(status) }

func (s *Server) adminHandler(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokens := r.Header.Values("X-Conduit-Proxy-Token")
		if len(tokens) != 1 || subtle.ConstantTimeCompare([]byte(tokens[0]), s.access.secret) != 1 {
			jsonResponse(w, 401, map[string]string{"error": "Authenticating proxy required"})
			return
		}
		users := r.Header.Values("X-Conduit-User")
		if len(users) != 1 || !s.access.users[users[0]] {
			jsonResponse(w, 403, map[string]string{"error": "Administrator access required"})
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), actorKey{}, users[0]))
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			mux.ServeHTTP(w, r)
			return
		}
		capture := &outcome{w, 200}
		mux.ServeHTTP(capture, r)
		var ids []string
		for _, key := range []string{"id", "fileId"} {
			if v := r.PathValue(key); v != "" && len(v) <= 80 && !strings.ContainsAny(v, "\n\r/") {
				ids = append(ids, v)
			}
		}
		if err := s.db.Audit(users[0], r.Method, r.Pattern, strings.Join(ids, ","), capture.status); err != nil {
			slog.Error("audit mutation", "error", err)
		}
	})
}

func (s *Server) surface(admin *http.ServeMux) http.Handler {
	protected := s.adminHandler(admin)
	public := http.NewServeMux()
	public.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.EscapedPath() != "/healthz" {
			protected.ServeHTTP(w, r)
			return
		}
		jsonResponse(w, 200, map[string]string{"status": "ok"})
	})
	for _, action := range []string{"register", "claim", "heartbeat", "complete", "fail"} {
		path := protocol.WorkerAPI + action
		public.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.EscapedPath() != path {
				protected.ServeHTTP(w, r)
				return
			}
			s.workerAPI(w, r, action)
		})
	}
	public.Handle("/", protected)
	guard := http.NewCrossOriginProtection()
	guard.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		jsonResponse(w, 403, map[string]string{"error": "Cross-origin write denied"})
	}))
	safe := guard.Handler(public)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		safe.ServeHTTP(w, r)
	})
}

func (s *Server) credential(r *http.Request) (any, error) {
	var v struct{ Action string }
	if err := decode(r, &v); err != nil {
		return nil, err
	}
	if actor(r.Context()) == "" {
		return nil, errDisabled
	}
	key, err := s.db.Credential(r.PathValue("id"), v.Action)
	return map[string]string{"token": key}, err
}

func (s *Server) authenticateWorker(w http.ResponseWriter, r *http.Request, id string) (int64, bool) {
	headers := r.Header.Values("Authorization")
	if len(headers) == 1 {
		if key, ok := strings.CutPrefix(headers[0], "Bearer "); ok && key != "" {
			gen, err := s.db.AuthenticateWorker(id, key)
			if err == nil {
				return gen, true
			}
			if !errors.Is(err, store.ErrSession) && !errors.Is(err, store.ErrNotFound) {
				problem(w, err)
				return 0, false
			}
		}
	}
	w.Header().Set("WWW-Authenticate", "Bearer")
	jsonResponse(w, 401, map[string]string{"error": "Worker authentication required"})
	return 0, false
}
