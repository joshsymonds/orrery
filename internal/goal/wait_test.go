package goal_test

import (
	"encoding/json"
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

func TestWaitSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	for name, input := range map[string]string{
		"step":   `{"status":"waiting","dependency":"child","reconsiderAt":"2026-12-28T10:27:00Z"}`,
		"timer":  `{"status":"waiting","reconsiderAt":"2026-12-28T10:27:00Z"}`,
		"legacy": `{"status":"waiting","dependency":"child"}`,
	} {
		t.Run(name, func(t *testing.T) {
			g := startGoal(t, now)
			var c goal.Command
			if err := json.Unmarshal([]byte(input), &c); err != nil {
				t.Fatal(err)
			}
			if err := g.Report(c, now); err != nil {
				t.Fatal(err)
			}
			snapshot, err := json.Marshal(g)
			if err != nil {
				t.Fatal(err)
			}
			var saved struct {
				ReconsiderAt time.Time `json:"reconsiderAt"`
			}
			if err := json.Unmarshal(snapshot, &saved); err != nil {
				t.Fatal(err)
			}
			if !saved.ReconsiderAt.After(now) || name != "legacy" && !saved.ReconsiderAt.Equal(now.Add(27*time.Minute)) {
				t.Fatalf("saved reconsideration time %v", saved.ReconsiderAt)
			}
		})
	}
}

func TestUnchangedWaitBlocks(t *testing.T) {
	now := time.Unix(100, 0)
	g := startGoal(t, now)
	wait := goal.Command{Status: "waiting", Dependency: "child", Progress: "started build"}
	for turn := range 4 {
		if turn > 0 {
			g.Change("active", "build still running", now)
		}
		if err := g.Report(wait, now); err != nil {
			t.Fatal(err)
		}
		g.End(false, false, now)
		if turn < 3 && g.Status != "waiting" {
			t.Fatalf("stopped early at turn %d: %s", turn, g.Status)
		}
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
	for range 49 {
		g.End(false, false, now)
	}
	if g.Status != "paused" || g.Ready || g.Empty != 0 {
		t.Fatalf("after interruption and unrelated turns: %+v", g)
	}
}
