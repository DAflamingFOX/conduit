package protocol

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"conduit/internal/engine"
)

func TestReportTrialLimit(t *testing.T) {
	first := engine.Finding{Step: "video", Kind: "trial", Status: "warning", Reason: "retry", Data: json.RawMessage(`{"trial":1,"maxTrials":2,"codec":"libx264","preset":"fast","crf":20,"depth":8,"gop":0,"elapsedMs":251,"sourceBytes":100,"outputBytes":120}`)}
	last := first
	last.Status, last.Reason = "pass", "accepted"
	last.Data = json.RawMessage(`{"trial":2,"maxTrials":2,"codec":"libx264","preset":"fast","crf":22,"depth":8,"gop":0,"elapsedMs":257,"sourceBytes":100,"outputBytes":85}`)
	other := first
	other.Step = "video2"
	r := Report{Telemetry: []engine.Finding{first, other, last}}
	if err := ValidateReport(r); err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{{`"trial":2`, `"trial":1`}, {`"maxTrials":2`, `"maxTrials":3`}, {`"maxTrials":2`, `"maxTrials":7`}, {`"gop":0`, `"gop":1,"gop":0`}, {`"crf":22`, `"crf":null`}, {`"depth":8`, `"depth":9`}, {`"fast"`, `"/secret"`}, {`"outputBytes":85`, `"outputBytes":85,"path":"/secret"`}} {
		r.Telemetry[2].Data = json.RawMessage(strings.Replace(string(last.Data), change[0], change[1], 1))
		if ValidateReport(r) == nil {
			t.Errorf("accepted %s", change[1])
		}
	}
	var telemetry Telemetry
	telemetry.Add(first)
	telemetry.Add(last)
	telemetry.Add(last)
	if f := telemetry.Findings(); len(f) != 3 || f[2].Reason != truncated {
		t.Fatalf("trial overflow not marked: %+v", f)
	}
}

func TestReportQualityAndSize(t *testing.T) {
	f := engine.Finding{Step: "video", Kind: "quality", Status: "pass", Reason: "met", Data: json.RawMessage(`{"frames":1,"meanSSIM":0.98,"worstSSIM":0.98,"p01SSIM":0.98,"sceneSSIM":0.98,"scenes":[{"start":0,"end":0.1,"frames":1,"meanSSIM":0.98}]}`)}
	var telemetry Telemetry
	var oversized Report
	for range 3000 {
		telemetry.Add(f)
		oversized.Telemetry = append(oversized.Telemetry, f)
	}
	r := Report{Telemetry: telemetry.Findings()}
	data, err := json.Marshal(r.Telemetry)
	if err != nil || len(data) > telemetryLimit || len(data) < telemetryLimit-1024 || r.Telemetry[len(r.Telemetry)-1].Reason != truncated || ValidateReport(r) != nil {
		t.Fatalf("bad truncated report: %d bytes, %v", len(data), err)
	}
	bad := f
	bad.Data = json.RawMessage(strings.Replace(string(f.Data), `"end":0.1`, `"end":1e999`, 1))
	for _, invalid := range []Report{oversized, {Progress: math.NaN()}, {FailureKind: "validation", Error: "bad"}, {PeakMemoryBytes: new(int64)}, {Telemetry: []engine.Finding{bad}}, {Telemetry: []engine.Finding{{Step: "video", Kind: "integrity", Status: "pass"}}}} {
		if ValidateReport(invalid) == nil {
			t.Error("accepted invalid worker report")
		}
	}
}
