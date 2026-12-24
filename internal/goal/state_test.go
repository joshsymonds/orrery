package goal_test

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/goal"
)

func TestBudget(t *testing.T) {
	now := time.Unix(100, 0)
	var g goal.State
	err := g.Set("session", "owner", goal.Spec{Objective: "check", Duration: "2h", TokenBudget: 100}, now)
	if err != nil {
		t.Fatal(err)
	}
	g.Change("waiting", "child", now.Add(time.Minute))
	g.Change("active", "receipt", now.Add(time.Hour))
	g.Charge(50, 30, 20, now.Add(time.Hour))
	if g.Status != "limited" || g.Tokens != 100 || g.Waiting != 59*time.Minute || g.Working != time.Minute {
		t.Fatalf("%+v", g)
	}
}

func TestWindow(t *testing.T) {
	start := time.Unix(100, 0)
	var g goal.State
	if err := g.Set(
		"test",
		"owner",
		goal.Spec{Objective: "test", Duration: "2h", Deadline: start.Add(time.Hour).UTC().Format(time.RFC3339)},
		start,
	); err != nil {
		t.Fatal(err)
	}
	g.End(true, false, start.Add(time.Minute))
	if g.Status != "blocked" || g.Ready {
		t.Fatal(g.Status)
	}
	if err := g.Control(goal.Command{Action: "resume"}, start.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	g.End(false, true, start.Add(3*time.Minute))
	if g.Status != "paused" {
		t.Fatal(g.Status)
	}
	if !g.Expire(start.Add(2*time.Hour)) || g.Status != "limited" || g.Updated != start.Add(time.Hour).UTC() {
		t.Fatal(g)
	}
	if err := g.Control(goal.Command{Action: "resume"}, start.Add(3*time.Hour)); err == nil {
		t.Fatal("renewal")
	}
}
