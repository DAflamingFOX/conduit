// Package engine plans and runs file transformations without knowing their file formats.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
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
	Then      []Step      `json:"then,omitempty"`
	Else      []Step      `json:"else,omitempty"`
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
	Record        Recorder
	Input, Output string
	Original      bool // true when the processor's input was the source, not an intermediate
	Metadata      Metadata
	Config        Config
	Progress      func(float64) // fraction in [0,1]
	Status        func(string)  // optional detail shown with subsequent progress
}

// Previewer projects an operation without producing any output.
type Previewer interface {
	Preview(context.Context, Task) (Preview, error)
}

type Preview struct {
	Category string          `json:"category"`
	Reasons  []string        `json:"reasons"`
	Details  json.RawMessage `json:"details"`
}

// Reviewer returns complete task metadata with source-bound local protections.
type Reviewer interface {
	Review(context.Context, Task, []int, string) (Metadata, error)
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
		case "gt", "lt", "gte", "lte":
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
		case "gt", "lt", "gte", "lte":
			n, valid := number(value)
			cutoff, _ := number(r.Value)
			ok = valid && ((r.Op == "gt" && n > cutoff) || (r.Op == "lt" && n < cutoff) ||
				(r.Op == "gte" && n >= cutoff) || (r.Op == "lte" && n <= cutoff))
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
	if strings.TrimSpace(w.Name) == "" || len(w.Name) > 100 || len(w.Steps) == 0 {
		return errors.New("provide a workflow name (1–100 bytes) and at least one node")
	}
	if err := checkConditions(w.Rules); err != nil {
		return err
	}
	g := graph{registry: r, validating: true, ids: map[string]bool{"source": true}}
	g.needsGraph = slices.ContainsFunc(w.Steps, func(s Step) bool { return r[s.Processor] == nil })
	if _, err := g.walk(w.Steps, []settings{nil}, map[string]string{"source": ""}, 0); err != nil {
		return err
	}
	if !g.published {
		return errors.New("publish at least one output")
	}
	return nil
}

// Plan skips dependents of a skipped step. Only active steps need worker capabilities.
func (r Registry) Plan(w Workflow, libraryID int64, meta Metadata) (Plan, error) {
	if (w.LibraryID != 0 && w.LibraryID != libraryID) || !matches(meta, w.Rules) {
		return nil, ErrNotApplicable
	}
	g := graph{registry: r, meta: meta, ids: map[string]bool{"source": true}}
	if _, err := g.walk(w.Steps, []settings{nil}, map[string]string{"source": meta["file.ext"]}, 0); err != nil {
		return nil, err
	}
	if !g.published {
		return nil, ErrNotApplicable
	}
	if g.needsGraph {
		g.plan[0].Requires = append(slices.Clip(g.plan[0].Requires), "flow.graph")
	}
	return g.plan, nil
}
