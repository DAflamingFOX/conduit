package store

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

func ledgerFixture(t *testing.T) (*Store, File, ChangeItem) {
	t.Helper()
	s, f, w := fixture(t)
	job := must(s.Enqueue(f.ID, w.ID))
	must(s.db.Exec(`UPDATE jobs SET status='succeeded',finished=? WHERE id=?`, s.millis(), job))
	artifact := must(must(s.db.Exec(`INSERT INTO artifacts(job_id,step,path,size,replaceable) VALUES(?,'convert','out',20,1)`, job)).LastInsertId())
	i := ChangeItem{Action: "install", ArtifactID: artifact, FileID: f.ID, WorkflowID: w.ID, Version: w.Version,
		Path: f.Path, OldRevision: f.Revision, NewRevision: "v2", OldHash: strings.Repeat("a", 64), NewHash: strings.Repeat("b", 64),
		OldIdentity: "original", NewIdentity: "result", ReservedBytes: 20, Created: s.millis()}
	i.BatchID = must(must(s.db.Exec(`INSERT INTO change_batches(actor,action,created) VALUES('operator','install',?)`, i.Created)).LastInsertId())
	ok(t, s.write(func(tx *sql.Tx) error { return reserveChange(tx, &i) }))
	return s, f, i
}

func TestChangeInterruptedReservation(t *testing.T) {
	s, _, i := ledgerFixture(t)
	ok(t, s.Advance(i, "reserved", ""))
	ok(t, s.EndBatch(i.BatchID, true))
	if p := must(s.PendingChanges()); len(p) != 1 || p[0].RelativeBackup != "shows/.conduit-swap-1" {
		t.Fatalf("possible scratch lost on restart: %+v", p)
	}
	ok(t, s.Advance(i, "attention", "mount unavailable"))
	ok(t, s.Advance(i, "attention", "still unavailable"))
	if must(s.PreAttention(i.ID)) != "reserved" {
		t.Fatal("repeat recovery lost the original phase")
	}
	ok(t, s.Advance(i, "failed", "original intact"))
	if !errors.Is(s.Advance(i, "attention", ""), ErrConflict) || len(must(s.PendingChanges())) != 0 {
		t.Fatal("a stale recovery reopened a terminal entry")
	}
}

func TestChangeUnstartedSkipped(t *testing.T) {
	s, _, i := ledgerFixture(t)
	ok(t, s.EndBatch(i.BatchID, true))
	b := must(s.Batch(i.BatchID))
	if b.State != "failed" || b.Items[0].Phase != "skipped" || b.Items[0].ReservedBytes != 0 || len(must(s.PendingChanges())) != 0 {
		t.Fatalf("unstarted reservation survived restart: %+v", b)
	}
}

func TestPurgePolicyCannotShortenOriginalExpiry(t *testing.T) {
	s, f, i := ledgerFixture(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	for _, phase := range []string{"reserved", "prepared", "exchanged", "verified"} {
		ok(t, s.Advance(i, phase, ""))
	}
	if err := s.CommitChange(i, ChangeCommit{File: &f}); !errors.Is(err, ErrConflict) || must(s.Batch(i.BatchID)).Items[0].Phase != "verified" {
		t.Fatal("invalid index update did not roll back journal")
	}
	f.Revision, f.Size = i.NewRevision, 20
	ok(t, s.CommitChange(i, ChangeCommit{File: &f}))
	if !errors.Is(s.CommitChange(i, ChangeCommit{File: &f}), ErrConflict) {
		t.Fatal("replayed commit")
	}
	policy := must(s.Safety())
	now = now.Add(time.Duration(policy.BackupDays) * 24 * time.Hour)
	if len(must(s.DuePurges())) != 0 {
		t.Fatal("purge ran without opt-in")
	}
	policy.AutoPurgeBackups = true
	policy.BackupDays = 1
	ok(t, s.SetSafety(policy))
	now = now.Add(-time.Millisecond)
	if len(must(s.DuePurges())) != 0 {
		t.Fatal("policy shortened original expiry")
	}
	now = now.Add(time.Millisecond)
	if ids := must(s.DuePurges()); len(ids) != 1 || ids[0] != i.ArtifactID {
		t.Fatalf("expected eligibility at expiry: %v", ids)
	}
	policy.BackupDays = 90
	ok(t, s.SetSafety(policy))
	if len(must(s.DuePurges())) != 0 {
		t.Fatal("ignored extended retention")
	}
}
