package engine

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
)

// Option nodes configure a later processor without writing intermediate files.
// Each node replaces its own group; sibling branches never mutate each other.
type optionProvider interface {
	OptionKeys(kind string) []string
	ValidateOption(kind string, config Config) error
	ValidateOutputKeys(config Config) error
}

type option struct {
	owner  string
	config Config
}

type settings map[string]option

func (s settings) resolve(step Step) Config {
	var merged Config
	for _, o := range s {
		if o.owner == step.Processor && len(o.config) > 0 {
			if merged == nil {
				merged = make(Config)
			}
			maps.Copy(merged, o.config)
		}
	}
	if merged == nil {
		return step.Config
	}
	maps.Copy(merged, step.Config)
	return merged
}

// Deduplicate equivalent paths at each join to avoid exponential work when
// independent tests only produce artifacts. Bound genuinely distinct policies.
func join(a, b []settings) ([]settings, error) {
	for _, next := range b {
		duplicate := slices.ContainsFunc(a, func(prev settings) bool {
			return maps.EqualFunc(prev, next, func(x, y option) bool { return x.owner == y.owner && maps.Equal(x.config, y.config) })
		})
		if !duplicate {
			if len(a) >= 256 {
				return nil, errors.New("too many distinct configuration paths (maximum 256)")
			}
			a = append(a, next)
		}
	}
	return a, nil
}

type graph struct {
	registry                          Registry
	meta                              Metadata
	validating, published, needsGraph bool
	ids                               map[string]bool
	plan                              Plan
}

func (g *graph) configure(s Step, states []settings) error {
	for name, p := range g.registry {
		provider, ok := p.(optionProvider)
		if !ok {
			continue
		}
		keys := provider.OptionKeys(s.Processor)
		if keys == nil {
			continue
		}
		if s.Input != "" || s.Publish || len(s.When) > 0 {
			return errors.New("settings nodes cannot consume or publish files; use a branch for conditions")
		}
		for k := range s.Config {
			if !slices.Contains(keys, k) {
				return fmt.Errorf("unknown %s setting %q", s.Processor, k)
			}
		}
		if err := provider.ValidateOption(s.Processor, s.Config); err != nil {
			return err
		}
		for i := range states {
			if states[i] == nil {
				states[i] = make(settings)
			}
			states[i][s.Processor] = option{owner: name, config: s.Config}
		}
		g.needsGraph = true
		return nil
	}
	return fmt.Errorf("unknown processor %q", s.Processor)
}

func (g *graph) branch(s Step, states []settings, exts map[string]string, depth int) ([]settings, error) {
	g.needsGraph = true
	if len(s.When) == 0 || s.Input != "" || s.Publish || len(s.Config) > 0 {
		return nil, fmt.Errorf("%s: a branch requires conditions and cannot consume or publish files", s.ID)
	}
	// File references are lexical; only policy settings flow out of an arm.
	if !g.validating {
		arm := s.Else
		if matches(g.meta, s.When) {
			arm = s.Then
		}
		return g.walk(arm, states, maps.Clone(exts), depth+1)
	}
	other := make([]settings, len(states))
	for i, state := range states {
		other[i] = maps.Clone(state)
	}
	yes, err := g.walk(s.Then, states, maps.Clone(exts), depth+1)
	if err != nil {
		return nil, err
	}
	no, err := g.walk(s.Else, other, maps.Clone(exts), depth+1)
	if err != nil {
		return nil, err
	}
	return join(yes, no)
}

// Saving traverses both arms and checks every possible configuration at
// each consumer. Planning uses the same walk with just the matching arm.
func (g *graph) walk(steps []Step, states []settings, exts map[string]string, depth int) ([]settings, error) {
	if depth > 8 {
		return nil, errors.New("nest at most eight branches")
	}
	for _, s := range steps {
		if len(g.ids) > 96 {
			return nil, errors.New("use at most 96 workflow nodes")
		}
		if !stepID.MatchString(s.ID) || g.ids[s.ID] {
			return nil, fmt.Errorf("invalid or duplicate step ID %q", s.ID)
		}
		g.ids[s.ID] = true
		if err := checkConditions(s.When); err != nil {
			return nil, fmt.Errorf("%s: %w", s.ID, err)
		}
		if s.Processor == "flow.branch" {
			var err error
			states, err = g.branch(s, states, exts, depth)
			if err != nil {
				return nil, err
			}
			continue
		}
		if len(s.Then)+len(s.Else) > 0 {
			return nil, fmt.Errorf("%s: only branches may contain nodes", s.ID)
		}
		p, ok := g.registry[s.Processor]
		if !ok {
			if err := g.configure(s, states); err != nil {
				return nil, fmt.Errorf("%s: %w", s.ID, err)
			}
			continue
		}
		if g.validating && g.needsGraph {
			if provider, ok := p.(optionProvider); ok {
				if err := provider.ValidateOutputKeys(s.Config); err != nil {
					return nil, fmt.Errorf("%s: %w", s.ID, err)
				}
			}
		}
		ext, active := exts[s.Input]
		if !g.validating && (!active || !matches(g.meta, s.When)) {
			continue
		}
		if !active {
			return nil, fmt.Errorf("%s: input must be source or an earlier step on this path", s.ID)
		}
		for _, state := range states {
			step := s
			step.Config = state.resolve(s)
			spec, err := p.Describe(step.Config, ext)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", s.ID, err)
			}
			if spec.SourceOnly && s.Input != "source" {
				return nil, fmt.Errorf("%s must use the source file", s.ID)
			}
			op := Operation{Step: step, Spec: spec}
			if filepath.Base(op.Filename()) != op.Filename() {
				return nil, errors.New("invalid output filename")
			}
			exts[s.ID] = spec.Extension
			if !g.validating {
				g.plan = append(g.plan, op)
			}
		}
		g.published = g.published || s.Publish
	}
	return states, nil
}
