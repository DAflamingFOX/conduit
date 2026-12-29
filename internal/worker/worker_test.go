package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"conduit/internal/engine"
	"conduit/internal/protocol"
)

func fixture(t *testing.T) (Config, protocol.Lease) {
	t.Helper()
	c := Config{ID: "worker-1", Token: "shared-secret", MediaDir: t.TempDir(), CacheDir: t.TempDir(), StagingDir: t.TempDir()}
	path := filepath.Join(c.MediaDir, "sample.txt")
	if err := os.WriteFile(path, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	l := protocol.Lease{
		JobID: 13, Token: strings.Repeat("a", 48), Path: "sample.txt", TTLSeconds: 1,
		CacheBudgetBytes: 12, StageBudgetBytes: 6, FreePercent: 1,
		Metadata: engine.Metadata{"file.ext": ".txt", "file.size": "6", "file.mtimeNs": strconv.FormatInt(info.ModTime().UnixNano(), 10)},
		Workflow: engine.Workflow{Name: "Copy", Steps: []engine.Step{
			{ID: "private", Input: "source", Processor: "file.copy"},
			{ID: "export", Input: "private", Processor: "file.copy", Publish: true},
		}},
	}
	return c, l
}

// Use the real file processors, independent of the host's media toolchain.
func runWorker(t *testing.T, c Config, handle func(http.ResponseWriter, *http.Request, protocol.Report, context.CancelFunc)) error {
	t.Helper()
	t.Setenv("PATH", "")
	ctx, stop := context.WithTimeout(t.Context(), 6*time.Second)
	defer stop()
	var sessions atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+c.Token {
			t.Error("missing worker authentication or incorrect method")
			stop()
			return
		}
		if r.URL.Path == protocol.WorkerAPI+"register" {
			var reg protocol.Registration
			if err := json.NewDecoder(r.Body).Decode(&reg); err != nil || reg.ID != c.ID || reg.Name != c.ID ||
				!slices.Contains(reg.Capabilities, "file.copy") || !slices.Contains(reg.Capabilities, protocol.SafetyCapability) {
				t.Errorf("invalid registration: %+v, %v", reg, err)
			}
			json.NewEncoder(w).Encode(protocol.Session{WorkerID: reg.ID, Session: fmt.Sprint(sessions.Add(1))})
			return
		}
		var report protocol.Report
		decoder := json.NewDecoder(r.Body)
		if r.URL.Path == protocol.WorkerAPI+"claim" {
			var claim protocol.ClaimRequest
			if err := decoder.Decode(&claim); err != nil || !claim.MediaHealthy || !claim.Cache.Healthy || !claim.Incoming.Healthy {
				t.Errorf("invalid measurements: %+v, %v", claim, err)
			}
			report.Session = claim.Session
		} else if err := decoder.Decode(&report); err != nil {
			t.Error(err)
		}
		if report.WorkerID != c.ID || report.Session.Session != fmt.Sprint(sessions.Load()) {
			t.Errorf("invalid session: %+v", report.Session)
		}
		handle(w, r, report, stop)
	}))
	defer server.Close()
	c.ServerURL = server.URL + "/"
	err := Run(ctx, c)
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatal("worker did not finish the scenario")
	}
	return err
}

func assertEmpty(t *testing.T, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Errorf("unexpected files in %s: %v, %v", dir, entries, err)
		}
	}
}

