package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"

	"conduit/internal/safefile"
)

type Finding struct {
	Step   string          `json:"step"`
	Kind   string          `json:"kind"`
	Status string          `json:"status"`
	Reason string          `json:"reason,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}

type Recorder func(Finding)

func (record Recorder) forStep(id string) Recorder {
	if record == nil {
		return nil
	}
	return func(f Finding) {
		f.Step = id
		record(f)
	}
}

func (t Task) Find(kind, status, reason string, data any) {
	if t.Record == nil {
		return
	}
	f := Finding{Kind: kind, Status: status, Reason: reason}
	if data != nil {
		raw, err := json.Marshal(data)
		if err != nil {
			f.Status, f.Reason = "fail", "Invalid measurement"
		} else {
			f.Data = raw
		}
	}
	t.Record(f)
}

// Execute writes only to an empty per-attempt directory owned by the caller.
func (r Registry) Execute(ctx context.Context, p Plan, source, dir string, meta Metadata, progress func(step string, fraction float64), record Recorder) error {
	paths := map[string]string{"source": source}
	for i, op := range p {
		if err := ctx.Err(); err != nil {
			return err
		}
		label := op.ID
		t := Task{
			Record: record.forStep(op.ID),
			Input:  paths[op.Input], Output: filepath.Join(dir, op.Filename()),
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
func (r Registry) ValidateOutput(ctx context.Context, p Plan, op Operation, source, output string, meta Metadata, record Recorder) error {
	if info, err := os.Lstat(output); err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", op.ID)
	}
	return r.validateOutput(ctx, p, op, source, output, meta, record)
}

// ValidatePinnedOutput rechecks a full-length render without resolving either
// file by name again. Descriptor paths are symlinks, not upload filenames.
func (r Registry) ValidatePinnedOutput(ctx context.Context, p Plan, op Operation, source, output *os.File, meta Metadata, record Recorder) error {
	return r.validateOutput(ctx, p, op, safefile.Path(source), safefile.Path(output), meta, record)
}

func (r Registry) validateOutput(ctx context.Context, p Plan, op Operation, source, output string, meta Metadata, record Recorder) error {
	record = record.forStep(op.ID)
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
		Record: record,
		Input:  source, Output: output, Original: input == "source", Config: op.Config, Metadata: meta,
	})
}
