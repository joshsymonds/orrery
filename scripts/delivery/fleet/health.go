package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// What one look at a check can establish.
const (
	checkPassed = "passed"
	// checkFailed is a contradiction that waiting cannot resolve.
	checkFailed = "failed"
	// checkWrong was observed to be wrong and may still change before the deadline.
	checkWrong = "wrong"
	// checkUnknown is missing evidence.
	checkUnknown = "unknown"

	checkSystem = "system"
)

// environment tells an approved command which operation it serves.
func (r *receipt) environment(stage string) []string {
	return []string{
		"FLEET_STAGE=" + stage, "FLEET_HOST=" + r.Operation.Host, "FLEET_OPERATION=" + r.Operation.ID,
		"FLEET_PACKAGE=" + r.active().Package, "FLEET_REVISION=" + r.Operation.Package.Revision,
		"FLEET_PERMIT=" + r.active().Permit.ID,
	}
}

// probe runs one configured probe. Exit 0 passes and exit 1 is a contradiction. Anything else establishes nothing.
func (h *host) probe(ctx context.Context, p probe, r *receipt, stage string) check {
	limit := probeTimeout
	if p.Seconds > 0 {
		limit = time.Duration(p.Seconds) * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	got := do(ctx, call{argv: p.Argv, env: r.environment(stage)})
	c := check{Name: p.Name, Outcome: checkUnknown, Detail: brief(got.both())}
	switch got.code {
	case 0:
		c.Outcome = checkPassed
	case 1:
		c.Outcome = checkFailed
	}
	return c
}

// baseline establishes that the probed behavior works before the switch. Otherwise a failure afterwards would say
// nothing about the new version.
func (h *host) baseline(ctx context.Context, r *receipt, t *transition) error {
	if t.Decided {
		return nil
	}
	t.Baseline = nil
	for _, p := range h.Probes {
		if !p.Baseline {
			continue
		}
		c := h.probe(ctx, p, r, "baseline")
		t.Baseline = append(t.Baseline, c)
		if c.Outcome != checkPassed {
			return refuse("%s was %s before the switch: %s", c.Name, c.Outcome, c.Detail)
		}
	}
	return nil
}

// look examines the system, then the processes and then the behavior. Later checks need the earlier ones.
func (h *host) look(ctx context.Context, t *transition) []check {
	now, err := h.observe(ctx)
	if err != nil {
		return []check{{checkSystem, checkUnknown, err.Error()}}
	}
	if !now.at(t.To) {
		return []check{{
			checkSystem, checkFailed,
			fmt.Sprintf("the host has the profile %s and runs %s, not %s", now.Profile, now.System, t.To),
		}}
	}
	checks := []check{{checkSystem, checkPassed, ""}}
	for _, s := range now.Services {
		c := check{s.Name, checkPassed, ""}
		switch {
		case s.Unread:
			c = check{s.Name, checkUnknown, s.Detail}
		case s.Package == "":
			c = check{s.Name, checkWrong, s.Detail}
		case s.Package != t.Package:
			c = check{s.Name, checkWrong, fmt.Sprintf("%s runs %s, not %s", s.Name, s.Package, t.Package)}
		}
		checks = append(checks, c)
	}
	return checks
}

func (h *host) examine(ctx context.Context, r *receipt, t *transition) []check {
	stage := "health"
	if t == r.Restoration {
		stage = outcomeRestored
	}
	checks := h.look(ctx, t)
	if open(checks) == nil {
		for _, p := range h.Probes {
			checks = append(checks, h.probe(ctx, p, r, stage))
		}
		// The processes that answered are still the ones that were looked at.
		if again := h.look(ctx, t); open(again) != nil {
			return again
		}
	}
	return checks
}

// open lists what has not passed.
func open(checks []check) []check {
	var left []check
	for _, c := range checks {
		if c.Outcome != checkPassed {
			left = append(left, c)
		}
	}
	return left
}

// verify waits for evidence until the recorded deadline. It only reads.
func (h *host) verify(ctx context.Context, r *receipt, t *transition) error {
	for {
		late := time.Now().UnixMilli() >= t.Deadline
		checks := h.examine(ctx, r, t)
		if !slices.Equal(checks, t.Checks) {
			t.Checks = checks
			if err := h.store(r); err != nil {
				return err
			}
		}
		if t.Health = judge(checks, late); t.Health != "" {
			break
		}
		left := time.Until(time.UnixMilli(t.Deadline))
		if err := wait(ctx, max(0, min(h.poll(), left))); err != nil {
			return err
		}
	}
	reasons := []string{}
	for _, c := range open(t.Checks) {
		reasons = append(reasons, c.Name+": "+c.Detail)
	}
	switch {
	case t.Health == outcomeHealthy && t.Exit != nil && *t.Exit != 0:
		// The processes work, but something else on the host does not. That is no reason to restore by itself.
		t.settle(outcomeFailed, fmt.Sprintf("the activation exited with %d: %s", *t.Exit, t.Output))
	case t.Health == outcomeUnknown && len(reasons) == 0:
		t.settle(outcomeUnknown, "the evidence arrived after the deadline")
	default:
		t.settle(t.Health, strings.Join(reasons, "; "))
	}
	return nil
}

// judge concludes from one look, or returns nothing while it is worth looking again.
func judge(checks []check, late bool) string {
	has := func(outcome string) bool {
		return slices.ContainsFunc(checks, func(c check) bool { return c.Outcome == outcome })
	}
	switch {
	case has(checkFailed), late && has(checkWrong):
		return outcomeFailed
	case late:
		return outcomeUnknown
	case open(checks) == nil:
		return outcomeHealthy
	default:
		return ""
	}
}
