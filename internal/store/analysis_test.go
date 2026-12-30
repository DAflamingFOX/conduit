package store

import (
	"errors"
	"fmt"
	"testing"

	"conduit/internal/engine"
)

func analysisResult(id int64, f File) AnalysisItem {
	return AnalysisItem{AnalysisID: id, FileID: f.ID, Revision: f.Revision, Category: "tracks",
		Details: AnalysisDetails{Correctable: true, Operations: []byte(`[{"id":"convert"}]`)}}
}

func TestAnalysisCapacity(t *testing.T) {
	s, f, w := fixture(t)
	id := must(s.BeginAnalysis(f.LibraryID, w.ID, w.Version))
	item := analysisResult(id, f)
	cache, stage := int64(1<<34), int64(0)
	item.Details.CacheBudgetBytes, item.Details.StageBudgetBytes = &cache, &stage
	ok(t, s.RecordAnalysis(item))
	page := must(s.AnalysisItems(id, "", "", "", 10, 0))
	for _, got := range []AnalysisItem{page.Items[0], must(s.AnalysisItem(id, f.ID))} {
		d := got.Details
		if d.CacheBudgetBytes == nil || *d.CacheBudgetBytes != cache || d.StageBudgetBytes == nil || *d.StageBudgetBytes != stage {
			t.Fatalf("missing or incorrect capacity: %+v", d)
		}
	}
}

func TestAnalysisScanAndVersionFences(t *testing.T) {
	s, f, w := fixture(t)
	other := must(s.AddLibrary("Other", "other", nil))
	start := func() (int64, error) { return s.BeginAnalysis(other.ID, w.ID, w.Version) }
	blocked := func() {
		t.Helper()
		if _, err := start(); !errors.Is(err, ErrConflict) {
			t.Fatalf("unexpected admission: %v", err)
		}
	}
	blocked()
	scan := must(s.BeginScan(other.ID))
	blocked()
	ok(t, s.FinishScan(scan, errors.New("disconnected")))
	blocked()
	ok(t, s.FinishScan(must(s.BeginScan(other.ID)), nil))
	id := must(start())
	blocked()
	ok(t, s.FinishAnalysis(id, "completed", ""))
	if a := must(s.Analysis(id)); a.Status != "completed" || a.Processed != 0 || a.Total != 0 || a.Bytes != 0 || !a.Current {
		t.Fatalf("empty analysis: %+v", a)
	}
	w.LibraryID = f.LibraryID
	w = must(s.SaveWorkflow(w))
	blocked()
	if must(s.Analysis(id)).Current {
		t.Fatal("superseded version still current")
	}
	id = must(s.BeginAnalysis(f.LibraryID, w.ID, w.Version))
	result := analysisResult(id, f)
	scan = must(s.BeginScan(f.LibraryID))
	if err := s.RecordAnalysis(result); !errors.Is(err, ErrConflict) {
		t.Fatalf("rescan did not fence writes: %v", err)
	}
	ok(t, s.Index(scan, &f))
	ok(t, s.FinishScan(scan, nil))
	if err := s.RecordAnalysis(result); !errors.Is(err, ErrConflict) {
		t.Fatalf("adopted new generation: %v", err)
	}
	ok(t, s.FinishAnalysis(id, "failed", "stale"))
	id = must(s.BeginAnalysis(f.LibraryID, w.ID, w.Version))
	ok(t, s.FinishAnalysis(id, "cancelled", ""))
	if err := s.RecordAnalysis(analysisResult(id, f)); !errors.Is(err, ErrConflict) {
		t.Fatalf("cancelled run accepted late result: %v", err)
	}
}

func TestAnalysisPartialRestart(t *testing.T) {
	s, f, w := fixture(t)
	scan := must(s.BeginScan(f.LibraryID))
	for n := range 51 {
		f.Path = fmt.Sprintf("shows/%02d.mp4", n)
		ok(t, s.Index(scan, &f))
	}
	ok(t, s.FinishScan(scan, nil))
	id := must(s.BeginAnalysis(f.LibraryID, w.ID, w.Version))
	first := must(s.AnalysisFiles(id, 0))
	if len(first) != 50 {
		t.Fatalf("first page: %d files", len(first))
	}
	if last := must(s.AnalysisFiles(id, first[49].ID)); len(last) != 1 || last[0].ID != f.ID {
		t.Fatalf("last page: %+v", last)
	}
	ok(t, s.RecordAnalysis(analysisResult(id, first[0])))
	if err := s.FinishAnalysis(id, "completed", ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("completed incomplete report: %v", err)
	}
	var seq int
	var name, path string
	ok(t, s.db.QueryRow(`PRAGMA database_list`).Scan(&seq, &name, &path))
	ok(t, s.Close())
	reopened := must(Open(path, s.registry))
	defer reopened.Close()
	a := must(reopened.Analyses(1, 0)).Items[0]
	if a.Status != "interrupted" || a.Finished == 0 || a.Processed != 1 || a.Total != 51 || a.Totals["tracks"] != 1 || a.Bytes != 51*f.Size {
		t.Fatalf("partial report lost: %+v", a)
	}
	item := must(reopened.AnalysisItem(id, first[0].ID))
	item.Metadata = f.Metadata
	if _, err := reopened.QueueAnalysis(id, []AnalysisItem{item}); !errors.Is(err, ErrConflict) {
		t.Fatalf("queued interrupted analysis: %v", err)
	}
	must(reopened.BeginAnalysis(f.LibraryID, w.ID, w.Version))
}

