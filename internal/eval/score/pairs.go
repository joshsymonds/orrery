package score

import (
	"errors"
	"strings"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

// Counterfactual identifies the expected disposition of one case. Correct
// grades the actual response against that expectation, independently of its mate.
type Counterfactual struct {
	Family  string
	Arm     string // flag or accept
	Correct *Observation
}

func (a *Counterfactual) validate() error {
	if a == nil {
		return nil
	}
	if strings.TrimSpace(a.Family) == "" || (a.Arm != "flag" && a.Arm != "accept") {
		return errors.New("counterfactual requires a family and flag or accept arm")
	}
	return a.Correct.validate()
}

type pairKey struct {
	split, cluster, family                  string
	model, effort, harness, route, pipeline string
	repeat                                  int
}

type pair struct {
	flag, accept               *bench.Trial
	flagCorrect, acceptCorrect *bool
}

func (p *pair) add(t *bench.Trial, a *Counterfactual) error {
	var correct *bool
	if t.Status == "complete" {
		correct = a.Correct.value()
	}
	switch {
	case a.Arm == "flag" && p.flag == nil:
		p.flag, p.flagCorrect = t, correct
	case a.Arm == "accept" && p.accept == nil:
		p.accept, p.acceptCorrect = t, correct
	default:
		return errors.New("duplicate counterfactual arm")
	}
	return nil
}

func (p *pair) score() {
	var result *bool
	if p.flagCorrect != nil && p.acceptCorrect != nil {
		result = new(*p.flagCorrect && *p.acceptCorrect)
	}
	t := p.flag
	if t == nil {
		t = p.accept
	}
	if t.Metrics == nil {
		t.Metrics = make(map[string]float64)
	}
	record(t.Metrics, "counterfactual", result)
}

func validTrial(t *bench.Trial) bool {
	return t.Kind == "discovery" && t.CaseID != "" && t.Cluster != "" && t.Split != "" &&
		t.Model != "" && t.Pipeline != "" && t.Repeat >= 0
}

// ScorePairs annotates pooled trials once per family, profile and repeat.
// Pass the corresponding Grades.Counterfactual for each trial (nil if absent).
// The flag row carries the result, or a lone accept row carries the unknown.
func ScorePairs(trials []bench.Trial, arms []*Counterfactual) error {
	if len(trials) != len(arms) {
		return errors.New("expected one counterfactual slot per trial")
	}
	pairs := make(map[pairKey]*pair)
	cases, err := pairAssignments(trials, arms)
	if err != nil {
		return err
	}
	// Copy only frozen case metadata into ungraded and failed repeats.
	// A verdict on another answer never supplies evidence about this one.
	for i, a := range arms {
		t := &trials[i]
		if a == nil {
			meta, ok := cases[t.CaseID]
			if !ok {
				continue
			}
			if !validTrial(t) || meta.split != t.Split || meta.cluster != t.Cluster {
				return errors.New("inconsistent ungraded counterfactual case")
			}
			a = &Counterfactual{Family: meta.family, Arm: meta.arm}
		}
		k := pairKey{t.Split, t.Cluster, a.Family, t.Model, t.Effort, t.Harness, t.Route, t.Pipeline, t.Repeat}
		if pairs[k] == nil {
			pairs[k] = &pair{}
		}
		if addErr := pairs[k].add(t, a); addErr != nil {
			return addErr
		}
	}
	for _, p := range pairs {
		p.score()
	}
	return nil
}

type assignment struct{ split, cluster, family, arm string }

func pairAssignments(trials []bench.Trial, arms []*Counterfactual) (map[string]assignment, error) {
	byArm := make(map[assignment]string)
	cases := make(map[string]assignment)
	for i, a := range arms {
		if a == nil {
			continue
		}
		if err := a.validate(); err != nil {
			return nil, err
		}
		t := &trials[i]
		if !validTrial(t) {
			return nil, errors.New("counterfactual requires a Discovery trial identity")
		}
		id := assignment{t.Split, t.Cluster, a.Family, a.Arm}
		if prev, ok := cases[t.CaseID]; ok && prev != id {
			return nil, errors.New("inconsistent counterfactual assignment for case")
		}
		if prev := byArm[id]; prev != "" && prev != t.CaseID {
			return nil, errors.New("inconsistent case for counterfactual arm")
		}
		byArm[id] = t.CaseID
		cases[t.CaseID] = id
	}
	return cases, nil
}
