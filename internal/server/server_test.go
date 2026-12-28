package server

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"conduit/internal/engine"
	"conduit/internal/protocol"
	"conduit/internal/store"
	"conduit/internal/worker"
)

type site struct {
	*testing.T
	app   *Server
	url   string
	cfg   Config
	cache string
}

func checked(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newSite(t *testing.T, replace bool) *site {
	t.Helper()
	cfg := Config{MediaDir: t.TempDir(), StagingDir: t.TempDir(), ConfigDir: t.TempDir(), WorkerToken: "integration-secret", EnableReplacement: replace}
	app, err := New(t.Context(), cfg)
	checked(t, err)
	srv := httptest.NewServer(app)
	t.Cleanup(func() { srv.Close(); checked(t, app.Close()) })
	return &site{T: t, app: app, url: srv.URL, cfg: cfg, cache: t.TempDir()}
}

func (s *site) request(method, path string, body, response any, status int) []byte {
	s.Helper()
	raw, err := json.Marshal(body)
	checked(s.T, err)
	r, err := http.NewRequestWithContext(s.Context(), method, s.url+path, bytes.NewReader(raw))
	checked(s.T, err)
	r.Header.Set("Content-Type", "application/json")
	if strings.HasPrefix(path, protocol.WorkerAPI) && status != 401 {
		r.Header.Set("Authorization", "Bearer "+s.cfg.WorkerToken)
	}
	res, err := http.DefaultClient.Do(r)
	checked(s.T, err)
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	checked(s.T, err)
	if res.StatusCode != status {
		s.Fatalf("%s %s: status %d, want %d: %s", method, path, res.StatusCode, status, data)
	}
	if response != nil {
		checked(s.T, json.Unmarshal(data, response))
	}
	return data
}

func (s *site) state() store.State {
	s.Helper()
	var v store.State
	s.request("GET", "/api/state", nil, &v, 200)
	return v
}

func (s *site) waitState(ready func(store.State) bool) store.State {
	s.Helper()
	ctx, cancel := context.WithTimeout(s.Context(), 12*time.Second)
	defer cancel()
	for {
		v := s.state()
		if ready(v) {
			return v
		}
		select {
		case <-ctx.Done():
			s.Fatalf("state did not converge: %+v", v)
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func (s *site) scan() store.State {
	s.Helper()
	s.request("POST", "/api/libraries/1/scan", struct{}{}, nil, 200)
	return s.waitState(func(v store.State) bool { return !v.Libraries[0].Scanning })
}

func (s *site) library(w engine.Workflow) store.File {
	s.Helper()
	s.request("POST", "/api/libraries", map[string]string{"name": "Input", "path": "."}, nil, 200)
	s.request("POST", "/api/workflows", w, nil, 200)
	v := s.scan()
	if v.Stats.Files != 1 || v.Libraries[0].Error != "" {
		s.Fatalf("scan: %+v", v)
	}
	var files store.Page[store.File]
	s.request("GET", "/api/files?libraryId=1&q=input&limit=1", nil, &files, 200)
	if len(files.Items) != 1 {
		s.Fatalf("file search failed: %+v", files)
	}
	return files.Items[0]
}

func (s *site) startWorker() {
	s.Helper()
	ctx, stop := context.WithCancel(s.Context())
	done := make(chan error, 1)
	go func() {
		done <- worker.Run(ctx, worker.Config{ServerURL: s.url, ID: "worker-1", Token: s.cfg.WorkerToken, MediaDir: s.cfg.MediaDir, CacheDir: s.cache, StagingDir: s.cfg.StagingDir})
	}()
	s.Cleanup(func() { stop(); checked(s.T, <-done) })
}

func TestScanAndDistributedWorkflow(t *testing.T) {
	s := newSite(t, false)
	s.request("POST", "/api/worker/register", struct{}{}, nil, 401)
	s.request("POST", "/api/artifacts/1/replace", struct{}{}, nil, 403)
	checked(t, os.WriteFile(filepath.Join(s.cfg.MediaDir, "input.txt"), []byte("local data"), 0644))
	checked(t, os.Symlink(s.cfg.ConfigDir, filepath.Join(s.cfg.MediaDir, "external")))
	for _, bad := range []string{"/etc", "../", "external"} {
		s.request("POST", "/api/libraries", map[string]string{"name": "outside", "path": bad}, nil, 400)
	}
	w := engine.Workflow{Name: "Archive", Automatic: true, Rules: []engine.Condition{{Field: "file.ext", Op: "eq", Value: ".txt"}}, Steps: []engine.Step{
		{ID: "scratch", Input: "source", Processor: "file.copy"},
		{ID: "mirror", Input: "scratch", Processor: "file.copy", Publish: true},
		{ID: "packed", Input: "source", Processor: "file.gzip", Publish: true},
	}}
	f := s.library(w)
	if f.Metadata["file.size"] != "10" || f.Metadata["file.ext"] != ".txt" {
		t.Fatal(f)
	}
	s.startWorker()
	state := s.waitState(func(v store.State) bool { return len(v.Recent) > 0 })
	j := state.Recent[0]
	if state.Stats.Online != 1 || j.Status != "succeeded" || len(j.Artifacts) != 2 || j.WorkerID != "worker-1" {
		t.Fatalf("processing failed: %+v", state)
	}
	for _, a := range j.Artifacts {
		file, err := os.Open(filepath.Join(s.cfg.StagingDir, a.Path))
		checked(t, err)
		defer file.Close()
		var reader io.Reader = file
		if a.Step == "packed" {
			gz, err := gzip.NewReader(file)
			checked(t, err)
			defer gz.Close()
			reader = gz
		} else if a.Step != "mirror" {
			t.Fatalf("unexpected intermediate %s", a.Step)
		}
		b, err := io.ReadAll(reader)
		checked(t, err)
		if string(b) != "local data" {
			t.Fatalf("incorrect output: %q", b)
		}
	}
	if v := s.scan(); len(v.Jobs) != 0 || v.Stats.Succeeded != 1 {
		t.Fatalf("automatic repeat: %+v", v)
	}
	for _, dir := range []string{s.cache, filepath.Join(s.cfg.StagingDir, "incoming")} {
		items, err := os.ReadDir(dir)
		checked(t, err)
		if len(items) > 0 {
			t.Fatalf("temporary files remain: %v", items)
		}
	}
	var history store.Page[store.Job]
	s.request("GET", "/api/history?q=input", nil, &history, 200)
	if history.Total != 1 || history.Items[0].Attempts[0].Status != "succeeded" {
		t.Fatal(history)
	}
}

func TestLeaseFencingAndUntrustedResults(t *testing.T) {
	s := newSite(t, false)
	original := filepath.Join(s.cfg.MediaDir, "input.dat")
	checked(t, os.WriteFile(original, []byte("original"), 0644))
	f := s.library(engine.Workflow{Name: "Copy", Steps: []engine.Step{{ID: "copy", Input: "source", Processor: "file.copy", Publish: true}}})
	s.request("POST", "/api/jobs", map[string]int64{"fileId": f.ID, "workflowId": 1}, nil, 200)
	var session protocol.Session
	s.request("POST", "/api/worker/register", protocol.Registration{ID: "node", Name: "node", Capabilities: []string{"file.copy"}}, &session, 200)
	s.request("POST", "/api/workers/node/pause", map[string]bool{"paused": true}, nil, 200)
	s.request("POST", "/api/worker/claim", session, nil, 204)
	s.request("POST", "/api/workers/node/pause", map[string]bool{"paused": false}, nil, 200)
	var l protocol.Lease
	s.request("POST", "/api/worker/claim", session, &l, 200)
	r := protocol.Report{Session: session, Token: l.Token, Progress: .7, Step: "copy"}
	s.request("POST", "/api/worker/heartbeat", r, nil, 204)
	s.request("POST", "/api/jobs/1/cancel", struct{}{}, nil, 200)
	s.request("POST", "/api/worker/complete", r, nil, 409)
	for _, kind := range []string{"link", "extra", "corrupt", "missing"} {
		s.request("POST", "/api/jobs/1/retry", struct{}{}, nil, 200)
		s.request("POST", "/api/worker/claim", session, &l, 200)
		s.request("POST", "/api/worker/heartbeat", r, nil, 409)
		r.Token = l.Token
		dir := filepath.Join(s.cfg.StagingDir, "incoming", l.Token)
		checked(t, os.Mkdir(dir, 0700))
		out := filepath.Join(dir, "copy.dat")
		switch kind {
		case "link":
			checked(t, os.Symlink(original, out))
		case "extra":
			checked(t, os.WriteFile(out, []byte("original"), 0600))
			checked(t, os.WriteFile(filepath.Join(dir, "extra"), nil, 0600))
		case "corrupt":
			checked(t, os.WriteFile(out, []byte("modified"), 0600))
		}
		s.request("POST", "/api/worker/complete", r, nil, 422)
		j := s.state().Recent[0]
		if j.Status != "failed" || len(j.Artifacts) > 0 || strings.Contains(j.Error, l.Token) {
			t.Fatalf("%s: %+v", kind, j)
		}
	}
	data, err := os.ReadFile(original)
	checked(t, err)
	if string(data) != "original" {
		t.Fatal("source modified")
	}
	files, err := os.ReadDir(filepath.Join(s.cfg.StagingDir, "results"))
	checked(t, err)
	if len(files) != 0 {
		t.Fatal("rejected files retained")
	}
}

func TestSSEAndOriginProtection(t *testing.T) {
	s := newSite(t, false)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, "GET", s.url+"/api/events", nil)
	checked(t, err)
	res, err := http.DefaultClient.Do(request)
	checked(t, err)
	defer res.Body.Close()
	reader := bufio.NewReader(res.Body)
	readEvent := func() {
		line, err := reader.ReadString('\n')
		checked(t, err)
		if !strings.HasPrefix(line, "data:") {
			t.Fatalf("not an event: %q", line)
		}
		_, err = reader.ReadString('\n')
		checked(t, err)
	}
	readEvent()
	s.request("PUT", "/api/settings", map[string]int{"scanInterval": 5, "maxAttempts": 2}, nil, 200)
	readEvent()
	r, err := http.NewRequestWithContext(ctx, "PUT", s.url+"/api/settings", strings.NewReader(`{"scanInterval":10,"maxAttempts":1}`))
	checked(t, err)
	r.Header.Set("Origin", "https://not-conduit.invalid")
	blocked, err := http.DefaultClient.Do(r)
	checked(t, err)
	defer blocked.Body.Close()
	if blocked.StatusCode != 403 || s.state().Settings.ScanInterval != 5 {
		t.Fatal("cross-origin settings change")
	}
}

func TestTranscodeAndExplicitPromotion(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	s := newSite(t, true)
	original := filepath.Join(s.cfg.MediaDir, "input.mp4")
	cmd := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=160x96:r=12:d=1", "-c:v", "mpeg4", original)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate source: %s: %v", out, err)
	}
	before, err := os.ReadFile(original)
	checked(t, err)
	w := engine.Workflow{Name: "H.264", Automatic: true, Rules: []engine.Condition{{Field: "media.videoCodec", Op: "exists"}}, Steps: []engine.Step{
		{ID: "video", Processor: "media.transcode", Input: "source", Publish: true, Config: engine.Config{"codec": "libx264", "preset": "veryfast", "container": "mp4", "crf": "23"}},
	}}
	f := s.library(w)
	if f.Metadata["media.videoCodec"] != "mpeg4" || f.Metadata["media.width"] != "160" {
		t.Fatalf("probe: %v", f.Metadata)
	}
	s.startWorker()
	j := s.waitState(func(v store.State) bool { return len(v.Recent) > 0 }).Recent[0]
	if j.Status != "succeeded" || len(j.Artifacts) != 1 || !j.Artifacts[0].Replaceable {
		t.Fatalf("transcode: %+v", j)
	}
	unchanged, err := os.ReadFile(original)
	checked(t, err)
	if !bytes.Equal(unchanged, before) {
		t.Fatal("original changed before confirmation")
	}
	a := j.Artifacts[0]
	endpoint := fmt.Sprintf("/api/artifacts/%d/replace", a.ID)
	stage := filepath.Join(s.cfg.StagingDir, a.Path)
	valid, err := os.ReadFile(stage)
	checked(t, err)
	checked(t, os.WriteFile(stage, make([]byte, len(valid)), 0600))
	s.request("POST", endpoint, struct{}{}, nil, 422)
	unchanged, err = os.ReadFile(original)
	checked(t, err)
	if !bytes.Equal(unchanged, before) {
		t.Fatal("invalid staged bytes replaced original")
	}
	checked(t, os.WriteFile(stage, valid, 0600))
	s.request("POST", endpoint, struct{}{}, nil, 200)
	s.request("POST", endpoint, struct{}{}, nil, 409)
	got, err := os.ReadFile(original)
	checked(t, err)
	backup, err := os.ReadFile(filepath.Join(s.cfg.MediaDir, ".conduit-backup-1"))
	checked(t, err)
	if !bytes.Equal(got, valid) || !bytes.Equal(backup, before) {
		t.Fatal("source or backup mismatch")
	}
	v := s.scan()
	if v.Stats.Files != 1 || len(v.Jobs) != 0 || v.Stats.Succeeded != 1 || !v.Recent[0].Artifacts[0].Replaced {
		t.Fatalf("loop after promotion: %+v", v)
	}
}
