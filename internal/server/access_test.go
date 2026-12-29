package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"conduit/internal/protocol"
)

func TestProxyAuthentication(t *testing.T) {
	s := newSite(t, false)
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/healthz", 200}, {"HEAD", "/healthz", 401}, {"GET", "/", 401}, {"GET", "/api/state", 401}, {"GET", "/api/events", 401}, {"GET", "/assets/private.js", 401}, {"POST", "/api/changes", 401}, {"POST", "/api/worker/unknown", 401}, {"GET", "/api/worker/register", 401}, {"POST", "/api/workflows", 401},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		w := httptest.NewRecorder()
		s.app.ServeHTTP(w, req)
		if w.Code != tc.status || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Errorf("%s %s: %d %v", tc.method, tc.path, w.Code, w.Header())
		}
	}
	for _, tc := range []struct {
		header, value string
		add           bool
		status        int
	}{{"X-Conduit-Proxy-Token", "bad", false, 401}, {"X-Conduit-Proxy-Token", strings.Repeat("a", 64), true, 401}, {"X-Conduit-User", "Operator", false, 403}, {"X-Conduit-User", "operator", true, 403}, {"X-Conduit-User", "", false, 403}} {
		req := httptest.NewRequest("GET", "/api/state", nil)
		proxyHeaders(req)
		if tc.add {
			req.Header.Add(tc.header, tc.value)
		} else {
			req.Header.Set(tc.header, tc.value)
		}
		w := httptest.NewRecorder()
		s.app.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Errorf("%s: %d", tc.header, w.Code)
		}
	}
}

func TestProxyConfigRequired(t *testing.T) {
	cfg := Config{WorkerToken: "fixture"}
	if _, err := readAdmin(cfg); err == nil {
		t.Fatal("missing proxy accepted")
	}
	proxyFixture(t, &cfg)
	for _, bad := range []string{"*", "operator,", "operator,operator", "system:purge"} {
		cfg.AdminUsers = bad
		if _, err := readAdmin(cfg); err == nil {
			t.Fatalf("invalid actor %q", bad)
		}
	}
	cfg.AdminUsers = "operator"
	checked(t, os.Chmod(cfg.AdminProxyTokenFile, 0644))
	if _, err := readAdmin(cfg); err == nil {
		t.Fatal("public secret accepted")
	}
	checked(t, os.Chmod(cfg.AdminProxyTokenFile, 0600))
	checked(t, os.WriteFile(cfg.AdminProxyTokenFile, []byte(strings.Repeat("g", 64)), 0600))
	if _, err := readAdmin(cfg); err == nil {
		t.Fatal("invalid hex accepted")
	}
}

func TestWorkerCredentialRotation(t *testing.T) {
	s := newSite(t, false)
	register := func(id, key string, status int) protocol.Session {
		raw, err := json.Marshal(protocol.Registration{ID: id, Name: id, Capabilities: []string{protocol.SafetyCapability}})
		checked(t, err)
		req := httptest.NewRequest(http.MethodPost, protocol.WorkerAPI+"register", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		s.app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("registration status %d want %d", w.Code, status)
		}
		var session protocol.Session
		if status == 200 {
			checked(t, json.Unmarshal(w.Body.Bytes(), &session))
		}
		return session
	}
	register("other", s.cfg.WorkerToken, 401)
	var result struct{ Token string }
	issue := func(action string) string {
		result.Token = ""
		s.request("POST", "/api/workers/other/credential", map[string]string{"action": action}, &result, 200)
		return result.Token
	}
	first := issue("issue")
	register("other", first, 200)
	register("worker-1", first, 401)
	second := issue("rotate")
	register("other", first, 401)
	register("other", second, 200)
	raw := s.request("GET", "/api/state", nil, nil, 200)
	if len(first) != 64 || len(second) != 64 || bytes.Contains(raw, []byte(first)) || bytes.Contains(raw, []byte(second)) {
		t.Fatal("credential not isolated")
	}
	issue("revoke")
	register("other", second, 401)
}