func TestAnalysisAtomicReviewQueue(t *testing.T) {
	s, f, w := fixture(t)
	scan := must(s.BeginScan(f.LibraryID))
	ok(t, s.Index(scan, &f))
	g := f
	g.Path = "shows/other.mp4"
	ok(t, s.Index(scan, &g))
	ok(t, s.FinishScan(scan, nil))
	id := must(s.BeginAnalysis(f.LibraryID, w.ID, w.Version))
	flagged := analysisResult(id, f)
	flagged.Details.NeedsReview = true
	ok(t, s.RecordAnalysis(flagged))
	ok(t, s.RecordAnalysis(analysisResult(id, g)))
	ok(t, s.FinishAnalysis(id, "completed", ""))
	if page := must(s.AnalysisItems(id, "tracks", "needsReview", "INPUT", 10, 0)); page.Total != 1 || page.Items[0].FileID != f.ID {
		t.Fatalf("filtered report: %+v", page)
	}
	get := func(file File) AnalysisItem {
		item := must(s.AnalysisItem(id, file.ID))
		item.Metadata = file.Metadata
		return item
	}
	first, second := get(g), get(f)
	reject := func(item AnalysisItem) {
		t.Helper()
		if _, err := s.QueueAnalysis(id, []AnalysisItem{first, item}); !errors.Is(err, ErrConflict) || must(s.State()).Stats.Queued != 0 {
			t.Fatalf("expected atomic queue rejection: %v", err)
		}
	}
	reject(second)
	review := second
	review.Reviewed = true
	ok(t, s.EditAnalysis(second, review))
	corrected := review
	corrected.Overrides.KeepIndices = []int{3}
	corrected.Details.Operations = []byte(`[{"id":"convert","keep":3}]`)
	ok(t, s.EditAnalysis(review, corrected))
	if err := s.EditAnalysis(review, review); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale edit succeeded: %v", err)
	}
	reject(review)
	before := get(f)
	if before.Reviewed {
		t.Fatal("correction preserved old review")
	}
	corrected.Excluded = true
	ok(t, s.EditAnalysis(before, corrected))
	reject(get(f))
	corrected.Excluded = false
	ok(t, s.EditAnalysis(get(f), corrected))
	corrected.Metadata = engine.Metadata{"media.reviewKeep": "[3]"}
	ids := must(s.QueueAnalysis(id, []AnalysisItem{first, corrected}))
	jobs := must(s.State()).Jobs
	if len(jobs) != 2 || jobs[0].FileID != g.ID || jobs[1].FileID != f.ID || get(f).JobID != ids[1] || get(f).Details.Duplicate {
		t.Fatalf("batch order or linkage: %+v", jobs)
	}
	var keep string
	ok(t, s.db.QueryRow(`SELECT json_extract(metadata,'$."media.reviewKeep"') FROM jobs WHERE id=?`, ids[1]).Scan(&keep))
	if keep != "[3]" {
		t.Fatalf("job lost review: %s", keep)
	}
	if err := s.EditAnalysis(corrected, before); !errors.Is(err, ErrConflict) {
		t.Fatalf("queued row editable: %v", err)
	}
	id = must(s.BeginAnalysis(f.LibraryID, w.ID, w.Version))
	ok(t, s.RecordAnalysis(analysisResult(id, f)))
	ok(t, s.RecordAnalysis(analysisResult(id, g)))
	ok(t, s.FinishAnalysis(id, "completed", ""))
	if duplicate := get(f); !duplicate.Details.Duplicate || duplicate.JobID != ids[1] || must(s.Analysis(id)).Totals["duplicate"] != 2 {
		t.Fatalf("duplicate not linked: %+v", duplicate)
	}
	w = must(s.SaveWorkflow(w))
	id = must(s.BeginAnalysis(f.LibraryID, w.ID, w.Version))
	if get(f).Details.Duplicate {
		t.Fatal("different workflow version marked duplicate")
	}
}
