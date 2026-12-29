package enginehost

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestInterruptedGoalOrdinary49(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	const id = "returned"
	ctx := t.Context()
	now := fixedClock()
	addSessions(t, db, id)
	c := Goals{DB: db}
	var g goal.State
	if err := g.Set(id, goalOwner, goal.Spec{Objective: "blocked work"}, now); err != nil {
		t.Fatal(err)
	}
	g.Change("blocked", "need a decision", now)
	if err := c.save(ctx, &g, 0); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.EngineInterrupt{ID: id, Turning: true},
		store.EngineTurnEnded{ID: id, OwnerInterrupted: true},
		store.EnginePrompt{
			ID:       id,
			Sender:   store.PromptSenderOwner,
			Text:     "ordinary work",
			WriteID:  "owner",
			PromptID: "returned",
		},
		store.EngineTurnEnded{ID: id, Answered: []string{"owner"}},
	}, now); err != nil {
		t.Fatal(err)
	}
	version := g.Revision
	if err := c.observe(ctx, &g, now); err != nil {
		t.Fatal(err)
	}
	if err := c.save(ctx, &g, version); err != nil {
		t.Fatal(err)
	}
	for i := range 49 {
		endCallerStep(
			t,
			db,
			store.StepAdd{
				ID:     fmt.Sprintf("ordinary-%02d", i),
				Agent:  "research",
				Prompt: "check",
				Caller: store.Caller{Session: id},
			},
			"green",
		)
	}
	seen := map[string]int{}
	for range 2 {
		restarted := Goals{DB: db}
		sender := NewCallerSender(
			CallerSenderConfig{Store: db, Deliver: func(ctx context.Context, r DeliverRequest) error {
				if skip, err := restarted.Absorb(ctx, r, false); skip || err != nil {
					return err
				}
				seen[r.PromptID]++
				return nil
			}},
		)
		passStep(t, stepEndPass(sender, db))
		after, err := restarted.load(ctx, id)
		if err != nil || after.Status != "paused" || after.Continuations != 0 {
			t.Fatalf("goal after owner return %+v, %v", after, err)
		}
		if len(seen) != 49 {
			t.Fatalf("delivered %d/49 unrelated ends", len(seen))
		}
		for k, n := range seen {
			if n != 1 {
				t.Fatalf("%s delivered %d times", k, n)
			}
		}
	}
}

func TestGoalDependencyReconsider(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx := t.Context()
	const id = "sleeping"
	addSessions(t, db, id)
	now := fixedClock()
	c := Goals{DB: db}
	if err := db.ApplyEngine(
		ctx,
		[]store.EngineOp{
			store.StepAdd{ID: "child", Agent: "research", Prompt: "work", Caller: store.Caller{Session: id}},
		},
		now,
	); err != nil {
		t.Fatal(err)
	}
	var g goal.State
	if err := g.Set(id, goalOwner, goal.Spec{Objective: "test"}, now); err != nil {
		t.Fatal(err)
	}
	if err := c.report(
		ctx,
		&g,
		id,
		goal.Command{Session: id, Status: "waiting", Dependency: "child"},
		now,
	); err != nil {
		t.Fatal(err)
	}
	if err := c.save(ctx, &g, 0); err != nil {
		t.Fatal(err)
	}
	restored, err := c.load(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.receive(
		ctx,
		&restored,
		g.ReconsiderAt,
	); err != nil || !restored.Ready || !strings.Contains(restored.Reason, "child") ||
		!strings.Contains(restored.Reason, "running") {
		t.Fatalf("reconsideration %+v err %v", restored, err)
	}
}

func TestWakeUpgradeDebt(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openStore(t)
	const id = "paused"
	now := fixedClock()
	addSessions(t, db, id)
	c := Goals{DB: db}
	var g goal.State
	if err := g.Set(id, goalOwner, goal.Spec{Objective: "paused"}, now); err != nil {
		t.Fatal(err)
	}
	g.Change("paused", "interrupted", now)
	if err := c.save(ctx, &g, 0); err != nil {
		t.Fatal(err)
	}
	end := func(step string) {
		endCallerStep(
			t,
			db,
			store.StepAdd{ID: step, Caller: store.Caller{Session: id}, Prompt: "check", Agent: "research"},
			"result",
		)
	}
	end("stranded")
	if err := c.PrepareWakes(ctx); err != nil {
		t.Fatal(err)
	}
	end("fresh")
	restarted := Goals{DB: db}
	if err := restarted.PrepareWakes(ctx); err != nil {
		t.Fatal(err)
	}
	debt, err := restarted.readWake(ctx, id, wakeRecovery, wakeRecovery)
	if err != nil || debt == nil || len(debt.Steps) != 1 || debt.Steps[0] != "stranded" {
		t.Fatalf("recovery %+v %v", debt, err)
	}
	if open, e := restarted.openWakes(ctx); e != nil || len(open) > 0 {
		t.Fatalf("unsolicited delivery %v %v", open, e)
	}
	if owed, e := db.OwedStepEnds(ctx); e != nil || len(owed) != 1 || owed[0].Step.ID != "fresh" {
		t.Fatalf("owed %v %v", owed, e)
	}
}
