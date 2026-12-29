package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"conduit/internal/engine"
	"conduit/internal/protocol"
)

func reviewArtifacts(t *testing.T, s *Store, f File, workflow int64, evidence FinishEvidence, count int) []ChangeItem {
	t.Helper()
	worker := register(t, s, "review", "h264")
	scan := must(s.BeginScan(f.LibraryID))
	files := make([]File, count)
	for n := range files {
		f.Path = fmt.Sprintf("shows/review-%d.mp4", n)
		ok(t, s.Index(scan, &f))
		files[n] = f
	}
	ok(t, s.FinishScan(scan, nil))
	items := make([]ChangeItem, count)
	for n, file := range files {
		job := must(s.Enqueue(file.ID, workflow))
		report := protocol.Report{Session: worker, Token: must(s.Claim(worker, ample())).Token}
		ok(t, s.Finish(report, []Artifact{{Step: "convert", Path: file.Path, Size: 17, Replaceable: true}}, evidence))
		id := must(s.JobReport(job)).Artifacts[0].ID
		item := must(s.PreviewChange("install", id))
		if item.Blocked != "" {
			t.Fatal(item.Blocked)
		}
		item.OldIdentity, item.NewIdentity, item.NewRevision, item.MetadataJSON = "old", "new", "v2", "{}"
		items[n] = item
	}
	return items
}

func TestChangeReviewActorExpiryAndEvidence(t *testing.T) {
	s, file, w := fixture(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	e := verifiedEvidence()
	check := e.Checks["convert"]
	check.Decision = "review"
	check.Report = []engine.Finding{{Kind: "streams", Status: "warning", Reason: "Reviewed track removal"},
		{Kind: "streams", Status: "pass", Data: json.RawMessage(`{"tracks":[{"index":4,"action":"copy"},{"index":7,"action":"drop"}]}`)}}
	e.Checks["convert"] = check
	items := reviewArtifacts(t, s, file, w.ID, e, 2)
	if !slices.Equal(items[0].Removed, []int{7}) || len(items[0].Warnings) != 1 {
		t.Fatalf("missing removal evidence: %+v", items[0])
	}
	if _, err := s.SaveReview("", items); err == nil {
		t.Fatal("anonymous review accepted")
	}
	v := must(s.SaveReview("owner", items))
	acks := []int64{items[0].ArtifactID, items[1].ArtifactID}
	start := func(actor string, ids []int64) error {
		_, err := s.StartBatch(actor, v.ReviewID, ids, ample().Stage)
		return err
	}
	if start("other", acks) == nil || start("owner", acks[:1]) == nil || start("owner", []int64{acks[0], acks[0]}) == nil {
		t.Fatal("accepted wrong actor or incomplete acknowledgements")
	}
	now = now.Add(10 * time.Minute)
	if !errors.Is(start("owner", acks), ErrConflict) {
		t.Fatal("accepted expired review")
	}
	v = must(s.SaveReview("owner", items))
	must(s.db.Exec(`UPDATE artifact_checks SET report_json=json_set(report_json,'$.findings[1].reason','changed') WHERE artifact_id=?`, acks[1]))
	if !errors.Is(start("owner", acks), ErrConflict) || len(must(s.PendingChanges())) != 0 {
		t.Fatal("stale evidence left partial reservations")
	}
	items[1].ReportHash = must(s.PreviewChange("install", acks[1])).ReportHash
	v = must(s.SaveReview("owner", items))
	ok(t, start("owner", acks))
	pending := must(s.PendingChanges())
	ok(t, s.RecheckChange(pending[0]))
	ok(t, s.EndBatch(pending[0].BatchID, true))
	if !errors.Is(start("owner", acks), ErrConflict) || !errors.Is(s.RecheckChange(pending[0]), ErrConflict) {
		t.Fatal("replayed review or stale reservation accepted")
	}
}

func TestChangeRollingLimitAndReservedCapacity(t *testing.T) {
	s, file, w := fixture(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	items := reviewArtifacts(t, s, file, w.ID, verifiedEvidence(), 2)
	policy := must(s.Safety())
	policy.DailyReplacements = 1
	ok(t, s.SetSafety(policy))
	media := ample().Stage
	both := must(s.SaveReview("operator", items))
	if _, err := s.StartBatch("operator", both.ReviewID, nil, media); !errors.Is(err, ErrConflict) {
		t.Fatal("batch exceeded daily cap")
	}
	first := must(s.SaveReview("operator", items[:1]))
	second := must(s.SaveReview("operator", items[1:]))
	b := must(s.StartBatch("operator", first.ReviewID, nil, media))
	if _, err := s.StartBatch("operator", second.ReviewID, nil, media); !errors.Is(err, ErrConflict) {
		t.Fatal("outstanding reservation ignored")
	}
	policy.DailyReplacements = 2
	ok(t, s.SetSafety(policy))
	small := media
	small.Total, small.Available = 100, 48 // 15 floor + 17 reserved leaves 16
	if _, err := s.StartBatch("operator", second.ReviewID, nil, small); !errors.Is(err, ErrConflict) {
		t.Fatal("capacity reservation ignored")
	}
	i := b.Items[0]
	for _, phase := range []string{"reserved", "prepared", "exchanged", "verified"} {
		ok(t, s.Advance(i, phase, ""))
	}
	ok(t, s.CommitChange(i, ChangeCommit{File: &File{ID: i.FileID, Revision: i.NewRevision, Size: i.AfterBytes, Metadata: engine.Metadata{}}}))
	policy.DailyReplacements = 1
	ok(t, s.SetSafety(policy))
	now = now.Add(24*time.Hour - time.Millisecond)
	second = must(s.SaveReview("operator", items[1:]))
	if _, err := s.StartBatch("operator", second.ReviewID, nil, media); !errors.Is(err, ErrConflict) {
		t.Fatal("install left rolling window too early")
	}
	now = now.Add(time.Millisecond)
	must(s.StartBatch("operator", second.ReviewID, nil, media))
	if must(s.PreviewChange("purge", i.ArtifactID)).Blocked == "" {
		t.Fatal("purge bypassed retention")
	}
	original := policy.BackupDays
	policy.BackupDays = 1
	ok(t, s.SetSafety(policy))
	if must(s.PreviewChange("purge", i.ArtifactID)).Blocked == "" {
		t.Fatal("new policy shortened original retention")
	}
	now = now.Add(time.Duration(original-1) * 24 * time.Hour)
	purge := must(s.PreviewChange("purge", i.ArtifactID))
	if purge.Blocked != "" || purge.NewHash != i.OldHash || purge.OldIdentity != i.NewIdentity {
		t.Fatalf("wrong purge lineage at expiry: %+v", purge)
	}
	v := must(s.SaveReview("system:purge", []ChangeItem{purge}))
	if _, err := s.StartBatch("system:purge", v.ReviewID, []int64{i.ArtifactID}, media); !errors.Is(err, ErrConflict) {
		t.Fatal("automatic purge accepted without opt-in")
	}
}
