package processors

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"conduit/internal/engine"
)

func put(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestFileIntegrity(t *testing.T) {
	for _, name := range []string{"file.copy", "file.gzip"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			p := New()[name]
			task := engine.Task{Input: filepath.Join(dir, "source"), Output: filepath.Join(dir, "output"), Original: true}
			data := bytes.Repeat([]byte("file"), blockSize)
			put(t, task.Input, data)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			task.Progress = func(float64) { cancel() }
			if err := p.Run(ctx, task); !errors.Is(err, context.Canceled) {
				t.Fatalf("cancelled run returned %v", err)
			}
			if _, err := os.Stat(task.Output); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("cancelled run left an output")
			}
			task.Progress = nil
			if err := p.Run(t.Context(), task); err != nil {
				t.Fatal(err)
			}
			if err := p.Validate(t.Context(), task); err != nil {
				t.Fatal(err)
			}
			data[len(data)-1]++
			put(t, task.Input, data)
			if err := p.Validate(t.Context(), task); err == nil {
				t.Fatal("accepted different content of the same size")
			}
			if name == "file.gzip" {
				task.Original = false
				member, err := os.ReadFile(task.Output)
				if err != nil {
					t.Fatal(err)
				}
				put(t, task.Output, append(member, member...))
				if err := p.Validate(t.Context(), task); err == nil {
					t.Fatal("accepted concatenated gzip members")
				}
				put(t, task.Output, member[:len(member)-1])
				if err := p.Validate(t.Context(), task); err == nil {
					t.Fatal("accepted a truncated gzip trailer")
				}
			}
		})
	}
}

func TestGzipAfterPrivateCopyMustMatchSource(t *testing.T) {
	registry := New()
	plan, err := registry.Plan(engine.Workflow{Steps: []engine.Step{
		{ID: "mirror", Input: "source", Processor: "file.copy"},
		{ID: "archive", Input: "mirror", Processor: "file.gzip", Publish: true},
	}}, 0, engine.Metadata{})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	source, other, result := filepath.Join(dir, "source"), filepath.Join(dir, "other"), filepath.Join(dir, "archive.gz")
	put(t, source, []byte("expected"))
	put(t, other, []byte("tampered"))
	if err := registry["file.gzip"].Run(t.Context(), engine.Task{Input: other, Output: result}); err != nil {
		t.Fatal(err)
	}
	if err := registry.ValidateOutput(t.Context(), plan, plan[1], source, result, nil, nil); err == nil {
		t.Fatal("valid gzip of unrelated content accepted through a copy step")
	}
}

func TestNeverOverwrite(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source")
	out := filepath.Join(dir, "link")
	put(t, source, []byte("keep this"))
	if err := os.Symlink(source, out); err != nil {
		t.Fatal(err)
	}
	for _, dest := range []string{source, out} {
		if err := New()["file.copy"].Run(t.Context(), engine.Task{Input: source, Output: dest}); !errors.Is(err, os.ErrExist) {
			t.Errorf("expected exclusive creation, got %v", err)
		}
	}
	if b, err := os.ReadFile(source); err != nil || string(b) != "keep this" {
		t.Fatalf("source changed: %q (%v)", b, err)
	}
}

func truncate(t *testing.T, path string, count int64) {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, st.Size()-count); err != nil {
		t.Fatal(err)
	}
}
