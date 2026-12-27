package main

import (
	"context"
	"encoding/json"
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

// question names what a probe's verdict has to be about.
type question struct {
	Phase     string `json:"phase"`
	Operation string `json:"operation"`
	Host      string `json:"host"`
	Package   string `json:"package"`
	Revision  string `json:"revision"`
	// Window tells a new look of the same phase from a repeated question, also when both have the same bounds. It is
	// always sent, and a verdict without it is for the first window. It permits nothing.
	Window int `json:"window"`
	// Since and Deadline bound the evidence, in Unix milliseconds. What was seen before the switch says nothing about
	// the version after it.
	Since    int64 `json:"since"`
	Deadline int64 `json:"deadline"`
}

// request is all that a probe learns. The probe runs under the host's supervisor, which the owner provisioned, so it may
// use access that no process of the controller has.
type request struct {
	question

	// Rollout and After connect this operation with those of the hosts before it.
	Rollout string     `json:"rollout"`
	After   []evidence `json:"after,omitempty"`
}

// answer is a probe's verdict. It repeats the question that it is for.
type answer struct {
	question

	Outcome  string `json:"outcome"`
	Detail   string `json:"detail"`
	Observed int64  `json:"observed"`
}

// mismatch says why a verdict is no evidence for a question, or nothing.
func (a answer) mismatch(q question) string {
	same := a.question
	// The bounds are the question's. A verdict need only repeat its deadline and lie between them.
	same.Since = q.Since
	switch {
	case same != q:
		return fmt.Sprintf("the verdict is for %s of %s on %s with %s in window %d until %d", a.Phase, a.Operation,
			a.Host, a.Revision, a.Window, a.Deadline)
	case a.Observed < q.Since:
		return "the verdict is stale: it was observed before this phase began"
	case a.Observed > q.Deadline:
		return "the verdict was observed after the deadline"
	case a.Outcome != checkPassed && a.Outcome != checkFailed && a.Outcome != checkUnknown:
		return fmt.Sprintf("the verdict %q is not passed, failed or unknown", a.Outcome)
	default:
		return ""
	}
}

// askProbe runs one configured probe and reads its verdict back. A verdict for anything else is missing evidence.
func (h *host) askProbe(ctx context.Context, p probe, q *request) check {
	limit := probeTimeout
	if p.Seconds > 0 {
		limit = time.Duration(p.Seconds) * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	c := check{Name: p.Name, Outcome: checkUnknown}
	data, err := json.Marshal(q)
	if err != nil {
		c.Detail = err.Error()
		return c
	}
	got := do(ctx, call{argv: p.Argv, stdin: data})
	var a answer
	if err = json.Unmarshal([]byte(got.stdout), &a); err != nil || got.code != 0 {
		c.Detail = fmt.Sprintf("the probe exited with %d and no verdict: %s", got.code, brief(got.both()))
		return c
	}
	if c.Detail = a.mismatch(q.question); c.Detail == "" {
		c.Outcome, c.Detail, c.Observed = a.Outcome, brief(a.Detail), a.Observed
	}
	return c
}

func (r *receipt) question(phase string, t *transition, since int64) *request {
	revision := r.Operation.Package.Revision
	if t == r.Restoration {
		// The earlier package's own record names its revision.
		revision = revisionOf(t.Package)
	}
	return &request{
		question{phase, r.Operation.ID, r.Operation.Host, t.Package, revision, t.Window, since, t.Deadline},
		r.Operation.Rollout, r.Switch.After,
	}
}

// baseline establishes that the probed behavior works before the switch. Otherwise a failure afterwards would say
// nothing about the new version. It waits for missing evidence until the deadline of the switch, and every supervisor
// repeats the question that the first one saved, so a probe recovers what it already began.
func (h *host) baseline(ctx context.Context, r *receipt, t *transition) error {
	if t.Decided {
		return nil
	}
	if !slices.ContainsFunc(h.Probes, func(p probe) bool { return p.Baseline }) {
		return refuse("%s has no baseline probe, so nothing could show that its behavior survived", h.name)
	}
	if t.Asked == nil {
		t.Asked = r.question("baseline", t, time.Now().UnixMilli())
		if err := h.store(r); err != nil {
			return err
		}
	}
	t.Baseline = nil
	for _, p := range h.Probes {
		if !p.Baseline {
			continue
		}
		c, err := h.awaitProbe(ctx, p, t.Asked)
		if err != nil {
			return err
		}
		t.Baseline = append(t.Baseline, c)
		if c.Outcome != checkPassed {
			return refuse("%s was %s before the switch: %s", c.Name, c.Outcome, c.Detail)
		}
	}
	return nil
}

// awaitProbe asks one question until the probe decides it or its deadline passes.
func (h *host) awaitProbe(ctx context.Context, p probe, q *request) (check, error) {
	for {
		c := h.askProbe(ctx, p, q)
		left := time.Until(time.UnixMilli(q.Deadline))
		if c.Outcome != checkUnknown || left <= 0 {
			return c, nil
		}
		if err := wait(ctx, min(h.poll(), left)); err != nil {
			return c, err
		}
	}
}

// look examines the system, then the processes and then the behavior. Later checks need the earlier ones.
func (h *host) look(ctx context.Context, t *transition) []check {
	now, err := h.observe(ctx)
	if err != nil {
		return []check{{Name: checkSystem, Outcome: checkUnknown, Detail: err.Error()}}
	}
	if !now.at(t.To) {
		return []check{{
			Name: checkSystem, Outcome: checkFailed,
			Detail: fmt.Sprintf("the host has the profile %s and runs %s, not %s", now.Profile, now.System, t.To),
		}}
	}
	checks := []check{{Name: checkSystem, Outcome: checkPassed, Detail: ""}}
	for _, s := range now.Services {
		c := check{Name: s.Name, Outcome: checkPassed, Detail: ""}
		switch {
		case s.Unread:
			c = check{Name: s.Name, Outcome: checkUnknown, Detail: s.Detail}
		case s.Package == "":
			c = check{Name: s.Name, Outcome: checkWrong, Detail: s.Detail}
		case s.Package != t.Package:
			c = check{
				Name:    s.Name,
				Outcome: checkWrong,
				Detail:  fmt.Sprintf("%s runs %s, not %s", s.Name, s.Package, t.Package),
			}
		}
		checks = append(checks, c)
	}
	return checks
}

func (h *host) examine(ctx context.Context, r *receipt, t *transition) []check {
	phase := "health"
	if t == r.Restoration {
		phase = outcomeRestored
	}
	checks := h.look(ctx, t)
	if open(checks) == nil {
		for _, p := range h.Probes {
			checks = append(checks, h.askProbe(ctx, p, r.question(phase, t, t.Since)))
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
