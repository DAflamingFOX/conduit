package store

import (
	"strings"
	"sync"
	"testing"

	"conduit/internal/protocol"
	"conduit/internal/safefile"
)

func ample() Admission {
	cache := safefile.Capacity{Healthy: true, Pool: "cache", Available: 100_000_000_000, Total: 100_000_000_000}
	stage := cache
	stage.Pool = "stage"
	return Admission{Cache: cache, Stage: stage, Incoming: stage, MediaHealthy: true}
}

func TestCapacityReservationConcurrent(t *testing.T) {
	s, f, w := fixture(t)
	must(s.Enqueue(f.ID, w.ID))
	w.Name = "next"
	must(s.SaveWorkflow(w))
	must(s.Enqueue(f.ID, w.ID))
	a := ample()
	// Worker sees ample incoming space, but server has room for only one output.
	a.Stage.Available = 15_000_000_000 + 80<<20
	workers := []protocol.Session{register(t, s, "a", "h264"), register(t, s, "b", "h264")}
	var wg sync.WaitGroup
	var leases [2]*protocol.Lease
	for i, worker := range workers {
		wg.Go(func() {
			l, err := s.Claim(worker, a)
			if err != nil {
				t.Error(err)
			}
			leases[i] = l
		})
	}
	wg.Wait()
	if (leases[0] == nil) == (leases[1] == nil) {
		t.Fatal("expected exactly one lease under shared staging limit")
	}
	winner := 0
	if leases[0] == nil {
		winner = 1
	}
	l := leases[winner]
	if l.CacheBudgetBytes != 64<<20+2*f.Size || l.StageBudgetBytes != l.CacheBudgetBytes || l.FreePercent != 15 || l.CacheFloorGB != 50 {
		t.Fatalf("unexpected lease budget: %+v", l)
	}
	next := must(s.Claim(workers[1-winner], ample()))
	if next == nil {
		t.Fatal("worker could not use restored capacity")
	}
	ok(t, s.Cancel(l.JobID))
	ok(t, s.Retry(l.JobID))
	if next := must(s.Claim(workers[winner], a)); next != nil {
		t.Fatal("cancellation released another attempt's reservation")
	}
	r := protocol.Report{Session: workers[1-winner], Token: next.Token}
	ok(t, s.Finish(r, []Artifact{{Step: "convert", Path: "out", Size: 32}}, FinishEvidence{}))
	if must(s.Claim(workers[winner], a)) == nil {
		t.Fatal("completed or cancelled attempt still reserved space")
	}
}

func TestReservationSharedCacheAndLegacyLease(t *testing.T) {
	s, f, w := fixture(t)
	first := must(s.Enqueue(f.ID, w.ID))
	w.Name = "next"
	must(s.SaveWorkflow(w))
	must(s.Enqueue(f.ID, w.ID))
	worker := register(t, s, "worker", "h264")
	a := ample()
	a.Cache.Available = 50_000_000_000 + 80<<20
	l := must(s.Claim(worker, a))
	other := register(t, s, "other", "h264")
	if must(s.Claim(other, a)) != nil {
		t.Fatal("concurrent cache reservations crossed shared cache floor")
	}
	_, err := s.db.Exec(`UPDATE attempts SET reserved_cache_bytes=NULL,reserved_stage_bytes=NULL WHERE token=?`, l.Token)
	ok(t, err)
	if must(s.Claim(other, ample())) != nil {
		t.Fatal("legacy lease admitted new work")
	}
	ok(t, s.Cancel(first))
	if must(s.Claim(other, a)) == nil {
		t.Fatal("cancelled legacy attempt still blocks admission")
	}
}

func TestCapacityStorageLossWhilePaused(t *testing.T) {
	s, f, w := fixture(t)
	must(s.Enqueue(f.ID, w.ID))
	worker := register(t, s, "worker", "h264")
	ok(t, s.Pause(worker.WorkerID, true))
	a := ample()
	a.Incoming.Healthy = false
	must(s.Claim(worker, a))
	if s.Resume("worker", worker.WorkerID, true) == nil {
		t.Fatal("resumed while mount was missing")
	}
	ok(t, s.Pause(worker.WorkerID, false))
	if must(s.Claim(worker, ample())) != nil {
		t.Fatal("storage trip auto-cleared on recovery")
	}
	ok(t, s.Resume("worker", worker.WorkerID, true))
	if must(s.Claim(worker, ample())) == nil {
		t.Fatal("healthy worker still blocked after explicit resume")
	}
}

func TestCapacitySkipsOversizeAndReportsReason(t *testing.T) {
	s, f, w := fixture(t)
	scan := must(s.BeginScan(f.LibraryID))
	ok(t, s.Index(scan, &f))
	large := f
	large.Path, large.Size, large.ID = "shows/large.mp4", 1<<30, 0
	ok(t, s.Index(scan, &large))
	ok(t, s.FinishScan(scan, nil))
	must(s.Enqueue(large.ID, w.ID))
	small := must(s.Enqueue(f.ID, w.ID))
	worker := register(t, s, "worker", "h264")
	a := ample()
	a.Incoming.Available = 15_000_000_000 + 80<<20
	if l := must(s.Claim(worker, a)); l == nil || l.JobID != small {
		t.Fatal("large job blocked smaller job")
	}
	if got := must(s.Workers())[0]; !strings.Contains(got.Blocked, "staging") || got.Admission != a || got.Measured == 0 {
		t.Fatalf("missing worker capacity evidence: %+v", got)
	}
}

func TestCapacitySharedPoolAndLegacyWorker(t *testing.T) {
	s, f, w := fixture(t)
	must(s.Enqueue(f.ID, w.ID))
	old := enroll(s, protocol.Registration{ID: "old", Name: "old", Capabilities: []string{"encode", "h264"}})
	if must(s.Claim(old, Admission{})) != nil || !strings.Contains(must(s.Workers())[0].Blocked, "upgrade") {
		t.Fatal("legacy worker must be fenced with upgrade reason")
	}
	worker := register(t, s, "worker", "h264")
	a := ample()
	a.Cache.Pool = a.Incoming.Pool
	a.Cache.Available = 50_000_000_000 + 80<<20
	if must(s.Claim(worker, a)) != nil {
		t.Fatal("cache floor would be crossed by combined scratch and staging")
	}
	a.Cache.Pool = "separate"
	if must(s.Claim(worker, a)) == nil {
		t.Fatal("separate filesystems should fit")
	}
}
