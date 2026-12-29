package store

import (
	"errors"
	"math"
	"testing"
	"time"

	"conduit/internal/engine"
)

func TestInstallBudgetAdvisory(t *testing.T) {
	s, file, w := fixture(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	items := reviewArtifacts(t, s, file, w.ID, verifiedEvidence(), 2)
	media := ample().Stage
	policy := must(s.Safety())
	policy.DailyReplacements = 1
	policy.FreePercent = 15
	ok(t, s.SetSafety(policy))

	const (
		limitMsg     = "operation conflicts with current state: rolling 24-hour installation limit"
		reserveMsg   = "operation conflicts with current state: invalid media reservation"
		capacityMsg  = "operation conflicts with current state: insufficient media capacity"
		itemReserved = int64(17)
	)
	if items[0].ReservedBytes != itemReserved || items[1].ReservedBytes != itemReserved {
		t.Fatalf("unexpected fixture reservation: %+v", items)
	}

	budget := must(s.InstallBudget(media))
	ok(t, budget.Check(itemReserved))
	for _, size := range []int64{0, -1} {
		if err := budget.Check(size); !errors.Is(err, ErrConflict) || err.Error() != reserveMsg {
			t.Fatalf("size %d: %v", size, err)
		}
	}

	// The percentage floor is ceil(100*15/100)=15. Available 32 leaves
	// exactly 17 after the floor; 31 is one byte short.
	small := media
	small.Total, small.Available = 100, 31
	if err := must(s.InstallBudget(small)).Check(itemReserved); !errors.Is(err, ErrConflict) || err.Error() != capacityMsg {
		t.Fatalf("small capacity: %v", err)
	}
	small.Available = 32
	ok(t, must(s.InstallBudget(small)).Check(itemReserved))

	review := must(s.SaveInstallReview("operator", items[0], must(s.ReviewDigest(items[0].ArtifactID)), media))
	batch := must(s.StartBatch("operator", review.ReviewID, nil, media))
	budget = must(s.InstallBudget(media))
	if err := budget.Check(itemReserved); !errors.Is(err, ErrConflict) || err.Error() != limitMsg {
		t.Fatalf("rolling limit ignored reservation: %v", err)
	}

	// Advisory snapshots read current policy and reservations; they do not
	// cache authority across requests.
	policy.DailyReplacements = 2
	ok(t, s.SetSafety(policy))
	if budget.Check(itemReserved) == nil {
		t.Fatal("stale snapshot unexpectedly changed")
	}
	budget = must(s.InstallBudget(media))
	ok(t, budget.Check(itemReserved))
	if err := budget.Check(math.MaxInt64); !errors.Is(err, ErrConflict) || err.Error() != reserveMsg {
		t.Fatalf("overflow reservation: %v", err)
	}
	small.Available = 48 // floor 15 leaves 33; 17 reserved leaves 16
	if err := must(s.InstallBudget(small)).Check(itemReserved); !errors.Is(err, ErrConflict) || err.Error() != capacityMsg {
		t.Fatalf("reserved capacity: %v", err)
	}
	small.Available = 49 // 34 available after floor fits reserved + candidate
	ok(t, must(s.InstallBudget(small)).Check(itemReserved))

	ok(t, s.EndBatch(batch.ID, true))
	ok(t, must(s.InstallBudget(media)).Check(itemReserved))

	// Once committed, the rolling window excludes records at the exact
	// 24-hour boundary; the shared query must agree with transactional checks.
	policy.DailyReplacements = 1
	ok(t, s.SetSafety(policy))
	review = must(s.SaveInstallReview("operator", items[0], must(s.ReviewDigest(items[0].ArtifactID)), media))
	batch = must(s.StartBatch("operator", review.ReviewID, nil, media))
	item := batch.Items[0]
	for _, phase := range []string{"reserved", "prepared", "exchanged", "verified"} {
		ok(t, s.Advance(item, phase, ""))
	}
	ok(t, s.CommitChange(item, ChangeCommit{File: &File{ID: item.FileID, Revision: item.NewRevision, Size: item.AfterBytes, Metadata: engine.Metadata{}}}))
	if err := must(s.InstallBudget(media)).Check(itemReserved); err == nil || err.Error() != limitMsg {
		t.Fatalf("committed install outside rolling limit: %v", err)
	}
	now = now.Add(24*time.Hour - time.Millisecond)
	if err := must(s.InstallBudget(media)).Check(itemReserved); err == nil || err.Error() != limitMsg {
		t.Fatalf("left rolling window early: %v", err)
	}
	now = now.Add(time.Millisecond)
	ok(t, must(s.InstallBudget(media)).Check(itemReserved))
}
