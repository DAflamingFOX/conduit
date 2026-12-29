package worker

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"conduit/internal/protocol"
	"conduit/internal/safefile"
)

func TestCapacityScratchAndUpload(t *testing.T) {
	c, lease := fixture(t)
	scratch, err := os.OpenRoot(c.CacheDir)
	if err != nil {
		t.Fatal(err)
	}
	defer scratch.Close()
	dest, err := os.OpenRoot(c.StagingDir)
	if err != nil {
		t.Fatal(err)
	}
	defer dest.Close()
	for _, name := range []string{"result", ".sample-1"} {
		if err := scratch.WriteFile(name, []byte("sample"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := scratchUsage(c.CacheDir, 11); !errors.Is(err, errStorage) {
		t.Fatalf("missed sample usage: %v", err)
	}
	if err := scratchUsage(c.CacheDir, lease.CacheBudgetBytes); err != nil {
		t.Fatal(err)
	}
	remaining := int64(5)
	if err := publish(t.Context(), scratch, dest, "result", &remaining); !errors.Is(err, errStorage) {
		t.Fatalf("oversized upload: %v", err)
	}
	assertEmpty(t, c.StagingDir)
}

func TestCapacitySharedWorkerPool(t *testing.T) {
	a := attempt{lease: &protocol.Lease{FreePercent: 10}}
	pool := safefile.Capacity{Pool: "local", Total: 100, Available: 50, Healthy: true}
	c := protocol.ClaimRequest{MediaHealthy: true, Cache: pool, Incoming: pool}
	if err := a.fits(c, 30, 11); !errors.Is(err, errStorage) {
		t.Fatalf("shared pool overcommitted: %v", err)
	}
	c.Incoming.Pool = "remote"
	if err := a.fits(c, 30, 11); err != nil {
		t.Fatal(err)
	}
}

func TestSafetyWorkerFailures(t *testing.T) {
	c, lease := fixture(t)
	reports := make(chan protocol.Report, 1)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p protocol.Report
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Error(err)
		}
		reports <- p
	}))
	defer s.Close()
	c.ServerURL = s.URL
	a := attempt{worker: &worker{config: c}, lease: &lease}
	for kind, cause := range map[string]error{"storage": &os.PathError{Err: syscall.ENOSPC}, "processor": errors.New("oom_kill"), "oom": errOOM} {
		if err := a.finish(t.Context(), cause); err != nil {
			t.Fatal(err)
		}
		if r := <-reports; r.FailureKind != kind {
			t.Errorf("%v reported as %q", cause, r.FailureKind)
		}
	}
}

func TestSafetyCgroupOOM(t *testing.T) {
	dir := t.TempDir()
	memory := filepath.Join(dir, "memory.current")
	for _, tc := range []struct {
		data  string
		kills uint64
		known bool
	}{
		{"oom 12\noom_group_kill 3\n", 0, false},
		{"oom_kill unknown\n", 0, false},
		{"oom 12\noom_kill 0\n", 0, true},
		{"oom 12\noom_kill 2\noom_group_kill 1\n", 2, true},
	} {
		if err := os.WriteFile(filepath.Join(dir, "memory.events"), []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		if n, ok := oomKills(memory); n != tc.kills || ok != tc.known {
			t.Errorf("%q: got %d, %t", tc.data, n, ok)
		}
	}
}