func TestRunRenewsThroughValidationAndPreservesAcceptedFiles(t *testing.T) {
	c, lease := fixture(t)
	var claimed, validating atomic.Bool
	renewed := make(chan struct{}, 1)
	result := filepath.Join(c.StagingDir, "results")
	err := runWorker(t, c, func(w http.ResponseWriter, r *http.Request, p protocol.Report, stop context.CancelFunc) {
		switch r.URL.Path {
		case protocol.WorkerAPI + "claim":
			if p.Session.Session == "1" {
				w.WriteHeader(http.StatusNoContent)
			} else if claimed.Swap(true) {
				w.WriteHeader(http.StatusUnauthorized)
				fmt.Fprint(w, `{"error":"token revoked"}`)
			} else {
				json.NewEncoder(w).Encode(lease)
			}
		case protocol.WorkerAPI + "heartbeat":
			if p.Session.Session == "1" && p.Token == "" {
				w.WriteHeader(http.StatusForbidden) // expired idle session
				return
			}
			if validating.Load() {
				if p.Token != lease.Token || p.Step != "export" || p.Progress != 1 {
					t.Errorf("invalid progress during validation: %+v", p)
				}
				select {
				case renewed <- struct{}{}:
				default:
				}
			}
			w.WriteHeader(http.StatusNoContent)
		case protocol.WorkerAPI + "complete":
			incoming := filepath.Join(c.StagingDir, "incoming", lease.Token)
			files, err := os.ReadDir(incoming)
			if err != nil || len(files) != 1 || files[0].Name() != "export.txt" || p.Token != lease.Token {
				t.Errorf("unexpected publication: %v, %v", files, err)
			}
			validating.Store(true)
			select {
			case <-renewed:
			case <-r.Context().Done():
				t.Error("validation interrupted before renewal")
				return
			}
			if err := os.Rename(incoming, result); err != nil {
				t.Error(err)
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			stop()
		}
	})
	if err == nil || !strings.Contains(err.Error(), "token revoked") {
		t.Fatalf("expected terminal authentication error, got %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(result, "export.txt")); err != nil || string(data) != "sample" {
		t.Errorf("accepted result: %q, %v", data, err)
	}
	assertEmpty(t, c.CacheDir, filepath.Join(c.StagingDir, "incoming"))
}

func TestCompletedUploadBelongsToServer(t *testing.T) {
	for _, reason := range []string{"accepted", "revoked", "rejected", "shutdown"} {
		t.Run(reason, func(t *testing.T) {
			c, lease := fixture(t)
			var claimed, validating atomic.Bool
			err := runWorker(t, c, func(w http.ResponseWriter, r *http.Request, p protocol.Report, stop context.CancelFunc) {
				switch r.URL.Path {
				case protocol.WorkerAPI + "claim":
					if claimed.Swap(true) {
						stop()
						return
					}
					json.NewEncoder(w).Encode(lease)
				case protocol.WorkerAPI + "heartbeat":
					if validating.Load() && reason == "revoked" {
						w.WriteHeader(http.StatusConflict)
					} else {
						w.WriteHeader(http.StatusNoContent)
					}
				case protocol.WorkerAPI + "complete":
					if validating.Swap(true) {
						t.Error("retried terminal attempt")
					}
					// Leave the old path visible, as it can be in the worker's
					// NFS cache even after the server moved the directory.
					switch reason {
					case "accepted":
						w.WriteHeader(http.StatusNoContent)
					case "rejected":
						w.WriteHeader(http.StatusUnprocessableEntity)
					case "shutdown":
						stop()
					case "revoked":
						<-r.Context().Done() // heartbeat must interrupt validation
					}
				default:
					t.Errorf("unexpected request: %s: %s", r.URL.Path, p.Error)
					stop()
				}
			})
			if err != nil || !validating.Load() {
				t.Fatalf("did not stop cleanly after validation: %v", err)
			}
			assertEmpty(t, c.CacheDir)
			data, err := os.ReadFile(filepath.Join(c.StagingDir, "incoming", lease.Token, "export.txt"))
			if err != nil || string(data) != "sample" {
				t.Fatalf("worker damaged the handed-off upload: %q, %v", data, err)
			}
		})
	}
}

func TestPartialUploadIsRemoved(t *testing.T) {
	c, lease := fixture(t)
	lease.StageBudgetBytes = 7
	incoming, err := openIncoming(c.StagingDir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer incoming.Close()
	scratch, err := os.OpenRoot(c.CacheDir)
	if err != nil {
		t.Fatal(err)
	}
	defer scratch.Close()
	if err := scratch.WriteFile("first", []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	a := attempt{worker: &worker{incoming: incoming}, lease: &lease}
	plan := engine.Plan{
		{Step: engine.Step{ID: "first", Publish: true}},
		{Step: engine.Step{ID: "missing", Publish: true}},
	}
	if err := a.upload(t.Context(), scratch, plan); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing second output: %v", err)
	}
	assertEmpty(t, incoming.Name())
}

func TestUnsafeOrStaleLeaseFailsWithoutPublishing(t *testing.T) {
	for _, problem := range []string{"escaped source", "escaped token", "stale revision", "lost mount", "capacity overflow"} {
		t.Run(problem, func(t *testing.T) {
			c, lease := fixture(t)
			switch problem {
			case "capacity overflow":
				lease.CacheBudgetBytes = 1<<63 - 1
			case "escaped source":
				external := filepath.Join(t.TempDir(), "secret")
				if err := os.WriteFile(external, []byte("secret"), 0600); err != nil {
					t.Fatal(err)
				}
				lease.Path = "link"
				delete(lease.Metadata, "file.mtimeNs")
				if err := os.Symlink(external, filepath.Join(c.MediaDir, lease.Path)); err != nil {
					t.Fatal(err)
				}
			case "escaped token":
				lease.Token = "../results"
			case "stale revision":
				lease.Metadata["file.mtimeNs"] = "1"
			}
			var failed atomic.Bool
			err := runWorker(t, c, func(w http.ResponseWriter, r *http.Request, p protocol.Report, stop context.CancelFunc) {
				switch r.URL.Path {
				case protocol.WorkerAPI + "claim":
					if problem == "lost mount" {
						if err := os.Remove(filepath.Join(c.StagingDir, "incoming")); err != nil {
							t.Error(err)
						}
					}
					json.NewEncoder(w).Encode(lease)
				case protocol.WorkerAPI + "fail":
					if (problem == "capacity overflow" || problem == "lost mount") && p.FailureKind != "storage" {
						t.Errorf("expected storage failure, got %q", p.FailureKind)
					}
					if problem == "stale revision" && p.FailureKind != "sourceChanged" {
						t.Errorf("expected source change, got %q", p.FailureKind)
					}
					failed.Store(p.Error != "" && p.Token == lease.Token)
					stop()
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
					stop()
				}
			})
			if err != nil || !failed.Load() {
				t.Fatalf("unsafe lease was not reported: %v", err)
			}
			if problem == "lost mount" {
				assertEmpty(t, c.CacheDir, c.StagingDir)
				return
			}
			assertEmpty(t, c.CacheDir, filepath.Join(c.StagingDir, "incoming"))
		})
	}
}

func TestIncomingCannotAliasResults(t *testing.T) {
	staging := t.TempDir()
	if err := os.Mkdir(filepath.Join(staging, "results"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("results", filepath.Join(staging, "incoming")); err != nil {
		t.Fatal(err)
	}
	if incoming, err := openIncoming(staging, true); err == nil {
		incoming.Close()
		t.Fatal("accepted a symlink into results")
	}
}
