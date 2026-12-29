package store

import (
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
		ev := evidence
		if ev.Frames == nil {
			ev = addReviewEvidence(t, evidence)
		}
		ok(t, s.Finish(report, []Artifact{{Step: "convert", Path: file.Path, Size: 17, Replaceable: true}}, ev))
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

func installReview(s *Store, actor string, item ChangeItem) Review {
	return must(s.SaveInstallReview(actor, item, must(s.ReviewDigest(item.ArtifactID)), ample().Stage))
}

func TestInstallRejectsGenericLegacyAndBulkReviews(t *testing.T) {
	s, file, w := fixture(t)
	items := reviewArtifacts(t, s, file, w.ID, verifiedEvidence(), 2)
	for _, group := range [][]ChangeItem{items[:1], items} {
		if _, err := s.SaveReview("owner", group); !errors.Is(err, ErrInvalid) {
			t.Fatalf("generic install review: %v", err)
		}
	}
	if _, err := s.SaveInstallReview("owner", items[0], items[0].OldHash, ample().Stage); !errors.Is(err, ErrConflict) {
		t.Fatalf("wrong evidence digest: %v", err)
	}
	first := installReview(s, "owner", items[0])
	second := installReview(s, "owner", items[1])
	// Even with current report hashes, unmarked legacy reviews and marked
	// multi-file payloads must fail at reservation, not just in the handler.
	must(s.db.Exec(`UPDATE reviews SET compared=0 WHERE id=?`, first.ReviewID))
	must(s.db.Exec(`UPDATE reviews SET items_json=? WHERE id=?`, encode([]ChangeItem{first.Items[0], second.Items[0]}), second.ReviewID))
	for _, v := range []Review{first, second} {
		if _, err := s.StartBatch("owner", v.ReviewID, nil, ample().Stage); !errors.Is(err, ErrConflict) {
			t.Fatalf("invalid install review accepted: %v", err)
		}
	}
	if len(must(s.PendingChanges())) != 0 {
		t.Fatal("invalid reviews reserved changes")
	}
}

func TestChangeReviewActorExpiryAndEvidence(t *testing.T) {
	s, file, w := fixture(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	e := verifiedEvidence()
	check := e.Checks["convert"]
	check.Decision = "review"
	check.Report = []engine.Finding{{Kind: "streams", Status: "warning", Reason: "Reviewed track removal"}}
	e.Checks["convert"] = check
	e = withReviewFramesTracks(e, &FramePages{}, true,
		`{"index":7,"kind":"audio","action":"drop","reason":"Audio outside selection","before":{"index":7,"codec":"aac"}}`)
	item := reviewArtifacts(t, s, file, w.ID, e, 1)[0]
	if !slices.Equal(item.Removed, []int{7}) || len(item.Warnings) != 1 {
		t.Fatalf("missing removal evidence: %+v", item)
	}
	if _, err := s.SaveInstallReview("", item, must(s.ReviewDigest(item.ArtifactID)), ample().Stage); err == nil {
		t.Fatal("anonymous review accepted")
	}
	v := installReview(s, "owner", item)
	acks := []int64{item.ArtifactID}
	start := func(actor string, ids []int64) error {
		_, err := s.StartBatch(actor, v.ReviewID, ids, ample().Stage)
		return err
	}
	if start("other", acks) == nil || start("owner", nil) == nil || start("owner", []int64{acks[0], acks[0]}) == nil {
		t.Fatal("accepted wrong actor or incomplete acknowledgements")
	}
	now = now.Add(10 * time.Minute)
	if !errors.Is(start("owner", acks), ErrConflict) {
		t.Fatal("accepted expired review")
	}
	v = installReview(s, "owner", item)
	var original string
	ok(t, s.db.QueryRow(`SELECT report_json FROM artifact_checks WHERE artifact_id=?`, item.ArtifactID).Scan(&original))
	must(s.db.Exec(`UPDATE artifact_checks SET report_json=json_set(report_json,'$.findings[1].reason','changed') WHERE artifact_id=?`, item.ArtifactID))
	if !errors.Is(start("owner", acks), ErrConflict) || len(must(s.PendingChanges())) != 0 {
		t.Fatal("stale evidence left partial reservations")
	}
	must(s.db.Exec(`UPDATE artifact_checks SET report_json=? WHERE artifact_id=?`, original, item.ArtifactID))
	v = installReview(s, "owner", item)
	ok(t, start("owner", acks))
	pending := must(s.PendingChanges())
	ok(t, s.RecheckChange(pending[0]))
	must(s.db.Exec(`UPDATE artifact_checks SET report_json=json_set(report_json,'$.findings[1].reason','changed') WHERE artifact_id=?`, item.ArtifactID))
	if !errors.Is(s.RecheckChange(pending[0]), ErrConflict) {
		t.Fatal("accepted evidence changed after reservation")
	}
	must(s.db.Exec(`UPDATE artifact_checks SET report_json=? WHERE artifact_id=?`, original, item.ArtifactID))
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
	first := installReview(s, "operator", items[0])
	second := installReview(s, "operator", items[1])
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
	now = now.Add(24*time.Hour - time.Millisecond)
	second = installReview(s, "operator", items[1])
	policy.DailyReplacements = 1
	ok(t, s.SetSafety(policy))
	if _, err := s.SaveInstallReview("operator", items[1], must(s.ReviewDigest(items[1].ArtifactID)), media); !errors.Is(err, ErrConflict) {
		t.Fatal("review issued over daily limit")
	}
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
