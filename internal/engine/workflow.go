// Package engine plans and runs file transformations without knowing their file formats.
package engine

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type Metadata map[string]string
type Config map[string]string

type Analyzer interface {
	Namespace() string
	Analyze(ctx context.Context, path string) (Metadata, error)
}

// Analyze keeps analyzer failures local: a file can still be used by other processors.
func Analyze(ctx context.Context, path string, meta Metadata, analyzers ...Analyzer) {
	for _, a := range analyzers {
		prefix := a.Namespace() + "."
		values, err := a.Analyze(ctx, path)
		if err != nil {
			meta[prefix+"error"] = err.Error()
			continue
		}
		for key, value := range values {
			meta[prefix+key] = value
		}
	}
}

type Condition struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value string `json:"value"`
}

type Step struct {
	ID        string      `json:"id"`
	Processor string      `json:"processor"`
	Input     string      `json:"input"`
	Config    Config      `json:"config"`
	When      []Condition `json:"when"`
	Publish   bool        `json:"publish"`
}

type Workflow struct {
	ID        int64       `json:"id"`
	Version   int         `json:"version"`
	Name      string      `json:"name"`
	LibraryID int64       `json:"libraryId"` // zero matches any library
	Automatic bool        `json:"automatic"`
	Rules     []Condition `json:"rules"`
	Steps     []Step      `json:"steps"`
}

type Spec struct {
	Extension   string // including the leading dot, or empty for extensionless files
	Requires    []string
	Passthrough bool // byte-for-byte copy: preserve the input's validation requirements
	Replaceable bool
	SourceOnly  bool // requires a verifiable original input
}

type Task struct {
	Input, Output string
	Original      bool // true when the processor's input was the source, not an intermediate
	Metadata      Metadata
	Config        Config
	Progress      func(float64) // fraction in [0,1]
}

type Processor interface {
	Describe(config Config, inputExt string) (Spec, error)
	Run(ctx context.Context, task Task) error
	// Validate runs independently on the server. Task.Input always points to the original.
	Validate(ctx context.Context, task Task) error
}

type Registry map[string]Processor

type Operation struct {
	Step
	Spec
}

func (op Operation) Filename() string { return op.ID + op.Extension }

type Plan []Operation

func (p Plan) Compatible(capabilities []string) bool {
	for _, op := range p {
		if !slices.Contains(capabilities, op.Processor) {
			return false
		}
		for _, requirement := range op.Requires {
			if !slices.Contains(capabilities, requirement) {
				return false
			}
		}
	}
	return true
}

var (
	ErrNotApplicable = errors.New("workflow does not match this file or publishes no output")
	stepID           = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,47}$`)
)

func number(s string) (float64, bool) {
	n, err := strconv.ParseFloat(s, 64)
	return n, err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
}

func checkConditions(rules []Condition) error {
	for _, r := range rules {
		if !strings.Contains(r.Field, ".") || len(r.Field) > 128 {
			return fmt.Errorf("invalid metadata field %q", r.Field)
		}
		switch r.Op {
		case "eq", "ne", "contains", "exists":
		case "gt", "lt":
			if _, ok := number(r.Value); !ok {
				return fmt.Errorf("%s requires a number", r.Op)
			}
		default:
			return fmt.Errorf("unknown operator %q", r.Op)
		}
	}
	return nil
}

func matches(meta Metadata, rules []Condition) bool {
	for _, r := range rules {
		value, ok := meta[r.Field]
		if !ok {
			return false
		}
		switch r.Op {
		case "eq":
			ok = value == r.Value
		case "ne":
			ok = value != r.Value
		case "contains":
			ok = strings.Contains(value, r.Value)
		case "gt", "lt":
			n, valid := number(value)
			cutoff, _ := number(r.Value)
			ok = valid && ((r.Op == "gt" && n > cutoff) || (r.Op == "lt" && n < cutoff))
		case "exists":
		default:
			return false
		}
		if !ok {
			return false
		}
	}
	return true
}

func (r Registry) ValidateWorkflow(w Workflow) error {
	if strings.TrimSpace(w.Name) == "" || len(w.Name) > 100 || len(w.Steps) == 0 || len(w.Steps) > 32 {
		return errors.New("provide a workflow name (1–100 bytes) and 1–32 steps")
	}
	if err := checkConditions(w.Rules); err != nil {
		return err
	}
	extensions := map[string]string{"source": ""}
	published := false
	for _, s := range w.Steps {
		if _, exists := extensions[s.ID]; exists || !stepID.MatchString(s.ID) {
			return fmt.Errorf("invalid or duplicate step ID %q", s.ID)
		}
		ext, ok := extensions[s.Input]
		if !ok {
			return fmt.Errorf("%s: input must be source or an earlier step", s.ID)
		}
		processor, ok := r[s.Processor]
		if !ok {
			return fmt.Errorf("unknown processor %q", s.Processor)
		}
		if err := checkConditions(s.When); err != nil {
			return err
		}
		spec, err := processor.Describe(s.Config, ext)
		if err != nil {
			return fmt.Errorf("%s: %w", s.ID, err)
		}
		if spec.SourceOnly && s.Input != "source" {
			return fmt.Errorf("%s must use the source file", s.ID)
		}
		extensions[s.ID] = spec.Extension
		published = published || s.Publish
	}
	if !published {
		return errors.New("publish at least one output")
	}
	return nil
}

// Plan skips dependents of a skipped step. Only active steps need worker capabilities.
func (r Registry) Plan(w Workflow, libraryID int64, meta Metadata) (Plan, error) {
	if (w.LibraryID != 0 && w.LibraryID != libraryID) || !matches(meta, w.Rules) {
		return nil, ErrNotApplicable
	}
	exts := map[string]string{"source": meta["file.ext"]}
	var plan Plan
	published := false
	for _, s := range w.Steps {
		ext, active := exts[s.Input]
		if !active || !matches(meta, s.When) {
			continue
		}
		processor, ok := r[s.Processor]
		if !ok || !stepID.MatchString(s.ID) || s.ID == "source" {
			return nil, fmt.Errorf("invalid processor or step: %s", s.ID)
		}
		spec, err := processor.Describe(s.Config, ext)
		if err != nil {
			return nil, err
		}
		if spec.SourceOnly && s.Input != "source" {
			return nil, fmt.Errorf("%s must use the source file", s.ID)
		}
		op := Operation{Step: s, Spec: spec}
		if filepath.Base(op.Filename()) != op.Filename() {
			return nil, errors.New("invalid output filename")
		}
		plan = append(plan, op)
		exts[s.ID] = spec.Extension
		published = published || s.Publish
	}
	if !published {
		return nil, ErrNotApplicable
	}
	return plan, nil
}
