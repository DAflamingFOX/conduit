package worker

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"conduit/internal/engine"
	"conduit/internal/protocol"
)

func TestReportWorkerPeakAndIsolation(t *testing.T) {
	a := attempt{memory: filepath.Join(t.TempDir(), "memory.current")}
	a.sampleMemory()
	if a.terminalReport().PeakMemoryBytes != nil {
		t.Fatal("missing cgroup reported as a known peak")
	}
	sample := func(value string) {
		if err := os.WriteFile(a.memory, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		a.sampleMemory()
	}
	sample("524288\n")
	sample("unavailable")
	sample("4096")
	data := json.RawMessage(`{"codec":"copy","sample":false}`)
	a.record(engine.Finding{Step: "render", Kind: "plan", Status: "pass", Reason: "Resolved video policy", Data: data})
	clear(data)
	if heartbeat := a.snapshot(); heartbeat.Telemetry != nil || heartbeat.PeakMemoryBytes != nil {
		t.Fatal("terminal evidence leaked into heartbeat")
	}
	r := a.terminalReport()
	sample("1048576")
	if err := protocol.ValidateReport(r); err != nil || r.PeakMemoryBytes == nil || *r.PeakMemoryBytes != 524288 || len(r.Telemetry) != 1 || r.Telemetry[0].Kind != "plan" {
		t.Fatalf("corrupt terminal snapshot: %+v, %v", r, err)
	}
}
