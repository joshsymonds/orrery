// Package registry selects registered journeys and runs one selected case
// through its stages: setup, actor, cleanup and an independent verdict over the
// recorded events. It writes the sanitized Result that reports carry.
package registry

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/journeys"
)

const (
	// Version identifies the Result schema Run writes.
	Version = 1
	// cleanupBound is the hang guard on cleanup. A healthy teardown ends well inside it. Once it passes, the fixture
	// kills whatever has not stopped and cleanup fails naming it, so the run still returns a report while the world's
	// parent is waiting for one.
	cleanupBound = 10 * time.Second
	// stageSource is the source of observe.Measure's stage brackets. They record the stage itself, so a failure never
	// names one in place of what the stage observed.
	stageSource = "runner"
)

// Select validates the registry and returns the chosen cases in declaration
// order. A nil selection chooses the smoke cases. An explicit selection must be
// non-empty and name each registered case at most once.
func Select(all []journeys.Scenario, names []string) ([]journeys.Scenario, error) {
	if err := validate(all); err != nil {
		return nil, err
	}
	if names == nil {
		smoke := slices.DeleteFunc(slices.Clone(all), func(s journeys.Scenario) bool { return !s.Smoke })
		if len(smoke) == 0 {
			return nil, errors.New("registry declares no smoke journeys")
		}
		return smoke, nil
	}
	if len(names) == 0 {
		return nil, errors.New("empty journey selection")
	}
	known := make(map[string]bool, len(all))
	for _, s := range all {
		known[s.Name] = true
	}
	wanted := make(map[string]bool, len(names))
	for _, name := range names {
		switch {
		case !validID(name):
			return nil, fmt.Errorf("malformed journey name %q", name)
		case wanted[name]:
			return nil, fmt.Errorf("journey %q selected twice", name)
		case !known[name]:
			return nil, fmt.Errorf("unknown journey %q", name)
		}
		wanted[name] = true
	}
	selected := make([]journeys.Scenario, 0, len(names))
	for _, s := range all {
		if wanted[s.Name] {
			selected = append(selected, s)
		}
	}
	return selected, nil
}

// Run executes one selected case against rec for the tested revision. Setup and
// then the actor run under ctx; cleanup always runs afterwards under a bound of
// its own that ctx's cancellation does not reach. The verdict sees only the
// recorded events, and journeys.Verify judges its checks against the declared
// ones. A failure names each failed stage with the last observation recorded
// when it failed, never raw error text.
func Run(ctx context.Context, revision string, scenario journeys.Scenario, rec journeys.Recorder) journeys.Result {
	res := journeys.Result{Version: Version, Name: scenario.Name, Revision: revision}
	if missing := missingDependency(revision, scenario, rec); missing != "" {
		res.Failure = "missing " + missing
		return res
	}
	failures := execute(ctx, scenario, rec)
	events := rec.Snapshot()
	res.Events = reportEvents(events)
	if len(failures) > 0 {
		res.Failure = strings.Join(failures, "; ")
		return res
	}
	res.Checks = slices.Clone(scenario.Verdict(events))
	if err := journeys.Verify(scenario.Required, res.Checks); err != nil {
		res.Failure = "verdict rejected: " + err.Error()
		return res
	}
	res.Passed = true
	return res
}

// validate rejects malformed or repeated case names and malformed or repeated
// required checks anywhere in the registry.
func validate(all []journeys.Scenario) error {
	seen := make(map[string]bool, len(all))
	for _, s := range all {
		if !validID(s.Name) {
			return fmt.Errorf("registry has malformed journey name %q", s.Name)
		}
		if seen[s.Name] {
			return fmt.Errorf("registry declares journey %q twice", s.Name)
		}
		seen[s.Name] = true
		checks := make(map[string]bool, len(s.Required))
		for _, check := range s.Required {
			if !validID(check) {
				return fmt.Errorf("journey %q has malformed check %q", s.Name, check)
			}
			if checks[check] {
				return fmt.Errorf("journey %q declares check %q twice", s.Name, check)
			}
			checks[check] = true
		}
	}
	return nil
}

// validID accepts lower-case letters and digits in non-empty parts joined by
// single dashes.
func validID(id string) bool {
	for part := range strings.SplitSeq(id, "-") {
		if part == "" {
			return false
		}
		for _, r := range part {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
				return false
			}
		}
	}
	return true
}

func missingDependency(revision string, scenario journeys.Scenario, rec journeys.Recorder) string {
	switch {
	case revision == "":
		return "revision"
	case rec == nil:
		return "recorder"
	case scenario.Setup == nil:
		return "setup"
	case scenario.Actor == nil:
		return "actor"
	case scenario.Verdict == nil:
		return "verdict"
	case scenario.Cleanup == nil:
		return "cleanup"
	}
	return ""
}

// execute runs setup then the actor, stopping at the first failure, and cleanup
// in every case, including a panic in a stage. It returns each failed stage with
// the last observation recorded when it failed.
func execute(ctx context.Context, scenario journeys.Scenario, rec journeys.Recorder) (failures []string) {
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupBound)
		defer cancel()
		if err := scenario.Cleanup(cleanupCtx); err != nil {
			failures = append(failures, failure("cleanup failed", rec))
		}
	}()
	stages := []struct {
		name string
		run  func(context.Context, journeys.Recorder) error
	}{{"setup", scenario.Setup}, {"actor", scenario.Actor}}
	for _, stage := range stages {
		err := ctx.Err()
		if err == nil {
			err = stage.run(ctx, rec)
		}
		if err != nil {
			outcome := "failed"
			if ctx.Err() != nil {
				outcome = "interrupted"
			}
			return []string{failure(stage.name+" "+outcome, rec)}
		}
	}
	return nil
}

// failure labels a failed stage with the last observation recorded so far.
func failure(stage string, rec journeys.Recorder) string {
	return stage + "; last observation: " + lastObservation(rec)
}

// lastObservation names the most recent event other than a stage bracket by its
// synthetic labels only.
func lastObservation(rec journeys.Recorder) string {
	events := rec.Snapshot()
	for _, e := range slices.Backward(events) {
		if e.Source == stageSource {
			continue
		}
		labels := []string{fmt.Sprintf("%s#%d", e.Source, e.Seq), string(e.Kind), e.Name, e.Phase, e.Outcome}
		return strings.Join(slices.DeleteFunc(labels, func(label string) bool { return label == "" }), " ")
	}
	return "none"
}

// reportEvents copies events for the report without their private Data.
func reportEvents(events []journeys.Event) []journeys.Event {
	out := make([]journeys.Event, len(events))
	for i, e := range events {
		e.Data = nil
		if e.Logical != nil {
			logical := *e.Logical
			e.Logical = &logical
		}
		out[i] = e
	}
	return out
}

// Pack selects a named proof, audience or single case from the same registry.
// In CI, remaining follows a full check at the same reviewed revision.
func Pack(all []journeys.Scenario, selector string) ([]journeys.Scenario, error) {
	if one, ok := strings.CutPrefix(selector, "case-"); ok {
		return Select(all, []string{one})
	}
	names := make([]string, 0, len(all))
	for _, s := range all {
		var include bool
		switch selector {
		case "happy":
			include = !s.Sad
		case "sad":
			include = s.Sad
		case "all":
			include = true
		case "remaining":
			include = !s.Smoke
		default:
			include = slices.Contains(s.Groups, selector) || s.Name == selector
		}
		if include {
			names = append(names, s.Name)
		}
	}
	return Select(all, names)
}
