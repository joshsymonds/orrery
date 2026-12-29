package wake

import (
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestFirstSuccess(t *testing.T) {
	r := Request{ID: "build", Commands: []string{"a", "b", "c"}, Outcome: "success"}
	failed := CommandResult("a", "failed")
	unknown := CommandResult("b", "uncertain")
	checkWake(t, r, []Result{failed, unknown}, "pending")
	checkWake(t, r, []Result{failed, unknown, CommandResult("c", "stopped")},
		"impossible", "success", "command:b", "uncertain", "command:c")
	checkWake(t, r, []Result{failed, CommandResult("c", "passed"), CommandResult("b", "passed")},
		"fired", "success", "command:c")
}

func TestAllOrBlocked(t *testing.T) {
	r := Request{ID: "research", Steps: []string{"a", "b", "c", "d", "e", "f", "g", "h"}, Mode: "all", OrBlocked: true}
	results := make([]Result, 0, len(r.Steps))
	for _, id := range r.Steps[:len(r.Steps)-1] {
		results = append(results, StepResult(store.StepRow{ID: id, End: "done"}))
		checkWake(t, r, results, "pending")
	}
	checkWake(t, r, append(results, StepResult(store.StepRow{ID: "h", End: "done"})), "fired", "all", "step:h")
	blocker := StepResult(store.StepRow{ID: "b", End: "returned", Status: "blocked"})
	checkWake(t, r, []Result{results[0], blocker}, "fired", "blocked", "step:b")
	checkWake(t, r, []Result{{Ref: "step:c", Blocked: true}}, "fired", "blocked", "step:c")
}

func checkWake(t *testing.T, r Request, results []Result, want string, parts ...string) {
	t.Helper()
	if err := Validate(r); err != nil {
		t.Fatal(err)
	}
	status, reason := Evaluate(r, time.Time{}, results, false)
	if status != want {
		t.Fatalf("got %q (%s), want %q for %+v", status, reason, want, results)
	}
	for _, part := range parts {
		if !strings.Contains(reason, part) {
			t.Errorf("reason %q missing %q", reason, part)
		}
	}
}

func TestCheckedStepResult(t *testing.T) {
	for _, tc := range []struct {
		row                        store.StepRow
		terminal, success, blocked bool
	}{
		{store.StepRow{LoopHeld: true, Result: `{"status":"blocked"}`}, false, false, false},
		{store.StepRow{LoopLimited: true}, false, false, false},
		{store.StepRow{LoopStage: store.StepStageChecks, Status: "done"}, false, false, false},
		{store.StepRow{End: "done", Status: "ready", DoneValue: "ready"}, true, true, false},
		{store.StepRow{End: "returned", Status: "blocked"}, true, false, true},
		{store.StepRow{End: "returned", Status: "changes_requested"}, true, false, false},
		{store.StepRow{End: "checks_failed", Result: `{"status":"done"}`}, true, false, false},
		{store.StepRow{End: "failed", Status: "blocked"}, true, false, false},
		{store.StepRow{End: "engine_restarted"}, true, false, false},
	} {
		tc.row.ID = "review"
		got := StepResult(tc.row)
		if got.Ref != "step:review" || got.Terminal != tc.terminal || got.Success != tc.success ||
			got.Blocked != tc.blocked {
			t.Errorf("step %+v yielded %+v", tc.row, got)
		}
	}
}

func TestCommandResult(t *testing.T) {
	for phase, terminal := range map[string]bool{
		"pending": false, "running": false, "canceling": false, "waiting": false, "unknown": false,
		"passed": true, "failed": true, "stopped": true, "superseded": true, "uncertain": true,
	} {
		got := CommandResult("op", phase)
		want := Result{Ref: "command:op", Phase: phase, Terminal: terminal, Success: phase == "passed"}
		if got != want {
			t.Errorf("command phase %q yielded %+v, want %+v", phase, got, want)
		}
	}
	checkWake(
		t,
		Request{ID: "end", Commands: []string{"op"}},
		[]Result{CommandResult("op", "uncertain")},
		"fired",
		"command:op",
		"uncertain",
	)
}

func TestSelectedResults(t *testing.T) {
	r := Request{ID: "both", Steps: []string{"x"}, Commands: []string{"x"}, Mode: "all"}
	step := StepResult(store.StepRow{ID: "x", End: "done"})
	cmd := CommandResult("x", "failed")
	checkWake(t, r, []Result{step, step, CommandResult("other", "passed")}, "pending")
	checkWake(t, r, []Result{cmd, step}, "fired", "all", "ended", "step:x")
	r.Outcome = "success"
	checkWake(t, r, []Result{cmd}, "impossible", "command:x", "failed")
	r.OrBlocked = true
	checkWake(t, r, []Result{cmd}, "pending")
	checkWake(t, r, []Result{cmd, step}, "impossible", "command:x", "step:x")
	checkWake(t, r, []Result{cmd, {Ref: "step:x", Blocked: true}}, "fired", "blocked", "step:x")
	r.OrBlocked = false
	r.Outcome = "blocked"
	checkWake(t, r, nil, "impossible", "command:x")
	r.Mode = "any"
	checkWake(t, r, []Result{StepResult(store.StepRow{ID: "x", LoopHeld: true})}, "pending")
	checkWake(t, r, []Result{step}, "impossible", "step:x")
	checkWake(t, r, []Result{{Ref: "step:x", Blocked: true}}, "fired", "step:x")
}

func TestAlternativeTriggers(t *testing.T) {
	now := time.Date(2026, 12, 28, 22, 0, 0, 0, time.UTC)
	r := Request{ID: "deadline", Mode: "all", At: "2026-12-28T14:00:00-08:00"}
	if status, _ := Evaluate(r, now.Add(-time.Nanosecond), nil, true); status != "pending" {
		t.Fatalf("early timer or unsubscribed Design fired %q", status)
	}
	if status, why := Evaluate(r, now, nil, false); status != "fired" || !strings.Contains(why, r.At) {
		t.Fatalf("timer at deadline = %s %q", status, why)
	}
	r.Commands, r.Outcome = []string{"build"}, "success"
	results := []Result{CommandResult("build", "failed")}
	checkWake(t, r, results, "pending")
	r.At, r.DesignID = "", "design-a"
	checkWake(t, r, results, "pending")
	if status, why := Evaluate(r, now, results, true); status != "fired" || !strings.Contains(why, r.DesignID) {
		t.Fatalf("Design change = %s %q", status, why)
	}
	r.DesignID, r.ReconsiderAt = "", now.Format(time.RFC3339)
	if status, _ := Evaluate(r, now, nil, false); status != "pending" {
		t.Fatalf("Goal reconsideration changed result to %s", status)
	}
	checkWake(t, r, results, "impossible", "command:build")
}

func TestValidate(t *testing.T) {
	const at = "2026-12-28T12:00:00.123Z"
	for _, r := range []Request{
		{ID: " ", At: at},
		{ID: "w"},
		{ID: "w", OrBlocked: true},
		{ID: "w", ReconsiderAt: at},
		{ID: "w", Steps: []string{" "}},
		{ID: "w", Commands: []string{""}},
		{ID: "w", DesignID: " "},
		{ID: "w", Steps: []string{"a", "a"}},
		{ID: "w", Commands: []string{"a", "a"}},
		{ID: "w", Mode: "both", At: at},
		{ID: "w", Outcome: "passed", At: at},
		{ID: "w", At: "later"},
		{ID: "w", At: at, ReconsiderAt: "soon"},
	} {
		if err := Validate(r); err == nil {
			t.Errorf("accepted invalid request %+v", r)
		}
	}
	for _, r := range []Request{{ID: "w", At: at}, {ID: "w", DesignID: "d"}, {ID: "w", Steps: []string{"s"}, ReconsiderAt: at}} {
		if err := Validate(r); err != nil {
			t.Errorf("rejected %+v: %v", r, err)
		}
	}
}
