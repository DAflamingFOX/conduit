package server

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"conduit/internal/engine"
	"conduit/internal/store"
)

func (s *site) reportItems(workflow int) []store.AnalysisItem {
	s.Helper()
	var run struct{ ID int64 }
	s.request("POST", "/api/analyses", map[string]int{"libraryId": 1, "workflowId": workflow, "version": 1}, &run, 200)
	path := fmt.Sprintf("/api/analyses/%d", run.ID)
	deadline := time.Now().Add(10 * time.Second)
	for {
		var a store.Analysis
		s.request("GET", path, nil, &a, 200)
		if a.Status == "completed" {
			break
		}
		if a.Status != "running" || time.Now().After(deadline) {
			s.Fatalf("analysis failed: %+v", a)
		}
		time.Sleep(10 * time.Millisecond)
	}
	var page store.Page[store.AnalysisItem]
	s.request("GET", path+"/items", nil, &page, 200)
	return page.Items
}

func TestAnalysisReadOnlySample(t *testing.T) {
	s := newSite(t, false)
	path := filepath.Join(s.cfg.MediaDir, "input.mkv")
	if out, err := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=160x96:r=10:d=2", "-c:v", "libx264", path).CombinedOutput(); err != nil {
		t.Fatalf("fixture: %s %v", out, err)
	}
	before, err := os.ReadFile(path)
	checked(t, err)
	s.library(engine.Workflow{Name: "Sample", Steps: []engine.Step{{ID: "preview", Input: "source", Publish: true, Processor: "media.render", Config: engine.Config{"sampleDuration": "1"}}}})
	items := s.reportItems(1)
	if len(items) != 1 || items[0].Category != "sample" || !items[0].Details.Provisional || items[0].Details.Correctable {
		t.Fatalf("sample: %+v", items)
	}
	after, err := os.ReadFile(path)
	checked(t, err)
	if !bytes.Equal(before, after) {
		t.Fatal("preview changed source")
	}
	for _, dir := range []string{s.cache, filepath.Join(s.cfg.StagingDir, "incoming"), filepath.Join(s.cfg.StagingDir, ".validating"), filepath.Join(s.cfg.StagingDir, "results")} {
		entries, err := os.ReadDir(dir)
		checked(t, err)
		if len(entries) != 0 {
			t.Fatalf("unexpected writes: %v", entries)
		}
	}
	s.request("PUT", "/api/analyses/1/items/1", map[string]any{"excluded": false, "reviewed": true, "keepIndices": []int{1}}, nil, 400)
	state := s.state()
	if len(state.Jobs)+len(state.Recent) != 0 {
		t.Fatal("preview queued work")
	}
}

func TestAnalysisReviewQueue(t *testing.T) {
	s := newSite(t, false)
	source := filepath.Join(s.cfg.MediaDir, "input.txt")
	checked(t, os.WriteFile(source, []byte("example"), 0600))
	s.library(engine.Workflow{Name: "Generic", Steps: []engine.Step{{ID: "archive", Input: "source", Publish: true, Processor: "file.gzip"}}})
	items := s.reportItems(1)
	if len(items) != 1 || items[0].Category != "other" || !items[0].Details.NeedsReview {
		t.Fatalf("unknown adapter: %+v", items)
	}
	queue := map[string]any{"fileIds": []int{1}}
	s.request("POST", "/api/analyses/1/queue", queue, nil, 409)
	review := map[string]bool{"excluded": false, "reviewed": true}
	s.request("PUT", "/api/analyses/1/items/1", review, nil, 200)
	s.request("POST", "/api/analyses/1/queue", queue, nil, 200)
	s.request("PUT", "/api/analyses/1/items/1", review, nil, 409)
	duplicate := s.reportItems(1)
	if len(duplicate) != 1 || !duplicate[0].Details.Duplicate || duplicate[0].JobID == 0 {
		t.Fatalf("lost duplicate link: %+v", duplicate)
	}
	s.request("POST", "/api/analyses/2/queue", queue, nil, 409)
	if len(s.state().Jobs) != 1 {
		t.Fatal("expected one explicit job")
	}
}

type waitingPreview struct {
	engine.Processor
	started, stopped chan struct{}
}

func (p waitingPreview) Preview(ctx context.Context, _ engine.Task) (engine.Preview, error) {
	close(p.started)
	<-ctx.Done()
	close(p.stopped)
	return engine.Preview{}, ctx.Err()
}

func TestAnalysisCancelDuringPreview(t *testing.T) {
	s := newSite(t, false)
	p := waitingPreview{s.app.registry["file.copy"], make(chan struct{}), make(chan struct{})}
	s.app.registry["file.copy"] = p
	checked(t, os.WriteFile(filepath.Join(s.cfg.MediaDir, "input.txt"), []byte("example"), 0600))
	s.library(engine.Workflow{Name: "Copy", Steps: []engine.Step{{ID: "copy", Processor: "file.copy", Input: "source", Publish: true}}})
	start := map[string]int{"workflowId": 1, "version": 1, "libraryId": 1}
	s.request("POST", "/api/analyses", start, nil, 200)
	select {
	case <-p.started:
	case <-time.After(3 * time.Second):
		t.Fatal("preview never started")
	}
	s.request("POST", "/api/analyses", start, nil, 409)
	s.request("POST", "/api/analyses/1/cancel", struct{}{}, nil, 200)
	select {
	case <-p.stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("preview did not stop")
	}
	var run store.Analysis
	s.request("GET", "/api/analyses/1", nil, &run, 200)
	if run.Status != "cancelled" || run.Processed != 0 {
		t.Fatalf("committed cancelled preview: %+v", run)
	}
}

func TestAnalysisDamagedMedia(t *testing.T) {
	s := newSite(t, false)
	checked(t, os.WriteFile(filepath.Join(s.cfg.MediaDir, "input.mkv"), []byte("broken"), 0600))
	s.library(engine.Workflow{Name: "Media", Rules: []engine.Condition{{Field: "media.videoCodec", Op: "exists"}}, Steps: []engine.Step{{ID: "out", Input: "source", Publish: true, Processor: "media.render"}}})
	items := s.reportItems(1)
	if len(items) != 1 || items[0].Category != "blocked" {
		t.Fatalf("damaged input silently skipped: %+v", items)
	}
}
