package goal_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/goal"
)

func startGoal(t *testing.T, now time.Time) goal.State {
	t.Helper()
	var g goal.State
	if err := g.Set("session", "owner", goal.Spec{Objective: "check"}, now); err != nil {
		t.Fatal(err)
	}
	return g
}

func restoreGoal(t *testing.T, g goal.State) goal.State {
	t.Helper()
	snapshot, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	var saved goal.State
	if err := json.Unmarshal(snapshot, &saved); err != nil {
		t.Fatal(err)
	}
	return saved
}

func TestWaitSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		input          string
		wantDependency string
		wantWakeID     string
		wantDelay      time.Duration
	}{
		"step": {
			input:          `{"status":"waiting","dependency":"child","reconsiderAt":"2026-12-28T10:27:00Z"}`,
			wantDependency: "child",
			wantDelay:      27 * time.Minute,
		},
		"timer": {
			input:     `{"status":"waiting","reconsiderAt":"2026-12-28T10:27:00Z"}`,
			wantDelay: 27 * time.Minute,
		},
		"wake": {
			input:      `{"status":"waiting","wakeId":"build","reconsiderAt":"2026-12-28T10:27:00Z"}`,
			wantWakeID: "build",
			wantDelay:  27 * time.Minute,
		},
		"spaced": {
			input:      `{"status":"waiting","wakeId":"build ","reconsiderAt":"2026-12-28T10:27:00Z"}`,
			wantWakeID: "build ",
			wantDelay:  27 * time.Minute,
		},
		"legacy": {
			input:          `{"status":"waiting","dependency":"child"}`,
			wantDependency: "child",
			wantDelay:      time.Hour,
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := startGoal(t, now)
			var c goal.Command
			if err := json.Unmarshal([]byte(tc.input), &c); err != nil {
				t.Fatal(err)
			}
			if err := g.Report(c, now); err != nil {
				t.Fatal(err)
			}
			saved := restoreGoal(t, g)
			if saved.WakeID != tc.wantWakeID {
				t.Errorf("saved wake ID %q, want %q", saved.WakeID, tc.wantWakeID)
			}
			if saved.Dependency != tc.wantDependency {
				t.Errorf("saved dependency %q, want %q", saved.Dependency, tc.wantDependency)
			}
			if want := now.Add(tc.wantDelay); !saved.ReconsiderAt.Equal(want) {
				t.Errorf("saved reconsideration at %v, want %v", saved.ReconsiderAt, want)
			}
		})
	}
}

func TestUnchangedWaitBlocks(t *testing.T) {
	now := time.Unix(100, 0)
	g := startGoal(t, now)
	wait := goal.Command{Status: "waiting", Dependency: "child", Progress: "started build"}
	for turn := range 4 {
		if turn > 0 && !g.Wake("build still running", now) {
			t.Fatal("lost reconsideration")
		}
		if err := g.Report(wait, now); err != nil {
			t.Fatal(err)
		}
		g.End(false, false, now)
		if turn < 3 && g.Status != "waiting" {
			t.Fatalf("stopped early at turn %d: %s", turn, g.Status)
		}
		g = restoreGoal(t, g)
		now = now.Add(time.Hour)
	}
	if g.Status != "blocked" || g.Ready {
		t.Fatalf("after three unchanged waits: status %s, empty %d, ready %t", g.Status, g.Empty, g.Ready)
	}
}

func TestInterruptedBlockStaysPaused(t *testing.T) {
	now := time.Unix(100, 0)
	g := startGoal(t, now)
	g.Ready = true
	if err := g.Report(goal.Command{Status: "blocked", Reason: "need owner"}, now); err != nil {
		t.Fatal(err)
	}
	g.End(false, true, now)
	g = restoreGoal(t, g)
	for range 49 {
		g.End(false, false, now)
	}
	if g.Status != "paused" || g.Ready || g.Empty != 0 {
		t.Fatalf("after interruption and unrelated turns: %+v", g)
	}
}

