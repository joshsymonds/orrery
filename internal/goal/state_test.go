package goal_test

import (
	"github.com/joshsymonds/orrery/internal/goal"
	"testing"
	"time"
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
