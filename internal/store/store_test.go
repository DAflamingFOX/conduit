package store

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"conduit/internal/engine"
	"conduit/internal/protocol"
)

type codec struct{}

func (codec) Describe(c engine.Config, _ string) (engine.Spec, error) {
	return engine.Spec{Requires: []string{c["encoder"]}}, nil
}
func (codec) Run(context.Context, engine.Task) error      { panic("not executed in store tests") }
func (codec) Validate(context.Context, engine.Task) error { panic("not executed in store tests") }

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) (*Store, File, engine.Workflow) {
	t.Helper()
	s := must(Open(filepath.Join(t.TempDir(), "jobs.db"), engine.Registry{"encode": codec{}}))
	t.Cleanup(func() { s.Close() })
	l := must(s.AddLibrary("Shows", "shows"))
	scan := must(s.BeginScan(l.ID))
	f := File{LibraryID: l.ID, Path: "shows/input.mp4", Size: 32, Revision: "v1", Metadata: engine.Metadata{"file.ext": ".mp4"}}
	ok(t, s.Index(scan, &f))
	ok(t, s.FinishScan(scan, nil))
	w := must(s.SaveWorkflow(engine.Workflow{Name: "First", Automatic: true, Steps: []engine.Step{{ID: "convert", Input: "source", Processor: "encode", Config: engine.Config{"encoder": "h264"}, Publish: true}}}))
	return s, f, w
}
func register(t *testing.T, s *Store, id, encoder string) protocol.Session {
	t.Helper()
	return must(s.Register(protocol.Registration{ID: id, Name: id, Capabilities: []string{"encode", encoder}}))
}

func TestAtomicClaimsExpiryAndLateResults(t *testing.T) {
	s, f, w := fixture(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	id := must(s.Enqueue(f.ID, w.ID))
	if l := must(s.Claim(register(t, s, "wrong", "hevc"))); l != nil {
		t.Fatal("incompatible worker claimed job")
	}
	a, b := register(t, s, "a", "h264"), register(t, s, "b", "h264")
	var wg sync.WaitGroup
	claimed := make(chan protocol.Report, 2)
	for _, worker := range []protocol.Session{a, b} {
		wg.Go(func() {
			l, err := s.Claim(worker)
			if err != nil {
				t.Error(err)
				return
			}
			if l != nil {
				claimed <- protocol.Report{Session: worker, Token: l.Token, Progress: .4, Step: "convert"}
			}
		})
	}
	wg.Wait()
	close(claimed)
	if len(claimed) != 1 {
		t.Fatalf("%d duplicate claims", len(claimed))
	}
	r := <-claimed
	now = now.Add(leaseTTL - time.Second)
	ok(t, s.Heartbeat(r))
	now = now.Add(2 * time.Second)
	if n := must(s.Expire()); n != 0 {
		t.Fatal("heartbeat did not renew")
	}
	if j := must(s.State()).Jobs[0]; j.Progress != .4 || j.Step != "convert" {
		t.Fatalf("progress: %+v", j)
	}
	now = now.Add(leaseTTL)
	if err := s.Heartbeat(r); !errors.Is(err, ErrLease) {
		t.Fatalf("expired heartbeat: %v", err)
	}
	if err := s.Finish(r, []Artifact{{Step: "convert", Path: "late"}}); !errors.Is(err, ErrLease) {
		t.Fatalf("expired finish: %v", err)
	}
	if n := must(s.Expire()); n != 1 {
		t.Fatal("missed expiry")
	}
	l := must(s.Claim(a))
	if l == nil || l.JobID != id || l.Token == r.Token {
		t.Fatal("job not reassigned with new token")
	}
	if err := s.Finish(r, []Artifact{{Step: "convert", Path: "late"}}); !errors.Is(err, ErrLease) {
		t.Fatalf("stale result: %v", err)
	}
	r = protocol.Report{Session: a, Token: l.Token}
	ok(t, s.Finish(r, []Artifact{{Step: "convert", Path: "right", Size: 12, Replaceable: true}}))
	if err := s.Finish(r, []Artifact{{Path: "duplicate"}}); !errors.Is(err, ErrLease) {
		t.Fatal(err)
	}
	j := must(s.History("input", 10, 0)).Items[0]
	if j.ID != id || len(j.Attempts) != 2 || j.Attempts[0].Status != "expired" || j.Attempts[1].Status != "succeeded" || len(j.Artifacts) != 1 || j.Artifacts[0].Path != "right" {
		t.Fatalf("bad history: %+v", j)
	}
}

func TestQueueOrderingVersionsAndRetry(t *testing.T) {
	s, f, w := fixture(t)
	first := must(s.Enqueue(f.ID, w.ID))
	w.Name = "Second"
	secondVersion := must(s.SaveWorkflow(w))
	if _, err := s.SaveWorkflow(w); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale edit: %v", err)
	}
	second := must(s.Enqueue(f.ID, w.ID))
	if _, err := s.Enqueue(f.ID, w.ID); !errors.Is(err, ErrConflict) {
		t.Fatal("duplicate accepted")
	}
	for _, direction := range []string{"up", "bottom", "top", "down"} {
		ok(t, s.Move(second, direction))
		top := must(s.State()).Jobs[0]
		if (top.ID == second) != (direction == "up" || direction == "top") {
			t.Fatalf("%s wrong: %+v", direction, top)
		}
	}
	worker := register(t, s, "worker", "h264")
	ok(t, s.Pause(worker.WorkerID, true))
	if l := must(s.Claim(worker)); l != nil {
		t.Fatal("paused worker claimed")
	}
	ok(t, s.Pause(worker.WorkerID, false))
	l := must(s.Claim(worker))
	if l.Workflow.Name != "First" || l.Workflow.Version != 1 {
		t.Fatal("edit changed queued workflow")
	}
	ok(t, s.Cancel(first))
	if err := s.Heartbeat(protocol.Report{Session: worker, Token: l.Token}); !errors.Is(err, ErrLease) {
		t.Fatal("cancelled lease accepted")
	}
	ok(t, s.Retry(first))
	l = must(s.Claim(worker))
	if l.JobID != second || l.Workflow.Version != secondVersion.Version {
		t.Fatal("retry skipped queue")
	}
	ok(t, s.Finish(protocol.Report{Session: worker, Token: l.Token, Error: "encoder failure"}, nil))
	ok(t, s.Retry(second))
	ok(t, s.ArchiveWorkflow(w.ID))
	state := must(s.State())
	if len(state.Workflows) != 0 || len(state.Jobs) != 2 || state.Jobs[0].Attempts[0].Status != "cancelled" || state.Jobs[1].Attempts[0].Error != "encoder failure" {
		t.Fatalf("lost history: %+v", state)
	}
}