func TestInvalidWaitLeavesGoalActive(t *testing.T) {
	now := time.Unix(100, 0)
	for _, at := range []string{"tomorrow", now.UTC().Format(time.RFC3339), "1970-01-01T00:00:00Z"} {
		g := startGoal(t, now)
		c := goal.Command{Status: "waiting", Dependency: "child", ReconsiderAt: at, Progress: "build"}
		if err := g.Report(c, now); err == nil {
			t.Errorf("accepted reconsiderAt %q", at)
		}
		if g.Status != "active" || g.Dependency != "" || g.Progress != "" || g.Revision != 1 {
			t.Fatalf("invalid wait changed state: %+v", g)
		}
	}
}

func TestWakeBeforeTurnEnds(t *testing.T) {
	now := time.Unix(100, 0)
	g := startGoal(t, now)
	at := now.Add(time.Hour)
	wait := goal.Command{
		Status: "waiting", Dependency: "child", ReconsiderAt: at.UTC().Format(time.RFC3339), Evidence: "compiled",
	}
	if err := g.Report(wait, now); err != nil {
		t.Fatal(err)
	}
	const reason = "child completed"
	if !g.Wake(reason, now.Add(time.Minute)) {
		t.Fatal("missed early completion")
	}
	g.End(false, false, now.Add(2*time.Minute))
	if g.Status != "active" || !g.Ready || g.Waiting != time.Minute || g.Empty != 0 || g.Reported ||
		g.Dependency != "" || !g.ReconsiderAt.IsZero() || !strings.Contains(g.Prompt(now), reason) {
		t.Fatalf("lost receipt or left timer armed: %+v", g)
	}
	revision := g.Revision
	if g.Wake("old timer", at) || g.Revision != revision {
		t.Fatal("duplicate wake after early satisfaction")
	}
}

func TestInterruptionSuspendsWait(t *testing.T) {
	now := time.Unix(100, 0)
	g := startGoal(t, now)
	at := now.Add(time.Minute)
	if err := g.Report(goal.Command{Status: "waiting", ReconsiderAt: at.UTC().Format(time.RFC3339)}, now); err != nil {
		t.Fatal(err)
	}
	g.End(false, true, now)
	if g.Wake("elapsed", at) || g.Status != "paused" || g.Ready {
		t.Fatalf("woke interrupted wait: %+v", g)
	}
	later := at.Add(time.Hour)
	if err := g.Control(goal.Command{Action: "resume"}, later); err != nil {
		t.Fatal(err)
	}
	if !g.ReconsiderAt.Equal(at) || g.Status != "waiting" || g.Ready {
		t.Fatalf("resume moved the timer: %+v", g)
	}
	if !g.Wake("elapsed", later) || g.Wake("elapsed again", later) || !g.Ready {
		t.Fatalf("expected a single continuation: %+v", g)
	}
}

func TestResumeUndatedWait(t *testing.T) {
	now := time.Unix(100, 0)
	for _, status := range []string{"paused", "blocked", "waiting"} {
		g := goal.State{ID: "g", Status: status, Dependency: "child", Until: now.Add(time.Hour)}
		g = restoreGoal(t, g)
		if !g.ReconsiderAt.IsZero() {
			t.Fatal("upgrade armed a timer without explicit resume")
		}
		if err := g.Control(goal.Command{Action: "resume"}, now); err != nil {
			t.Fatal(err)
		}
		want := now.Add(30 * time.Minute)
		if g.Status != "waiting" || g.Dependency != "child" || !g.ReconsiderAt.Equal(want) || g.Ready {
			t.Fatalf("missing bounded fallback for %s: %+v", status, g)
		}
	}
}

func TestWaitLimits(t *testing.T) {
	now := time.Unix(100, 0)
	for _, limit := range []string{"cancel", "deadline", "tokens"} {
		g := startGoal(t, now)
		g.Until = now.Add(time.Hour)
		g.TokenBudget = 100
		if err := g.Report(goal.Command{Status: "waiting", Dependency: "child"}, now); err != nil {
			t.Fatal(err)
		}
		at := g.ReconsiderAt
		switch limit {
		case "cancel":
			if err := g.Control(goal.Command{Action: "cancel"}, now); err != nil {
				t.Fatal(err)
			}
		case "deadline":
			at = g.Until
		case "tokens":
			g.Charge(100, 0, 0, now)
		}
		if g.Wake("completed", at) || g.Open() || g.Ready || !g.ReconsiderAt.IsZero() {
			t.Errorf("wait survived %s: %+v", limit, g)
		}
	}
}

