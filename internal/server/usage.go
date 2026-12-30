package server

import (
	"sync"
	"time"

	"conduit/internal/protocol"
)

const (
	usageWindow    = 60 * time.Second
	usagePerWorker = 240
)

type UsageSample struct {
	Time        int64   `json:"time"`
	CPUPercent  float64 `json:"cpuPercent"`
	MemoryBytes int64   `json:"memoryBytes"`
}

type usageTracker struct {
	mu      sync.Mutex
	samples map[string][]UsageSample
}

func (t *usageTracker) pruneLocked(cutoff int64) {
	for id, list := range t.samples {
		kept := list[:0]
		for _, sample := range list {
			if sample.Time >= cutoff {
				kept = append(kept, sample)
			}
		}
		if len(kept) == 0 {
			delete(t.samples, id)
			continue
		}
		t.samples[id] = kept
	}
}

func (t *usageTracker) record(id string, usage protocol.Usage, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.samples == nil {
		t.samples = make(map[string][]UsageSample)
	}
	cutoff := now.Add(-usageWindow).UnixMilli()
	t.pruneLocked(cutoff)
	sample := UsageSample{Time: now.UnixMilli(), CPUPercent: usage.CPUPercent, MemoryBytes: usage.MemoryBytes}
	list := append(t.samples[id], sample)
	if len(list) > usagePerWorker {
		list = append([]UsageSample(nil), list[len(list)-usagePerWorker:]...)
	}
	t.samples[id] = list
}

func (t *usageTracker) snapshot(now time.Time) map[string][]UsageSample {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pruneLocked(now.Add(-usageWindow).UnixMilli())
	out := make(map[string][]UsageSample, len(t.samples))
	for id, list := range t.samples {
		out[id] = append([]UsageSample(nil), list...)
	}
	return out
}
