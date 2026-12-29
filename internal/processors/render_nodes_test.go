package processors

import (
	"errors"
	"slices"
	"testing"

	"conduit/internal/engine"
)

func TestGraphRejoin(t *testing.T) {
	r := New()
	w := engine.Workflow{Name: "Delivery", Steps: []engine.Step{
		{ID: "audio", Processor: "media.stereo", Config: engine.Config{"stereoMix": "true", "mixCodec": "libopus"}},
		{ID: "large", Processor: "flow.branch", When: []engine.Condition{{Field: "media.width", Op: "gte", Value: "500"}}, Then: []engine.Step{
			{ID: "encode", Processor: "media.video", Config: engine.Config{"videoProfiles": sampleProfile}},
			{ID: "small", Processor: "flow.branch", When: []engine.Condition{{Field: "file.size", Op: "lte", Value: "1000"}}, Then: []engine.Step{
				{ID: "reset", Processor: "media.stereo"},
			}},
		}, Else: []engine.Step{{ID: "poster", Processor: "media.thumbnail", Input: "source", Publish: true}}},
		{ID: "archive", Processor: "media.render", Input: "source", Publish: true},
	}}
	if err := r.ValidateWorkflow(w); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		width, size string
		video, mix  bool
	}{{"500", "1000", true, false}, {"501", "1001", true, true}, {"499", "900", false, true}, {"", "0", false, true}} {
		plan, err := r.Plan(w, 1, engine.Metadata{"media.width": tc.width, "file.size": tc.size})
		if err != nil {
			t.Fatal(err)
		}
		mux := plan[len(plan)-1]
		if mux.ID != "archive" || (len(plan) == 1) != tc.video || slices.Contains(mux.Requires, "encoder:libsvtav1") != tc.video || slices.Contains(mux.Requires, "encoder:libopus") != tc.mix || !slices.Contains(plan[0].Requires, "flow.graph") {
			t.Fatalf("wrong route %+v: %v", tc, plan)
		}
	}
	if w.Steps[2].Config != nil {
		t.Fatal("planning mutated versioned workflow")
	}
	w.Steps = w.Steps[:2]
	if _, err := r.Plan(w, 1, engine.Metadata{"media.width": "900"}); !errors.Is(err, engine.ErrNotApplicable) {
		t.Fatalf("queued empty branch: %v", err)
	}
}

func TestGraphRejectsInvalidPaths(t *testing.T) {
	r := New()
	for _, bad := range []engine.Step{
		{ID: "adaptive", Processor: "media.adaptive", Config: engine.Config{"adaptive": "true"}},
		{ID: "wrong", Processor: "media.guard", Config: engine.Config{"stereoMix": "true"}},
		{ID: "bad", Processor: "media.sample", Config: engine.Config{"sampleDuration": "4000"}},
		{ID: "bad", Processor: "media.video", Publish: true},
		{ID: "branch", Processor: "file.copy", Input: "source"},
		{ID: "wrongInput", Processor: "file.copy", Input: "hidden"},
	} {
		w := engine.Workflow{Name: "Invalid route", Steps: []engine.Step{
			{ID: "branch", Processor: "flow.branch", When: []engine.Condition{{Field: "file.name", Op: "exists"}}, Then: []engine.Step{{ID: "hidden", Processor: "file.copy", Input: "source"}}, Else: []engine.Step{bad}},
			{ID: "publish", Processor: "media.render", Input: "source", Publish: true},
		}}
		if err := r.ValidateWorkflow(w); err == nil {
			t.Fatalf("accepted invalid branch %+v", bad)
		}
	}
}
