// Package campaign schedules paired native engineering and Discovery trials.
package campaign

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/vada/internal/eval/bench"
	"github.com/joshsymonds/vada/internal/eval/native"
)

const (
	engineering       = "engineering"
	five              = "five"
	retiredGeneralist = "one"
)

// Config is frozen with the full corpus digest before starting any steps.
type Config struct {
	Host                                        string
	Repos                                       map[string]string
	OwnedPaths                                  map[string][]string
	Variants                                    []Variant
	Split                                       string
	CaseIDs                                     []string
	Repeats, Parallel, MaxSteps, TimeoutSeconds int
}

// Variant identifies one Vada route and its worker grouping.
type Variant struct{ Agent, Model, Effort, Harness, Pipeline string }

// Job contains candidate-visible instructions only.
type Job struct {
	Prompt string
	Axes   []string
}

// TrialPlan addresses the case separately to keep Gold out of worker inputs.
type TrialPlan struct {
	Index int
	Trial bench.Trial
	Agent string
	Jobs  []Job
}

// SpecialistAxis returns the assigned axis for a single-specialist campaign
// pipeline. The "-packet" suffix on partial results is not a planning option.
func SpecialistAxis(pipeline string) (string, bool) {
	axis, ok := strings.CutPrefix(pipeline, "specialist-")
	if !ok || !slices.Contains(bench.Axes, axis) {
		return "", false
	}
	return axis, true
}

func groups(pipeline string) ([][]string, error) {
	switch pipeline {
	case engineering:
		return [][]string{nil}, nil
	case "three":
		return [][]string{{"conformance", "controls"}, {"performance"}, {"rigidity", "parsimony"}}, nil
	case five:
		groups := make([][]string, len(bench.Axes))
		for i, a := range bench.Axes {
			groups[i] = []string{a}
		}
		return groups, nil
	default:
		if axis, ok := SpecialistAxis(pipeline); ok {
			return [][]string{{axis}}, nil
		}
		return nil, fmt.Errorf("unknown pipeline %q", pipeline)
	}
}

func (c Config) validate(archive bool) error {
	if c.Host == "" || c.Parallel < 1 || c.Repeats < 1 || c.MaxSteps < 1 || c.TimeoutSeconds < 1 ||
		int64(c.TimeoutSeconds) > int64((1<<63-1)/time.Second) || len(c.Variants) == 0 {
		return errors.New("specify host, variants and positive parallelism, repeats, step limit and timeout")
	}
	seen := map[Variant]bool{}
	for _, v := range c.Variants {
		if err := v.validatePipeline(archive); err != nil {
			return err
		}
		if seen[v] {
			return errors.New("need unique variants")
		}
		if err := native.ValidateSelection(v.Agent, v.Harness, v.Model, v.Effort); err != nil {
			return fmt.Errorf("campaign variant: %w", err)
		}
		seen[v] = true
	}
	return nil
}

func (v Variant) plan(c Config, item bench.Case, index int) (TrialPlan, error) {
	in := item.Input
	if !filepath.IsAbs(c.Repos[in.Repo]) || (in.Kind == engineering && len(c.OwnedPaths[in.Repo]) == 0) {
		return TrialPlan{}, fmt.Errorf(
			"case %q needs an absolute repository and writing steps need owned paths",
			item.ID,
		)
	}
	route := c.Host + "/" + v.Agent
	if v.Agent == "" {
		route = c.Host + "/" + v.Harness + "/" + v.Model
	}
	p := TrialPlan{Index: index, Agent: v.Agent, Trial: bench.Trial{
		CaseID: item.ID, Cluster: item.Cluster, Split: item.Split, Kind: in.Kind,
		Model: v.Model, Effort: v.Effort, Harness: v.Harness, Route: route, Pipeline: v.Pipeline,
	}}
	// Only Archive admits this legacy identity. Never create a runnable job for it.
	if v.Pipeline == retiredGeneralist {
		return p, nil
	}
	axes, err := groups(v.Pipeline)
	if err != nil {
		return p, err
	}
	_, specialist := SpecialistAxis(v.Pipeline)
	for _, a := range axes {
		prompt := in.Prompt
		if v.Pipeline == five || specialist {
			prompt = in.Specialists[a[0]]
		}
		if strings.TrimSpace(prompt) == "" {
			return p, fmt.Errorf("missing prompt for %s on case %q", v.Pipeline, item.ID)
		}
		p.Jobs = append(p.Jobs, Job{Prompt: prompt, Axes: a})
	}
	return p, nil
}

// Plan validates the entire selection before permitting any paid work.
func Plan(c Config, cases []bench.Case) ([]TrialPlan, error) {
	return c.plan(cases, false)
}

// Archive indexes sealed records for offline inspection, including retired trials.
func Archive(c Config, cases []bench.Case) ([]TrialPlan, error) {
	return c.plan(cases, true)
}

func (c Config) plan(cases []bench.Case, archive bool) ([]TrialPlan, error) {
	if err := c.validate(archive); err != nil {
		return nil, err
	}
	remaining := c.MaxSteps
	matched := 0
	var plans []TrialPlan
	for i, item := range cases {
		if item.Split != c.Split || len(c.CaseIDs) > 0 && !slices.Contains(c.CaseIDs, item.ID) {
			continue
		}
		batch, used, err := c.expand(item, i, remaining)
		if err != nil {
			return nil, err
		}
		remaining -= used
		plans = append(plans, batch...)
		if len(batch) > 0 {
			matched++
		}
	}
	if matched == 0 || len(c.CaseIDs) > 0 && matched != len(c.CaseIDs) {
		return nil, errors.New("empty selection or requested cases do not match the split and variants")
	}
	return plans, nil
}

func (c Config) expand(item bench.Case, i, remaining int) ([]TrialPlan, int, error) {
	start := remaining
	var plans []TrialPlan
	for _, v := range c.Variants {
		if (item.Input.Kind == engineering) != (v.Pipeline == engineering) {
			continue
		}
		p, err := v.plan(c, item, i)
		if err != nil {
			return nil, 0, err
		}
		steps := max(1, len(p.Jobs)) // A retired trial occupied one slot.
		if c.Repeats > remaining/steps {
			return nil, 0, errors.New("campaign exceeds MaxSteps")
		}
		remaining -= c.Repeats * steps
		for j := range c.Repeats {
			p.Trial.Repeat = j + 1
			plans = append(plans, p)
		}
	}
	return plans, start - remaining, nil
}

func (v Variant) validatePipeline(archive bool) error {
	if archive && v.Pipeline == retiredGeneralist {
		return nil
	}
	_, err := groups(v.Pipeline)
	return err
}
