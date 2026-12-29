package server

import (
	"bytes"
	"database/sql"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"conduit/internal/engine"
	"conduit/internal/store"
	"golang.org/x/sys/unix"
)

func changeFixture(t *testing.T) (*site, store.Artifact, string, []byte) {
	t.Helper()
	cfg := markedConfig(t)
	cfg.EnableReplacement = true
	app, err := New(t.Context(), cfg)
	checked(t, err)
	srv := httptest.NewServer(app)
	t.Cleanup(func() { srv.Close(); checked(t, app.Close()) })
	s := &site{T: t, app: app, url: srv.URL, cfg: cfg, cache: t.TempDir()}
	settings, err := app.db.Safety()
	checked(t, err)
	settings.CacheFloorGB = 0
	s.request("PUT", "/api/safety", settings, nil, 200)
	path := filepath.Join(cfg.MediaDir, "input.mkv")
	out, err := exec.CommandContext(t.Context(), "ffmpeg", "-nostdin", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x96:rate=12:duration=2", "-f", "lavfi", "-i", "sine=duration=2", "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "pcm_s16le", "-ac", "6", "-metadata:s:a:0", "language=eng", path).CombinedOutput()
	if err != nil {
		t.Fatalf("fixture: %v %s", err, out)
	}
	checked(t, os.Chmod(path, 0640))
	// Linux POSIX ACL v2: owner rw, named uid 65534 r, group r, mask r, other none.
	acl := []byte{2, 0, 0, 0, 1, 0, 6, 0, 255, 255, 255, 255, 2, 0, 4, 0, 254, 255, 0, 0, 4, 0, 4, 0, 255, 255, 255, 255, 16, 0, 4, 0, 255, 255, 255, 255, 32, 0, 0, 0, 255, 255, 255, 255}
	checked(t, unix.Setxattr(path, "system.posix_acl_access", acl, 0))
	checked(t, unix.Setxattr(path, "user.test", []byte("kept"), 0))
	before, err := os.ReadFile(path)
	checked(t, err)
	s.library(engine.Workflow{Name: "Stereo", Automatic: true, Steps: []engine.Step{{ID: "mux", Processor: "media.render", Input: "source", Publish: true, Config: engine.Config{"stereoMix": "true"}}}})
	s.startWorker()
	job := s.waitState(func(v store.State) bool { return len(v.Recent) > 0 }).Recent[0]
	if job.Status != "succeeded" || len(job.Artifacts) != 1 || !job.Artifacts[0].Replaceable {
		report, _ := app.db.JobReport(job.ID)
		t.Fatalf("unverified fixture: %+v %+v", job, report)
	}
	return s, job.Artifacts[0], path, before
}

