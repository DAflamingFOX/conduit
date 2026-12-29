package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

type transform struct{ passthrough bool }

func (p transform) Describe(_ Config, ext string) (Spec, error) {
	if p.passthrough {
		return Spec{Extension: ext, Passthrough: true}, nil
	}
	return Spec{Extension: ".out", Requires: []string{"text"}}, nil
}

func (p transform) Run(_ context.Context, t Task) error {
	b, err := os.ReadFile(t.Input)
	if err != nil {
		return err
	}
	if !p.passthrough {
		b = append(b, t.Config["suffix"]...)
	}
	t.Progress(.5)
	return os.WriteFile(t.Output, b, 0600)
}

func (p transform) Validate(_ context.Context, t Task) error {
	t.Find("integrity", "pass", "Checking transformed content", nil)
	if p.passthrough {
		return nil
	}
	b, err := os.ReadFile(t.Output)
	if err != nil {
		return err
	}
	if string(b) != "hello!" {
		return errors.New("invalid transformed file")
	}
	return nil
}

func TestBranchingAndValidation(t *testing.T) {
	reg := Registry{"append": transform{}, "copy": transform{true}}
	w := Workflow{Name: "Text", LibraryID: 4, Rules: []Condition{{"file.size", "gt", "4"}, {"file.ext", "eq", ".txt"}}, Steps: []Step{
		{ID: "prep", Input: "source", Processor: "append", Config: Config{"suffix": "!"}, When: []Condition{{"text.lang", "exists", ""}}},
		{ID: "result", Input: "prep", Processor: "copy", Publish: true},
		{ID: "original", Input: "source", Processor: "copy", Publish: true},
	}}
	if err := reg.ValidateWorkflow(w); err != nil {
		t.Fatal(err)
	}
	m := Metadata{"file.ext": ".txt", "file.size": "5"}
	if _, err := reg.Plan(w, 3, m); !errors.Is(err, ErrNotApplicable) {
		t.Fatal(err)
	}
	plan, err := reg.Plan(w, 4, m)
	if err != nil || len(plan) != 1 || plan[0].ID != "original" || !plan.Compatible([]string{"copy"}) {
		t.Fatalf("skipped branch: %v %v", plan, err)
	}
	m["text.lang"] = "en"
	plan, err = reg.Plan(w, 4, m)
	if err != nil || plan.Compatible([]string{"copy", "append"}) || !plan.Compatible([]string{"append", "text", "copy"}) {
		t.Fatalf("requirements: %v %v", plan, err)
	}
	tmp := t.TempDir()
	source := filepath.Join(tmp, "in.txt")
	if err := os.WriteFile(source, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	var progress []float64
	if err := reg.Execute(t.Context(), plan, source, tmp, m, func(_ string, f float64) { progress = append(progress, f) }, nil); err != nil {
		t.Fatal(err)
	}
	if !slices.IsSorted(progress) || progress[0] != 0 || progress[len(progress)-1] != 1 {
		t.Fatalf("progress: %v", progress)
	}
	for path, want := range map[string]string{"in.txt": "hello", "original.txt": "hello", "result.out": "hello!"} {
		if b, err := os.ReadFile(filepath.Join(tmp, path)); err != nil || string(b) != want {
			t.Errorf("%s: %s, %v", path, b, err)
		}
	}
	out := filepath.Join(tmp, "result.out")
	var findings []Finding
	if err := reg.ValidateOutput(t.Context(), plan, plan[1], source, out, m, func(f Finding) { findings = append(findings, f) }); err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Step != plan[1].ID {
		t.Fatalf("lost published step during passthrough resolution: %+v", findings)
	}
	if err := os.WriteFile(out, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := reg.ValidateOutput(t.Context(), plan, plan[1], source, out, m, nil); err == nil {
		t.Fatal("copy bypassed original transform validator")
	}
}

func TestRejectUnsafeOrInvalidWorkflow(t *testing.T) {
	reg := Registry{"copy": transform{true}}
	a := Step{ID: "result", Input: "source", Processor: "copy", Publish: true}
	for _, change := range []func(*Step){
		func(s *Step) { s.Input = "future" }, func(s *Step) { s.ID = "../escape" }, func(s *Step) { s.ID = "source" },
		func(s *Step) { s.Publish = false }, func(s *Step) { s.Processor = "shell" },
		func(s *Step) { s.When = []Condition{{"file.size", "lt", "NaN"}} },
	} {
		s := a
		change(&s)
		if err := reg.ValidateWorkflow(Workflow{Name: "invalid", Steps: []Step{s}}); err == nil {
			t.Fatalf("accepted %+v", s)
		}
	}
}
