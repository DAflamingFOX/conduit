package store

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"conduit/internal/protocol"
)

func TestBreakerWorkerExpiryAndFencing(t *testing.T) {
	s, f, w := fixture(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	id := must(s.Enqueue(f.ID, w.ID))
	worker := register(t, s, "worker", "h264")
	for _, kind := range []string{"processor", "sourceChanged", "processor"} {
		l := must(s.Claim(worker, ample()))
		if l == nil {
			t.Fatal("stale reports or changed source counted toward worker limit")
		}
		r := protocol.Report{Session: worker, Token: l.Token, Error: "out of memory", FailureKind: kind}
		ok(t, s.Finish(r, nil, FinishEvidence{}))
		if err := s.Finish(r, nil, FinishEvidence{}); !errors.Is(err, ErrLease) {
			t.Fatalf("duplicate report: %v", err)
		}
		ok(t, s.Retry(id))
	}
	if must(s.Claim(worker, ample())) == nil {
		t.Fatal("worker held early")
	}
	now = now.Add(leaseTTL)
	if must(s.Expire()) != 1 || must(s.Expire()) != 0 {
		t.Fatal("expiry was not fenced")
	}
	if must(s.Claim(worker, ample())) != nil {
		t.Fatal("expired lease did not trip worker")
	}
	other := register(t, s, "other", "h264")
	if l := must(s.Claim(other, ample())); l == nil || l.JobID != id {
		t.Fatal("worker trip blocked unrelated workers")
	}
}

func TestBreakerImmediateWorkerHold(t *testing.T) {
	for _, kind := range []string{"oom", "storage"} {
		t.Run(kind, func(t *testing.T) {
			s, f, w := fixture(t)
			id := must(s.Enqueue(f.ID, w.ID))
			worker := register(t, s, "worker", "h264")
			r := protocol.Report{Session: worker, Token: must(s.Claim(worker, ample())).Token, Error: "failed", FailureKind: kind}
			ok(t, s.Finish(r, nil, FinishEvidence{}))
			ok(t, s.Retry(id))
			worker = must(s.Register(must(s.Workers())[0].Registration, worker.Generation))
			if must(s.Claim(worker, ample())) != nil {
				t.Fatal("healthy claim or registration cleared latched hold")
			}
		})
	}
}

func TestBreakerWorkflowVersion(t *testing.T) {
	s, f, w := fixture(t)
	id := must(s.Enqueue(f.ID, w.ID))
	worker := register(t, s, "worker", "h264")
	for range 3 {
		r := protocol.Report{Session: worker, Token: must(s.Claim(worker, ample())).Token, Error: "rejected"}
		ok(t, s.Finish(r, nil, FinishEvidence{FailureKind: "validation"}))
		ok(t, s.Retry(id))
	}
	w.Name = "Revised"
	must(s.SaveWorkflow(w))
	next := must(s.Enqueue(f.ID, w.ID))
	if l := must(s.Claim(worker, ample())); l == nil || l.JobID != next {
		t.Fatal("validation hold must skip only the rejected version")
	}
}

func TestBreakerRollingValidationRate(t *testing.T) {
	s, f, w := fixture(t)
	worker := register(t, s, "worker", "h264")
	scan := must(s.BeginScan(f.LibraryID))
	var files []File
	for i := range 21 {
		f.Path = fmt.Sprintf("shows/%d.mp4", i)
		ok(t, s.Index(scan, &f))
		files = append(files, f)
	}
	ok(t, s.FinishScan(scan, nil))
	for i, file := range files {
		must(s.Enqueue(file.ID, w.ID))
		l := must(s.Claim(worker, ample()))
		if i == 20 {
			if l != nil {
				t.Fatal("six of twenty rejections failed to trip at 30 percent")
			}
			return
		}
		if l == nil {
			t.Fatalf("version held before twenty decisions: %d", i)
		}
		r := protocol.Report{Session: worker, Token: l.Token}
		if i < 18 && i%3 == 0 {
			r.Error = "rejected"
			ok(t, s.Finish(r, nil, FinishEvidence{FailureKind: "validation"}))
		} else {
			ok(t, s.Finish(r, []Artifact{{Step: "convert", Path: file.Path, Size: 32}}, verifiedEvidence()))
		}
	}
}