func (s *site) previewChange(action string, id int64) store.Review {
	s.Helper()
	var r store.Review
	s.request("POST", "/api/changes/preview", map[string]any{"action": action, "artifactIds": []int64{id}}, &r, 200)
	if len(r.Items) != 1 || r.ReviewID == "" {
		s.Fatalf("invalid preview %+v", r)
	}
	return r
}
func (s *site) applyChange(r store.Review) store.ChangeItem {
	s.Helper()
	item := r.Items[0]
	if item.Blocked != "" {
		s.Fatalf("blocked: %+v", item)
	}
	acks := []int64{}
	if len(item.Warnings)+len(item.Removed) > 0 {
		acks = append(acks, item.ArtifactID)
	}
	body := map[string]any{"reviewId": r.ReviewID, "acknowledgedArtifactIds": acks}
	var result struct{ ID int64 }
	s.request("POST", "/api/changes", body, &result, 200)
	s.request("POST", "/api/changes", body, nil, 409)
	deadline := time.Now().Add(15 * time.Second)
	for {
		var batch store.ChangeBatch
		s.request("GET", fmt.Sprintf("/api/changes/%d", result.ID), nil, &batch, 200)
		if batch.State != "running" || time.Now().After(deadline) {
			if len(batch.Items) != 1 || batch.Items[0].Phase != "committed" {
				s.Fatalf("failed batch: %+v", batch)
			}
			return batch.Items[0]
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestChangeInstallAndRestore(t *testing.T) {
	s, a, path, before := changeFixture(t)
	info, err := os.Stat(path)
	checked(t, err)
	staged, err := os.ReadFile(filepath.Join(s.cfg.StagingDir, a.Path))
	checked(t, err)
	r := s.previewChange("install", a.ID)
	if _, err := s.app.confirmChanges(t.Context(), "different", r.ReviewID, nil); err == nil {
		t.Fatal("review crossed actors")
	}
	install := s.applyChange(r)
	check := func(name string, want []byte) {
		t.Helper()
		got, err := os.ReadFile(name)
		checked(t, err)
		if !bytes.Equal(got, want) {
			t.Fatal("file bytes changed unexpectedly")
		}
		st, err := os.Stat(name)
		checked(t, err)
		if n, err := unix.Getxattr(name, "system.posix_acl_access", nil); err != nil || n != 44 {
			t.Fatalf("missing ACL: %d %v", n, err)
		}
		var attr [8]byte
		n, err := unix.Getxattr(name, "user.test", attr[:])
		checked(t, err)
		if st.Mode() != info.Mode() || st.ModTime() != info.ModTime() || string(attr[:n]) != "kept" {
			t.Fatal("lost file metadata")
		}
	}
	backup := filepath.Join(s.cfg.MediaDir, install.RelativeBackup)
	check(path, staged)
	check(backup, before)
	if v := s.scan(); len(v.Jobs) > 0 || v.Stats.Succeeded != 1 {
		t.Fatal("managed revision triggered processing")
	}
	if r := s.previewChange("purge", a.ID); r.Items[0].Blocked == "" {
		t.Fatal("early purge allowed")
	}
	s.applyChange(s.previewChange("restore", a.ID))
	check(path, before)
	check(backup, staged)
	if v := s.scan(); len(v.Jobs) > 0 || v.Stats.Succeeded != 1 {
		t.Fatal("restored source triggered processing")
	}
	if r := s.previewChange("install", a.ID); r.Items[0].Blocked == "" {
		t.Fatal("consumed result re-exposed")
	}
}

func TestRecoveryAfterPhysicalExchange(t *testing.T) {
	s, a, name, before := changeFixture(t)
	r := s.previewChange("install", a.ID)
	b, err := s.app.confirmChanges(t.Context(), "operator", r.ReviewID, nil)
	checked(t, err)
	item := b.Items[0]
	checked(t, s.app.db.Advance(item, "reserved", ""))
	func() {
		dir, err := changeParent(s.app.media, item.Path)
		checked(t, err)
		defer dir.Close()
		old, err := changeOpen(dir, filepath.Base(name))
		checked(t, err)
		defer old.Close()
		next, err := s.app.media.OpenFile(item.RelativeBackup, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
		checked(t, err)
		defer next.Close()
		checked(t, s.app.prepareCandidate(t.Context(), &item, a, old, next))
		checked(t, s.app.db.Advance(item, "prepared", ""))
		checked(t, s.app.swapChange(t.Context(), item, dir, old, next, false))
	}()
	// Simulate a restart between renameat2 and the exchanged journal write.
	checked(t, s.app.reconcileChanges(0))
	checked(t, s.app.reconcileChanges(0))
	got, err := s.app.db.Batch(b.ID)
	checked(t, err)
	if got.State != "completed" || got.Items[0].Phase != "committed" {
		t.Fatalf("recovery did not commit once: %+v", got)
	}
	backup, err := os.ReadFile(filepath.Join(s.cfg.MediaDir, item.RelativeBackup))
	checked(t, err)
	if !bytes.Equal(backup, before) {
		t.Fatal("lost original during recovery")
	}
}

func TestPurgeDisposableBackupOnly(t *testing.T) {
	s, a, name, _ := changeFixture(t)
	install := s.applyChange(s.previewChange("install", a.ID))
	backup := filepath.Join(s.cfg.MediaDir, install.RelativeBackup)
	live, err := os.ReadFile(name)
	checked(t, err)
	// Age only this disposable record. Store's fake-clock test exercises the exact boundary.
	db, err := sql.Open("sqlite3", filepath.Join(s.cfg.ConfigDir, "conduit.db"))
	checked(t, err)
	_, err = db.Exec(`UPDATE file_changes SET finished=1,backup_expires=2 WHERE id=?`, install.ID)
	checked(t, err)
	checked(t, db.Close())
	checked(t, s.app.purgeDue())
	if _, err := os.Stat(backup); err != nil {
		t.Fatal("default-off retention removed a backup")
	}
	policy, err := s.app.db.Safety()
	checked(t, err)
	policy.AutoPurgeBackups = true
	s.request("PUT", "/api/safety", policy, nil, 200)
	checked(t, s.app.purgeDue())
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Fatal("expired verified backup retained")
	}
	current, err := os.ReadFile(name)
	checked(t, err)
	if !bytes.Equal(live, current) {
		t.Fatal("purge modified live bytes")
	}
	if r := s.previewChange("restore", a.ID); r.Items[0].Blocked == "" {
		t.Fatal("purged original offered for restore")
	}
}

func TestChangeRetireAndSubstitution(t *testing.T) {
	s, a, path, before := changeFixture(t)
	r := s.previewChange("install", a.ID)
	old, err := os.Stat(path)
	checked(t, err)
	mutated := bytes.Clone(before)
	mutated[len(mutated)-1] ^= 1
	checked(t, os.WriteFile(path, mutated, 0600))
	checked(t, os.Chtimes(path, old.ModTime(), old.ModTime()))
	s.request("POST", "/api/changes", map[string]any{"reviewId": r.ReviewID, "acknowledgedArtifactIds": []int{}}, nil, 409)
	s.applyChange(s.previewChange("retire", a.ID))
	if _, err := os.Stat(filepath.Join(s.cfg.StagingDir, a.Path)); !os.IsNotExist(err) {
		t.Fatal("staged output not retired")
	}
	got, err := os.ReadFile(path)
	checked(t, err)
	if !bytes.Equal(got, mutated) {
		t.Fatal("retirement modified media")
	}
}
