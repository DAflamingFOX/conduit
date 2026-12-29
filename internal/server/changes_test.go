package server

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"fmt"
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
	s := openSite(t, cfg, t.TempDir())
	settings, err := s.app.db.Safety()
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
		report, _ := s.app.db.JobReport(job.ID)
		t.Fatalf("unverified fixture: %+v %+v", job, report)
	}
	return s, job.Artifacts[0], path, before
}

func (s *site) previewChange(action string, id int64) store.Review {
	s.Helper()
	var r store.Review
	if action == "install" {
		var comparison struct{ Handle string }
		base := fmt.Sprintf("/api/replacements/%d", id)
		s.request("POST", base+"/compare", struct{}{}, &comparison, 200)
		s.request("POST", base+"/preview", map[string]any{"handle": comparison.Handle, "attested": true}, &r, 200)
	} else {
		s.request("POST", "/api/changes/preview", map[string]any{"action": action, "artifactIds": []int64{id}}, &r, 200)
	}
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

func TestInstallRequiresAttestedComparison(t *testing.T) {
	s, a, path, before := changeFixture(t)
	for _, ids := range [][]int64{{a.ID}, {a.ID, a.ID + 1}} {
		s.request("POST", "/api/changes/preview", map[string]any{"action": "install", "artifactIds": ids}, nil, 400)
	}
	base := fmt.Sprintf("/api/replacements/%d", a.ID)
	var comparison struct{ Handle string }
	s.request("POST", base+"/compare", struct{}{}, &comparison, 200)
	s.request("POST", base+"/preview", map[string]any{"handle": comparison.Handle}, nil, 400)
	s.request("POST", base+"/preview", map[string]any{"handle": comparison.Handle, "attested": false}, nil, 400)
	body := map[string]any{"handle": comparison.Handle, "attested": true}
	var review store.Review
	s.request("POST", base+"/preview", body, &review, 200)
	s.request("POST", base+"/preview", body, nil, 409)
	if len(review.Items) != 1 || review.Items[0].ArtifactID != a.ID || review.Items[0].Action != "install" {
		t.Fatalf("wrong final confirmation: %+v", review)
	}
	pending, err := s.app.db.PendingChanges()
	checked(t, err)
	got, err := os.ReadFile(path)
	checked(t, err)
	if len(pending) != 0 || !bytes.Equal(got, before) {
		t.Fatal("preview without confirmation reserved or modified the original")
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
	s.request("POST", fmt.Sprintf("/api/replacements/%d/compare", a.ID), struct{}{}, nil, 409)
}

// swapAtCrashBoundary performs the prepared installation exchange and its
// directory sync, but deliberately stops before the journal's exchanged
// write, leaving the durable state a crash at that boundary would produce.
func (s *site) swapAtCrashBoundary(a store.Artifact, item store.ChangeItem) {
	s.Helper()
	checked(s.T, s.app.db.Advance(item, "reserved", ""))
	dir, err := changeParent(s.app.media, item.Path)
	checked(s.T, err)
	defer dir.Close()
	old, err := changeOpen(dir, filepath.Base(item.Path))
	checked(s.T, err)
	defer old.Close()
	next, err := s.app.media.OpenFile(item.RelativeBackup, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	checked(s.T, err)
	defer next.Close()
	checked(s.T, s.app.prepareCandidate(s.Context(), &item, a, old, next))
	checked(s.T, s.app.db.Advance(item, "prepared", ""))
	checked(s.T, s.app.swapChange(s.Context(), item, dir, old, next, false))
}

func fileDigest(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	checked(t, err)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func assertInstalledPair(t *testing.T, livePath, backupPath string, staged, before []byte) {
	t.Helper()
	if got, want := fileDigest(t, livePath), fmt.Sprintf("%x", sha256.Sum256(staged)); got != want {
		t.Fatalf("installed file hash %s, want staged %s", got, want)
	}
	if got, want := fileDigest(t, backupPath), fmt.Sprintf("%x", sha256.Sum256(before)); got != want {
		t.Fatalf("backup file hash %s, want original %s", got, want)
	}
}

func assertCommittedOnce(t *testing.T, db *store.Store, batchID int64) store.ChangeBatch {
	t.Helper()
	got, err := db.Batch(batchID)
	checked(t, err)
	if got.State != "completed" || len(got.Items) != 1 || got.Items[0].Phase != "committed" || got.Items[0].ReservedBytes != 0 {
		t.Fatalf("batch did not converge to one committed item: %+v", got)
	}
	pending, err := db.PendingChanges()
	checked(t, err)
	if len(pending) != 0 {
		t.Fatalf("pending change reservation remained: %+v", pending)
	}
	changes, err := db.Changes(store.ChangeFilter{}, 10, 0)
	checked(t, err)
	if changes.Total != 1 || len(changes.Items) != 1 || changes.Items[0].ID != got.Items[0].ID || changes.Items[0].Phase != "committed" {
		t.Fatalf("unexpected change ledger after recovery: %+v", changes)
	}
	return got
}

func TestRecoveryAfterPhysicalExchange(t *testing.T) {
	s, a, _, before := changeFixture(t)
	staged, err := os.ReadFile(filepath.Join(s.cfg.StagingDir, a.Path))
	checked(t, err)
	if bytes.Equal(staged, before) {
		t.Fatal("fixture did not produce a distinct installation")
	}
	r := s.previewChange("install", a.ID)
	b, err := s.app.confirmChanges(t.Context(), "operator", r.ReviewID, nil)
	checked(t, err)
	item := b.Items[0]
	s.swapAtCrashBoundary(a, item)
	livePath := filepath.Join(s.cfg.MediaDir, item.Path)
	backupPath := filepath.Join(s.cfg.MediaDir, item.RelativeBackup)
	assertInstalledPair(t, livePath, backupPath, staged, before)
	cfg, cache := s.cfg, s.cache
	checked(t, s.close())

	// Two genuine restarts: the first recovers the exchanged pair; the second
	// must observe the committed ledger and leave both files untouched.
	var recoveredLive, recoveredBackup os.FileInfo
	for attempt := 1; attempt <= 2; attempt++ {
		next := openSite(t, cfg, cache)
		got := assertCommittedOnce(t, next.app.db, b.ID)
		if got.Items[0].ID != item.ID || got.Items[0].RelativeBackup != item.RelativeBackup {
			t.Fatalf("recovered item changed identity: %+v", got.Items[0])
		}
		assertInstalledPair(t, livePath, backupPath, staged, before)
		liveInfo, err := os.Stat(livePath)
		checked(t, err)
		backupInfo, err := os.Stat(backupPath)
		checked(t, err)
		if attempt == 1 {
			recoveredLive, recoveredBackup = liveInfo, backupInfo
		} else if !os.SameFile(recoveredLive, liveInfo) || !os.SameFile(recoveredBackup, backupInfo) {
			t.Fatal("second restart exchanged the pair again")
		}
		checked(t, next.close())
	}
}

func TestRecoveryAfterRestartDisabledThenEnabled(t *testing.T) {
	s, a, _, before := changeFixture(t)
	staged, err := os.ReadFile(filepath.Join(s.cfg.StagingDir, a.Path))
	checked(t, err)
	r := s.previewChange("install", a.ID)
	b, err := s.app.confirmChanges(t.Context(), "operator", r.ReviewID, nil)
	checked(t, err)
	item := b.Items[0]
	s.swapAtCrashBoundary(a, item)
	livePath := filepath.Join(s.cfg.MediaDir, item.Path)
	backupPath := filepath.Join(s.cfg.MediaDir, item.RelativeBackup)
	swappedLive, err := os.Stat(livePath)
	checked(t, err)
	swappedBackup, err := os.Stat(backupPath)
	checked(t, err)
	cfg, cache := s.cfg, s.cache
	checked(t, s.close())

	// Restarting with replacement disabled must fence recovery in attention
	// without reversing or committing the physical exchange.
	cfg.EnableReplacement = false
	disabled := openSite(t, cfg, cache)
	got, err := disabled.app.db.Batch(b.ID)
	checked(t, err)
	if got.State != "attention" || len(got.Items) != 1 || got.Items[0].Phase != "attention" {
		t.Fatalf("disabled restart did not fence recovery: %+v", got)
	}
	prior, err := disabled.app.db.PreAttention(item.ID)
	checked(t, err)
	if prior != "prepared" {
		t.Fatalf("pre-attention phase %q, want prepared", prior)
	}
	pending, err := disabled.app.db.PendingChanges()
	checked(t, err)
	if len(pending) != 1 || pending[0].ID != item.ID || pending[0].Phase != "attention" {
		t.Fatalf("attention item missing from pending changes: %+v", pending)
	}
	assertInstalledPair(t, livePath, backupPath, staged, before)
	for _, pair := range []struct {
		info os.FileInfo
		name string
	}{{swappedLive, livePath}, {swappedBackup, backupPath}} {
		current, err := os.Stat(pair.name)
		checked(t, err)
		if !os.SameFile(pair.info, current) || !pair.info.ModTime().Equal(current.ModTime()) {
			t.Fatalf("disabled recovery touched %s: %+v", pair.name, current)
		}
	}
	checked(t, disabled.close())

	// Reopening healthy and enabled recovers the fenced exchange to completion
	// on the same roots without a second exchange.
	cfg.EnableReplacement = true
	healthy := openSite(t, cfg, cache)
	assertCommittedOnce(t, healthy.app.db, b.ID)
	assertInstalledPair(t, livePath, backupPath, staged, before)
	healthyLive, err := os.Stat(livePath)
	checked(t, err)
	healthyBackup, err := os.Stat(backupPath)
	checked(t, err)
	if !os.SameFile(swappedLive, healthyLive) || !os.SameFile(swappedBackup, healthyBackup) {
		t.Fatal("enabled recovery exchanged the pair again")
	}
	checked(t, healthy.close())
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
