package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"conduit/internal/engine"
	"conduit/internal/protocol"
)

func verifiedEvidence() FinishEvidence {
	server := []engine.Finding{{Step: "convert", Kind: "decode", Status: "pass"}}
	return FinishEvidence{Server: server, Checks: map[string]ArtifactCheck{"convert": {
		SourceSHA256: strings.Repeat("a", 64), OutputSHA256: strings.Repeat("b", 64), Decision: "verified", Report: server,
	}}}
}

func TestReportRetryRestartAndTerminalFencing(t *testing.T) {
	s, f, w := fixture(t)
	id := must(s.Enqueue(f.ID, w.ID))
	worker := register(t, s, "worker", "h264")
	peak := int64(12345)
	r := protocol.Report{Session: worker, Token: must(s.Claim(worker, ample())).Token, Error: "rejected /private/path", PeakMemoryBytes: &peak,
		Telemetry: []engine.Finding{{Step: "convert", Kind: "trial", Status: "pass", Data: json.RawMessage(`{"bytes":33}`)}}}
	x := must(s.Execution(r))
	must(s.db.Exec(`INSERT INTO rejections(attempt_id,relative_dir,created,bytes,state) VALUES(?,?,?,33,'moved')`, x.AttemptID, "private", s.millis()))
	ok(t, s.Finish(r, nil, FinishEvidence{FailureKind: "validation", Server: []engine.Finding{{Step: "convert", Kind: "decode", Status: "fail"}}}))
	ok(t, s.Retry(id))
	second := protocol.Report{Session: worker, Token: must(s.Claim(worker, ample())).Token}
	out := []Artifact{{Step: "convert", Path: "/private/result", Size: 42, Replaceable: true}}
	if err := s.Finish(r, out, verifiedEvidence()); !errors.Is(err, ErrLease) {
		t.Fatalf("accepted stale report: %v", err)
	}
	must(s.db.Exec(`INSERT INTO rejections(attempt_id,relative_dir,created,bytes,state) VALUES(?,?,?,42,'publishing')`, must(s.Execution(second)).AttemptID, "result", s.millis()))
	ok(t, s.Finish(second, out, verifiedEvidence()))
	var seq int
	var name, path string
	ok(t, s.db.QueryRow(`PRAGMA database_list`).Scan(&seq, &name, &path))
	ok(t, s.Close())
	reopened := must(Open(path, s.registry))
	defer reopened.Close()
	report := must(reopened.JobReport(id))
	if len(report.Attempts) != 2 || len(report.Artifacts) != 1 || report.Artifacts[0].Decision != "verified" || report.Artifacts[0].Size != 42 {
		t.Fatalf("missing result: %+v", report)
	}
	first, last := report.Attempts[0], report.Attempts[1]
	if !first.Available || first.FailureKind != "validation" || first.RejectionState != "retained" || first.PeakMemoryBytes == nil || *first.PeakMemoryBytes != peak ||
		first.Worker[0].Status != "pass" || first.Server[0].Status != "fail" || last.RejectionState != "" || last.PeakMemoryBytes != nil || last.Server[0].Status != "pass" {
		t.Fatalf("mixed evidence: %+v", report)
	}
	for _, secret := range []string{r.Token, second.Token, worker.Session, "/private"} {
		if strings.Contains(encode(report), secret) {
			t.Fatal("report leaked execution details")
		}
	}
}

func TestReportOverflowAndUnavailable(t *testing.T) {
	s, f, w := fixture(t)
	id := must(s.Enqueue(f.ID, w.ID))
	worker := register(t, s, "worker", "h264")
	r := protocol.Report{Session: worker, Token: must(s.Claim(worker, ample())).Token}
	e := verifiedEvidence()
	e.Checks["convert"].Report[0].Reason = strings.Repeat("x", maxOutputReport)
	ok(t, s.Finish(r, []Artifact{{Step: "convert", Path: "out", Replaceable: true}}, e))
	artifact := must(s.JobReport(id)).Artifacts[0]
	if artifact.Decision != "ineligible" || artifact.Report[0].Status != "warning" || len(encode(artifact.Report)) > maxOutputReport {
		t.Fatal("oversized evidence permitted")
	}
	if item := must(s.PreviewChange("install", artifact.ID)); item.Blocked == "" {
		t.Fatal("oversized report permitted installation")
	}
	must(s.db.Exec(`DELETE FROM attempt_reports; DELETE FROM artifact_checks`))
	legacy := must(s.JobReport(id))
	if legacy.Attempts[0].Available || legacy.Artifacts[0].Decision != "unavailable" {
		t.Fatalf("legacy output retroactively checked: %+v", legacy)
	}
}

func TestReportAnalysisEstimateCoverage(t *testing.T) {
	s, f, w := fixture(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	worker := register(t, s, "worker", "h264")
	scan := must(s.BeginScan(f.LibraryID))
	var files []File
	for i := range 7 {
		f.Path = fmt.Sprintf("shows/%d.mp4", i)
		f.Size = 100
		f.Metadata = engine.Metadata{"file.ext": ".mp4", "file.size": "100", "media.videoCodec": "h264", "media.dynamicRange": "SDR", "media.height": "720", "media.duration": "2"}
		if i == 5 {
			f.Metadata["media.height"] = "721"
		}
		if i == 6 {
			delete(f.Metadata, "media.duration")
		}
		ok(t, s.Index(scan, &f))
		files = append(files, f)
	}
	ok(t, s.FinishScan(scan, nil))
	id := must(s.BeginAnalysis(f.LibraryID, w.ID, w.Version))
	for _, file := range files {
		ok(t, s.RecordAnalysis(analysisResult(id, file)))
	}
	ok(t, s.FinishAnalysis(id, "completed", ""))
	for i, size := range []int64{20, 1, 120, 200} {
		must(s.Enqueue(files[i].ID, w.ID))
		r := protocol.Report{Session: worker, Token: must(s.Claim(worker, ample())).Token}
		now = now.Add(time.Duration(i+1) * time.Second)
		e := verifiedEvidence()
		e.Sampled = i == 1
		ok(t, s.Finish(r, []Artifact{{Step: "convert", Path: files[i].Path, Size: size}}, e))
		if i == 2 {
			if est := must(s.Analysis(id)).Estimate; est.ElapsedMS != nil || est.SavingsBytes != nil || est.Covered != 0 {
				t.Fatalf("sample counted as full: %+v", est)
			}
		}
	}
	est := must(s.Analysis(id)).Estimate
	if est.Covered != 1 || est.ElapsedMS == nil || *est.ElapsedMS != 3000 || est.SavingsBytes == nil || *est.SavingsBytes != -20 {
		t.Fatalf("wrong median or tier: %s", encode(est))
	}
}
