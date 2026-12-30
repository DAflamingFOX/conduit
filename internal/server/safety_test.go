package server

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"conduit/internal/engine"
	"conduit/internal/store"
)

func TestSafetyEmptyScanConfirmation(t *testing.T) {
	s := newSite(t, false)
	file := filepath.Join(s.cfg.MediaDir, "input.txt")
	checked(t, os.WriteFile(file, []byte("test"), 0600))
	s.library(engine.Workflow{Name: "Copy", Steps: []engine.Step{{ID: "copy", Processor: "file.copy", Input: "source", Publish: true}}})
	checked(t, os.Remove(file))
	state := s.scan()
	if state.Stats.Files != 1 || !strings.Contains(state.Libraries[0].Error, "became empty") {
		t.Fatalf("index discarded: %+v", state.Libraries)
	}
	s.request("POST", "/api/libraries/1/scan", map[string]bool{"confirmEmpty": true}, nil, 200)
	state = s.waitState(func(v store.State) bool { return !v.Libraries[0].Scanning })
	if state.Stats.Files != 0 || state.Libraries[0].Error != "" {
		t.Fatalf("confirmed scan: %+v", state.Libraries)
	}
	s.request("PUT", "/api/safety", map[string]int{"freePercent": 1}, nil, 400)
	s.request("POST", "/api/safety/hold", map[string]bool{"paused": true}, nil, 200)
	if held, err := s.app.db.Held(); !held || err != nil {
		t.Fatal("drain missing", err)
	}
	s.request("POST", "/api/safety/hold", map[string]bool{"paused": false}, nil, 200)
	if held, err := s.app.db.Held(); held || err != nil {
		t.Fatal("drain still active", err)
	}
}

func markedConfig(t *testing.T) Config {
	t.Helper()
	cfg := Config{MediaDir: t.TempDir(), ConfigDir: t.TempDir(), StagingDir: t.TempDir(), WorkerToken: "fixture", MediaCheckPath: ".conduit-marker"}
	proxyFixture(t, &cfg)
	checked(t, os.Mkdir(filepath.Join(cfg.StagingDir, "incoming"), 0700))
	write := func(name, data string) string {
		checked(t, os.WriteFile(name, []byte(data), 0600))
		return fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	}
	cfg.MediaCheckSHA256 = write(filepath.Join(cfg.MediaDir, cfg.MediaCheckPath), "media")
	cfg.StagingCheckSHA256 = write(filepath.Join(cfg.StagingDir, "incoming", ".conduit-volume"), "stage")
	return cfg
}

func TestMountLostBeforeScan(t *testing.T) {
	cfg := markedConfig(t)
	app, err := New(t.Context(), cfg)
	checked(t, err)
	defer app.Close()
	library, err := app.addLibrary("Library", ".", nil)
	checked(t, err)
	checked(t, os.Remove(filepath.Join(cfg.MediaDir, cfg.MediaCheckPath)))
	if err := app.startScan(library.ID, false); err == nil {
		t.Fatal("scan accepted missing canary")
	}
	checked(t, os.Remove(filepath.Join(cfg.StagingDir, "incoming", ".conduit-volume")))
	if app.stageHealth.Check(t.Context()).Healthy {
		t.Fatal("missing staging marker considered healthy")
	}
}
