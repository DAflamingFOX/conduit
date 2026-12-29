package protocol

import (
	"math"
	"testing"

	"conduit/internal/engine"
	"conduit/internal/safefile"
)

func TestCapacityBudget(t *testing.T) {
	const size = 123
	const margin = 64 << 20
	plan := engine.Plan{
		{Step: engine.Step{ID: "sample", Processor: "media.render", Input: "source", Config: engine.Config{"sampleDuration": "1"}}},
		{Step: engine.Step{ID: "copy", Processor: "file.copy", Input: "sample", Publish: true}},
		{Step: engine.Step{ID: "encode", Processor: "encode", Input: "copy", Publish: true}},
		{Step: engine.Step{ID: "second", Processor: "media.render", Input: "source", Config: engine.Config{"sampleDuration": "2"}, Publish: true}},
	}
	cache, stage, err := Budget(plan, size)
	const render = 2*size + margin
	const published = render + (2*render + margin) + render
	if err != nil || cache != published+render+size+margin || stage != published+size+margin {
		t.Fatalf("cache=%d stage=%d err=%v", cache, stage, err)
	}
}

func TestCapacityBudgetOverflow(t *testing.T) {
	copyOp := engine.Operation{Step: engine.Step{ID: "copy", Processor: "file.copy", Input: "source", Publish: true}}
	encode := engine.Operation{Step: engine.Step{ID: "encode", Processor: "encode", Input: "source", Publish: true}}
	if cache, stage, err := Budget(engine.Plan{copyOp}, math.MaxInt64); err != nil || cache != math.MaxInt64 || stage != cache {
		t.Fatalf("exact copy: %d %d %v", cache, stage, err)
	}
	for _, tc := range []struct {
		plan engine.Plan
		size int64
	}{
		{engine.Plan{copyOp}, -1},
		{engine.Plan{encode}, math.MaxInt64},
		{engine.Plan{copyOp, encode}, math.MaxInt64 / 3},
		{engine.Plan{{Step: engine.Step{Input: "missing"}}}, 1},
		{engine.Plan{{Step: engine.Step{Processor: "media.render", Input: "source", Config: engine.Config{"sampleDuration": "1"}}}}, math.MaxInt64 / 3},
	} {
		if _, _, err := Budget(tc.plan, tc.size); err == nil {
			t.Fatalf("unsafe budget accepted: %+v", tc)
		}
	}
}

func TestCapacityFloor(t *testing.T) {
	c := safefile.Capacity{Pool: "disk", Healthy: true, Total: 101, Available: 80}
	if !Fits(c, 64, 15, 0) || Fits(c, 65, 15, 0) || Fits(c, -1, 15, 0) {
		t.Fatal("percentage floor must round up and use available bytes")
	}
	c.Total, c.Available = 5_000_000_000, 1_000_000_001
	if !Fits(c, 1, 15, 1) || Fits(c, 2, 15, 1) || Fits(c, 0, 30, 1) {
		t.Fatal("must preserve the larger floor")
	}
	c.Total, c.Available = math.MaxUint64, math.MaxUint64
	if Fits(c, math.MaxInt64, 90, 0) || !Fits(c, math.MaxInt64, 50, 0) {
		t.Fatal("percentage arithmetic overflow")
	}
	c.Healthy = false
	if Fits(c, 0, 15, 0) {
		t.Fatal("unhealthy storage admitted")
	}
	c.Healthy, c.Pool = true, ""
	if Fits(c, 0, 15, 0) {
		t.Fatal("unidentified pool admitted")
	}
}
