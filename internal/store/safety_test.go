package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"conduit/internal/safefile"
)

func TestSafetyPolicyRequiresCompleteUpdate(t *testing.T) {
	s, _, _ := fixture(t)
	v := must(s.Safety())
	v.CacheFloorGB = 0
	v.FreePercent = 90
	var decoded SafetySettings
	ok(t, json.Unmarshal([]byte(encode(v)), &decoded))
	ok(t, s.SetSafety(decoded))
	for _, key := range []string{"cacheFloorGB", "autoPurgeBackups", "failureLimit"} {
		var fields map[string]any
		ok(t, json.Unmarshal([]byte(encode(v)), &fields))
		fields[key] = nil
		if json.Unmarshal([]byte(encode(fields)), &decoded) == nil {
			t.Fatalf("accepted null %s", key)
		}
		delete(fields, key)
		if json.Unmarshal([]byte(encode(fields)), &decoded) == nil {
			t.Fatalf("accepted missing %s", key)
		}
	}
	bad := v
	bad.FreePercent++
	if !errors.Is(s.SetSafety(bad), ErrInvalid) || must(s.Safety()) != v {
		t.Fatal("invalid policy update changed active thresholds")
	}
}

func TestSafetyIndependentPersistentHolds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.db")
	s := must(Open(path, nil))
	ok(t, s.SetHold(true))
	ok(t, s.TripStorage("lost marker"))
	ok(t, s.TripStorage("still missing"))
	ok(t, s.Close())
	s = must(Open(path, nil))
	defer s.Close()
	state := must(s.State())
	if len(state.Holds) != 2 || state.Holds[0].Reason != "lost marker" || !must(s.Held()) {
		t.Fatalf("unexpected restored holds: %+v", state.Holds)
	}
	if !errors.Is(s.Resume("server", "storage", false), ErrConflict) {
		t.Fatal("unsafe resume succeeded")
	}
	ok(t, s.Resume("server", "storage", true))
	if !must(s.Held()) || !errors.Is(s.Resume("server", "storage", true), ErrConflict) {
		t.Fatal("storage reset cleared operator hold or allowed replay")
	}
	ok(t, s.SetHold(false))
	page := must(s.SafetyEvents(1, 1))
	if must(s.Held()) || page.Total != 2 || len(page.Items) != 1 || page.Items[0].Subject != "drain" || page.Items[0].Cleared == 0 {
		t.Fatalf("unexpected event ledger: %+v", page)
	}
}

func TestSafetyResumeRequiresFreshHealthyWorker(t *testing.T) {
	s, _, _ := fixture(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	register(t, s, "cpu", "h264")
	ok(t, s.Pause("cpu", true))
	ok(t, s.write(func(tx *sql.Tx) error {
		return trip(tx, s.millis(), "worker", "cpu", "storage", "cache unavailable")
	}))
	pool := safefile.Capacity{Healthy: true, Total: 1 << 40, Available: 1 << 39, Pool: "test"}
	a := Admission{Cache: pool, Stage: pool, Incoming: pool, MediaHealthy: true}
	measure := func() {
		ok(t, changed(s.db.Exec(`UPDATE workers SET admission=?,measured=? WHERE id='cpu'`, encode(a), s.millis())))
	}
	measure()
	now = now.Add(16 * time.Second)
	if !errors.Is(s.Resume("worker", "cpu", true), ErrConflict) {
		t.Fatal("accepted stale capacity")
	}
	a.Cache.Available = 1
	measure()
	if !errors.Is(s.Resume("worker", "cpu", true), ErrConflict) {
		t.Fatal("accepted exhausted cache")
	}
	a.Cache = pool
	measure()
	ok(t, s.Resume("worker", "cpu", true))
	if !must(s.Workers())[0].Paused || len(must(s.Holds())) != 0 {
		t.Fatal("resume must clear the trip but not the operator pause")
	}
}

func TestMountEmptyScanOnlyAfterDisappearance(t *testing.T) {
	s, f, _ := fixture(t)
	scan := must(s.BeginScan(f.LibraryID))
	if !must(s.ScanWouldEmpty(scan)) {
		t.Fatal("empty walk would reconcile previously visible files")
	}
	ok(t, s.Index(scan, &f))
	if must(s.ScanWouldEmpty(scan)) {
		t.Fatal("nonempty walk blocked")
	}
	ok(t, s.FinishScan(scan, nil))
	if _, err := s.ScanWouldEmpty(scan); !errors.Is(err, ErrConflict) {
		t.Fatal("accepted stale scan")
	}
	library := must(s.AddLibrary("Empty", "empty", nil))
	if must(s.ScanWouldEmpty(must(s.BeginScan(library.ID)))) {
		t.Fatal("first scan of empty library blocked")
	}
}