func TestReconciliationAndManagedRevision(t *testing.T) {
	s, f, w := fixture(t)
	for range 2 {
		ok(t, s.AutoQueue(f, []engine.Workflow{w}))
	}
	if n := must(s.State()).Stats.Queued; n != 1 {
		t.Fatalf("duplicate jobs: %d", n)
	}
	worker := register(t, s, "worker", "h264")
	l := must(s.Claim(worker))
	ok(t, s.Finish(protocol.Report{Session: worker, Token: l.Token}, []Artifact{{Step: "convert", Path: "out", Replaceable: true}}))
	artifact := must(s.History("", 1, 0)).Items[0].Artifacts[0]
	v := must(s.Replacement(artifact.ID))
	f.Revision = "promoted"
	ok(t, s.StartPromotion(v, f.Revision))
	ok(t, s.ResolvePromotion(artifact.ID, &f))
	ok(t, s.AutoQueue(f, []engine.Workflow{w}))
	if len(must(s.State()).Jobs) != 0 {
		t.Fatal("processed output automatically requeued")
	}
	scan := must(s.BeginScan(f.LibraryID))
	ok(t, s.FinishScan(scan, errors.New("share disconnected")))
	if n := must(s.Files(0, "", 1, 0)).Total; n != 1 {
		t.Fatal("incomplete scan removed file")
	}
	scan = must(s.BeginScan(f.LibraryID))
	ok(t, s.FinishScan(scan, nil))
	if n := must(s.Files(0, "", 1, 0)).Total; n != 0 {
		t.Fatal("missing file still present")
	}
}

func TestRestartRecoveryAndBoundedExpiry(t *testing.T) {
	s, f, w := fixture(t)
	var seq int
	var name, path string
	ok(t, s.db.QueryRow(`PRAGMA database_list`).Scan(&seq, &name, &path))
	ok(t, s.SetSettings(Settings{MaxAttempts: 1, ScanInterval: 5}))
	id := must(s.Enqueue(f.ID, w.ID))
	worker := register(t, s, "worker", "h264")
	l := must(s.Claim(worker))
	must(s.BeginScan(f.LibraryID))
	ok(t, s.Close())
	s = must(Open(path, s.registry))
	defer s.Close()
	state := must(s.State())
	if state.Libraries[0].Scanning || state.Libraries[0].Error == "" || state.Jobs[0].ID != id || state.Settings.ScanInterval != 5 {
		t.Fatalf("lost restart state: %+v", state)
	}
	old := protocol.Report{Session: worker, Token: l.Token}
	register(t, s, "worker", "h264")
	if err := s.Heartbeat(old); !errors.Is(err, ErrSession) {
		t.Fatalf("prior session: %v", err)
	}
	s.now = func() time.Time { return time.Now().Add(time.Minute) }
	if n := must(s.Expire()); n != 1 {
		t.Fatal("abandoned worker not recovered")
	}
	if j := must(s.History("", 5, 0)).Items[0]; j.Status != "failed" || j.Attempts[0].Status != "expired" {
		t.Fatal("expiry limit ignored")
	}
}
