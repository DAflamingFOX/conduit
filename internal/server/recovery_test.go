package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"conduit/internal/engine"
	"conduit/internal/protocol"
	"conduit/internal/store"
)

func TestInterruptedValidationAndAbandonedUploads(t *testing.T) {
	s := newSite(t, false)
	checked(t, os.WriteFile(filepath.Join(s.cfg.MediaDir, "input.txt"), []byte("source"), 0600))
	s.library(engine.Workflow{Name: "Mirror", Automatic: true, Steps: []engine.Step{{ID: "copy", Input: "source", Processor: "file.copy", Publish: true}}})
	gen, err := s.app.db.AuthenticateWorker("worker-1", s.cfg.WorkerToken)
	checked(t, err)
	session, err := s.app.db.Register(protocol.Registration{ID: "worker-1", Name: "Node", Capabilities: []string{"file.copy", "conduit.safety.v1"}}, gen)
	checked(t, err)
	claim := func() protocol.Report {
		t.Helper()
		lease, err := s.app.db.Claim(session, s.app.admission(testClaim(session)))
		checked(t, err)
		if lease == nil {
			t.Fatal("no job available")
		}
		dir := filepath.Join(s.cfg.StagingDir, "incoming", lease.Token)
		checked(t, os.Mkdir(dir, 0700))
		checked(t, os.WriteFile(filepath.Join(dir, "copy.txt"), []byte("source"), 0600))
		return protocol.Report{Session: session, Token: lease.Token}
	}
	abandoned := claim()
	checked(t, s.app.db.Cancel(1))
	checked(t, s.app.db.Retry(1))
	active := claim()
	unrelated := filepath.Join(s.cfg.StagingDir, "incoming", "unrelated")
	checked(t, os.Mkdir(unrelated, 0700))
	checked(t, s.app.cleanUploads())
	if _, err := os.Stat(filepath.Join(s.cfg.StagingDir, "incoming", abandoned.Token)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("abandoned upload retained")
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatal("unknown directory removed")
	}

	// A connection drops after the server has taken ownership of the upload.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.app.complete(ctx, active); !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted completion: %v", err)
	}
	checked(t, s.app.cleanUploads())
	s.request("POST", "/api/worker/complete", active, nil, 204)
	s.request("POST", "/api/worker/complete", active, nil, 409)
	j := s.state().Recent[0]
	if j.Status != "succeeded" || len(j.Attempts) != 2 || len(j.Artifacts) != 1 {
		t.Fatal(j)
	}
	checked(t, s.app.cleanUploads())
	out, err := os.ReadFile(filepath.Join(s.cfg.StagingDir, j.Artifacts[0].Path))
	checked(t, err)
	if string(out) != "source" {
		t.Fatalf("accepted bytes lost: %q", out)
	}
}

func TestPrivateRootsCannotEnterAutomaticWorkflows(t *testing.T) {
	root := t.TempDir()
	cfg := Config{MediaDir: root, ConfigDir: filepath.Join(root, "db"), StagingDir: filepath.Join(root, "outputs"), TokenFile: filepath.Join(root, "worker-token"), WorkerToken: "private"}
	checked(t, os.WriteFile(cfg.TokenFile, []byte(cfg.WorkerToken), 0600))
	checked(t, os.WriteFile(filepath.Join(root, "input.txt"), []byte("source"), 0600))
	proxyFixture(t, &cfg)
	app, err := New(t.Context(), cfg)
	checked(t, err)
	defer app.Close()
	checked(t, os.WriteFile(filepath.Join(cfg.StagingDir, "results", "previous.txt"), []byte("result"), 0600))
	if _, err := app.addLibrary("Staged", "outputs/results", nil); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("allowed direct staging index: %v", err)
	}
	l, err := app.addLibrary("Archive", ".", append(store.DefaultExtensions(), "txt"))
	checked(t, err)
	_, err = app.db.SaveWorkflow(engine.Workflow{Name: "Mirror", Automatic: true, Steps: []engine.Step{{ID: "copy", Input: "source", Processor: "file.copy", Publish: true}}})
	checked(t, err)
	scan, err := app.db.BeginScan(l.ID)
	checked(t, err)
	checked(t, app.walk(t.Context(), scan))
	checked(t, app.db.FinishScan(scan, nil))
	state, err := app.db.State()
	checked(t, err)
	if state.Stats.Files != 1 || len(state.Jobs) != 1 || state.Jobs[0].Path != "input.txt" {
		t.Fatalf("private paths indexed or queued: %+v", state)
	}
}