func TestWakeReference(t *testing.T) {
	now := time.Unix(100, 0)
	g := startGoal(t, now)
	wait := goal.Command{Status: "waiting", WakeID: "build"}
	if err := g.Report(wait, now); err == nil {
		t.Fatal("accepted unbounded wake")
	}
	wait.ReconsiderAt = now.Add(time.Hour).UTC().Format(time.RFC3339)
	blank := wait
	blank.WakeID = " \t"
	if err := g.Report(blank, now); err == nil {
		t.Fatal("accepted blank wake ID")
	}
	wait.Dependency = "child"
	if err := g.Report(wait, now); err == nil {
		t.Fatal("accepted ambiguous wake")
	}
	wait.Dependency = ""
	if err := g.Report(wait, now); err != nil {
		t.Fatal(err)
	}
	g.End(false, false, now)
	if g.WakeID != wait.WakeID || g.Ready || g.Empty != 1 {
		t.Fatalf("unexpected pending wake: %+v", g)
	}
	if !g.Wake("build passed", now) || g.WakeID != "" || !g.ReconsiderAt.IsZero() {
		t.Fatalf("result left a pending wake: %+v", g)
	}
}

func TestWaitIsNotRenewed(t *testing.T) {
	now := time.Unix(100, 0)
	g := startGoal(t, now)
	g.Until = now.Add(time.Hour)
	if err := g.Report(goal.Command{Status: "waiting", Dependency: "child"}, now); err != nil {
		t.Fatal(err)
	}
	g.End(false, false, now)
	at := now.Add(30 * time.Minute)
	extend := goal.Command{Action: "extend", Spec: goal.Spec{Duration: "1h"}}
	if err := g.Control(extend, now); err != nil {
		t.Fatal(err)
	}
	if err := g.Control(goal.Command{Action: "resume"}, now); err == nil {
		t.Fatal("accepted resume on a dated wait")
	}
	if err := g.Control(goal.Command{Action: "pause"}, now); err != nil {
		t.Fatal(err)
	}
	if g.Wake("child done", at) {
		t.Fatal("completion woke a paused goal")
	}
	if err := g.Control(goal.Command{Action: "resume"}, at); err != nil {
		t.Fatal(err)
	}
	if !g.ReconsiderAt.Equal(at) || !g.Wake("child done", at) || g.Wake("time reached", at) {
		t.Fatalf("expected one wake at original time: %+v", g)
	}
}

func TestProgressAfterWake(t *testing.T) {
	now := time.Unix(100, 0)
	g := startGoal(t, now)
	if err := g.Report(goal.Command{Status: "waiting", Dependency: "child"}, now); err != nil {
		t.Fatal(err)
	}
	g.End(false, false, now)
	if !g.Wake("child passed", now) {
		t.Fatal("missed completion")
	}
	g.Ready = false // continuation delivered
	if err := g.Report(goal.Command{Progress: "reviewed child result"}, now); err != nil {
		t.Fatal(err)
	}
	g.End(false, false, now)
	if !g.Ready || g.Status != "active" || g.Empty != 0 {
		t.Fatalf("productive turn did not continue: %+v", g)
	}
	if err := g.Report(goal.Command{Status: "complete"}, now); err == nil {
		t.Fatal("completed without evidence")
	}
	if err := g.Report(goal.Command{Status: "complete", Evidence: "build passed"}, now); err != nil {
		t.Fatal(err)
	}
	g.End(false, false, now)
	if g.Open() || g.Ready || g.Wake("late timer", now.Add(time.Hour)) {
		t.Fatal("completion left work ready")
	}
}
