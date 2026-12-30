package store

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"conduit/internal/engine"
	"conduit/internal/protocol"
)

func TestFilteredHistoryStatuses(t *testing.T) {
	s := must(Open(filepath.Join(t.TempDir(), "jobs.db"), engine.Registry{"encode": codec{}}))
	t.Cleanup(func() { s.Close() })
	l := must(s.AddLibrary("Shows", "shows", nil))
	scan := must(s.BeginScan(l.ID))
	var files []File
	for i := range 3 {
		f := File{LibraryID: l.ID, Path: fmt.Sprintf("shows/input%d.mp4", i), Size: 32, Revision: "v1", Metadata: engine.Metadata{"file.ext": ".mp4"}}
		ok(t, s.Index(scan, &f))
		files = append(files, f)
	}
	ok(t, s.FinishScan(scan, nil))
	w := must(s.SaveWorkflow(engine.Workflow{Name: "First", Automatic: true, Steps: []engine.Step{{ID: "convert", Input: "source", Processor: "encode", Config: engine.Config{"encoder": "h264"}, Publish: true}}}))

	succeeded := must(s.Enqueue(files[0].ID, w.ID))
	failed := must(s.Enqueue(files[1].ID, w.ID))
	cancelled := must(s.Enqueue(files[2].ID, w.ID))

	worker := register(t, s, "worker", "h264")
	for i, want := range []struct {
		id     int64
		failed bool
	}{{succeeded, false}, {failed, true}} {
		l := must(s.Claim(worker, ample()))
		if l == nil || l.JobID != want.id {
			t.Fatalf("claim %d: %+v", i, l)
		}
		if want.failed {
			ok(t, s.Finish(protocol.Report{Session: worker, Token: l.Token, Error: "boom"}, nil, FinishEvidence{}))
		} else {
			ok(t, s.Finish(protocol.Report{Session: worker, Token: l.Token}, []Artifact{{Step: "convert", Path: "out", Size: 8, Replaceable: true}}, verifiedEvidence()))
		}
	}
	ok(t, s.Cancel(cancelled))

	check := func(statuses ...string) []int64 {
		t.Helper()
		page := must(s.FilteredHistory("", 50, 0, ChangeFilter{Statuses: statuses}))
		ids := make([]int64, 0, len(page.Items))
		for _, item := range page.Items {
			ids = append(ids, item.ID)
		}
		slices.Sort(ids)
		if page.Total != len(ids) || len(page.Items) != len(ids) {
			t.Fatalf("statuses %v: total %d items %d", statuses, page.Total, len(ids))
		}
		return ids
	}
	if got := check("succeeded"); !slices.Equal(got, []int64{succeeded}) {
		t.Fatalf("succeeded: %v", got)
	}
	if got := check("failed"); !slices.Equal(got, []int64{failed}) {
		t.Fatalf("failed: %v", got)
	}
	if got := check("cancelled"); !slices.Equal(got, []int64{cancelled}) {
		t.Fatalf("cancelled: %v", got)
	}
	if got := check("failed", "cancelled"); !slices.Equal(got, []int64{failed, cancelled}) {
		t.Fatalf("failed+cancelled: %v", got)
	}
	if got := check(); len(got) != 3 {
		t.Fatalf("unfiltered: %v", got)
	}
}
