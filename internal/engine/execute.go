package engine

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
)

// Execute writes only to an empty per-attempt directory owned by the caller.
func (r Registry) Execute(ctx context.Context, p Plan, source, dir string, meta Metadata, progress func(step string, fraction float64)) error {
	paths := map[string]string{"source": source}
	for i, op := range p {
		if err := ctx.Err(); err != nil {
			return err
		}
		label := op.ID
		t := Task{
			Input: paths[op.Input], Output: filepath.Join(dir, op.Filename()),
			Original: op.Input == "source", Config: op.Config, Metadata: meta,
			Status: func(detail string) {
				label = op.ID + " · " + detail
			},
			Progress: func(f float64) {
				if !math.IsNaN(f) {
					progress(label, (float64(i)+min(1, max(0, f)))/float64(len(p)))
				}
			},
		}
		t.Progress(0)
		if err := r[op.Processor].Run(ctx, t); err != nil {
			return fmt.Errorf("%s: %w", op.ID, err)
		}
		paths[op.ID] = t.Output
		t.Progress(1)
	}
	return ctx.Err()
}

// ValidateOutput checks a published file using the last non-copy transformation.
// An intermediate copy must not let invalid content bypass a format validator.
func (r Registry) ValidateOutput(ctx context.Context, p Plan, op Operation, source, output string, meta Metadata) error {
	if info, err := os.Lstat(output); err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", op.ID)
	}
	for i := len(p) - 1; op.Passthrough && op.Input != "source" && i >= 0; i-- {
		if p[i].ID == op.Input {
			op = p[i]
		}
	}
	// A byte-preserving chain before the transform still permits a full
	// comparison with the source, even when none of those copies was published.
	input := op.Input
	for i := len(p) - 1; input != "source" && i >= 0; i-- {
		if p[i].ID == input && p[i].Passthrough {
			input = p[i].Input
		}
	}
	return r[op.Processor].Validate(ctx, Task{
		Input: source, Output: output, Original: input == "source", Config: op.Config, Metadata: meta,
	})
}
