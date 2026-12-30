package server

import (
	"testing"
	"time"

	"conduit/internal/protocol"
)

func TestUsageTrackerWindowAndCap(t *testing.T) {
	var tracker usageTracker
	now := time.Unix(1000, 0)
	tracker.record("w1", protocol.Usage{CPUPercent: 10, MemoryBytes: 100}, now)
	tracker.record("w2", protocol.Usage{CPUPercent: 20, MemoryBytes: 200}, now.Add(30*time.Second))

	snapshot := tracker.snapshot(now.Add(61 * time.Second))
	if _, ok := snapshot["w1"]; ok {
		t.Fatal("sample older than 60s retained")
	}
	if len(snapshot["w2"]) != 1 || snapshot["w2"][0].CPUPercent != 20 {
		t.Fatalf("fresh sample lost: %+v", snapshot)
	}

	var capped usageTracker
	for i := range 250 {
		capped.record("busy", protocol.Usage{CPUPercent: float64(i), MemoryBytes: int64(i + 1)}, now)
	}
	snapshot = capped.snapshot(now)
	busy := snapshot["busy"]
	if len(busy) != 240 || busy[0].CPUPercent != 10 || busy[len(busy)-1].CPUPercent != 249 {
		t.Fatalf("cap/order: len=%d first=%+v last=%+v", len(busy), busy[0], busy[len(busy)-1])
	}

	// Advancing time prunes stopped workers even without a snapshot call.
	capped.record("later", protocol.Usage{CPUPercent: 1, MemoryBytes: 1}, now.Add(61*time.Second))
	snapshot = capped.snapshot(now.Add(61 * time.Second))
	if _, ok := snapshot["busy"]; ok {
		t.Fatal("expired worker retained")
	}
	if len(snapshot["later"]) != 1 {
		t.Fatalf("later sample missing: %+v", snapshot)
	}
}

func TestWorkerUsageEndpointAndActionRules(t *testing.T) {
	s := newSite(t, false)
	var session protocol.Session
	s.request("POST", "/api/worker/register", protocol.Registration{
		ID: "worker-1", Name: "node", Capabilities: []string{protocol.SafetyCapability},
	}, &session, 200)

	usage := &protocol.Usage{CPUPercent: 12.5, MemoryBytes: 1024}
	s.request("POST", "/api/worker/heartbeat", protocol.Report{Session: session, Usage: usage}, nil, 204)
	var samples map[string][]UsageSample
	s.request("GET", "/api/workers/usage", nil, &samples, 200)
	got := samples["worker-1"]
	if len(got) != 1 || got[0].Time == 0 || got[0].CPUPercent != 12.5 || got[0].MemoryBytes != 1024 {
		t.Fatalf("recorded usage: %+v", samples)
	}

	bad := protocol.Report{Session: session, Token: "not-a-lease", Usage: &protocol.Usage{CPUPercent: 99, MemoryBytes: 99}}
	s.request("POST", "/api/worker/heartbeat", bad, nil, 409)
	s.request("GET", "/api/workers/usage", nil, &samples, 200)
	if len(samples["worker-1"]) != 1 || samples["worker-1"][0].CPUPercent != 12.5 {
		t.Fatalf("invalid lease recorded usage: %+v", samples)
	}
	s.request("POST", "/api/worker/complete", protocol.Report{Session: session, Usage: usage}, nil, 400)
	s.request("POST", "/api/worker/fail", protocol.Report{Session: session, Error: "boom", Usage: usage}, nil, 400)
}
