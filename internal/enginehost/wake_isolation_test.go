package enginehost

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

func TestInterruptedGoalOrdinary49(t *testing.T) {
	t.Parallel()
	db, path := openStore(t)
	const id = "returned"
	ctx := t.Context()
	now := fixedClock()
	addSessions(t, db, id)
	c := Goals{DB: db}
	// Complete the one-time upgrade before any ordinary ends can be held as old debt.
	if err := c.PrepareWakes(ctx); err != nil {
		t.Fatal(err)
	}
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

	caller := store.Caller{Session: id}
	want := make([]string, 49)
	ops := make([]store.EngineOp, 0, 3*len(want))
	for i := range want {
		step := fmt.Sprintf("ordinary-%02d", i)
		want[i] = step
		ops = append(ops,
			store.StepAdd{ID: step, Agent: "research", Prompt: "check", Caller: caller},
			store.StepReturn{ID: step, Result: "green"},
			store.StepEnd{ID: step, End: "done", Status: "passed", Reason: "checks passed"},
		)
	}
	if err := db.ApplyEngine(ctx, ops, now); err != nil {
		t.Fatal(err)
	}

	// Record a started prompt so a fresh Goals sees the receipt on replay.
	var calls []DeliverRequest
	deliver := func(ctx context.Context, r DeliverRequest) error {
		calls = append(calls, r)
		return db.ApplyEngine(ctx, []store.EngineOp{
			store.EnginePrompt{
				ID: r.ID, Sender: store.PromptSenderEvent, Text: r.Text, PromptID: r.PromptID, WriteID: r.PromptID,
			},
			store.EnginePromptState{ID: r.ID, WriteID: r.PromptID, State: store.PromptStarted},
		}, now)
	}
	pass := func(wantCalls int) {
		t.Helper()
		restarted := Goals{DB: db, Wake: func() {}, DeliverEvent: deliver}
		sender := deliverSender(t, db, deliver)
		events := StepEndEvents{Store: db, Sender: sender, Goals: func() *Goals { return &restarted }}
		if err := events.Pass(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := restarted.passWakes(ctx, now); err != nil {
			t.Fatal(err)
		}
		after, err := restarted.load(ctx, id)
		if err != nil || after.Status != "paused" || after.Continuations != 0 {
			t.Fatalf("goal after owner return %+v, %v", after, err)
		}
		if len(calls) != wantCalls {
			t.Fatalf("delivered %d prompts, want %d", len(calls), wantCalls)
		}
	}
	pass(1)
	pass(1)
	key, ok := strings.CutPrefix(calls[0].PromptID, "digest:")
	if !ok || calls[0].ID != id {
		t.Fatalf("expected digest for %s, got %+v", id, calls[0])
	}
	digest, err := c.readWake(ctx, id, wakeDigest, key)
	if err != nil || digest == nil {
		t.Fatalf("digest %s: %+v, %v", key, digest, err)
	}
	if len(digest.Steps) != len(want) || len(digest.Results) != len(want) {
		t.Fatalf("digest has %d steps and %d results, want %d each", len(digest.Steps), len(digest.Results), len(want))
	}
	refs := make([]string, len(digest.Results))
	for i, result := range digest.Results {
		if !result.Terminal || !result.Success {
			t.Fatalf("unexpected result %+v", result)
		}
		refs[i] = result.Ref
	}
	slices.Sort(digest.Steps)
	slices.Sort(refs)
	for i, step := range want {
		if digest.Steps[i] != step || refs[i] != "step:"+step {
			t.Fatalf("digest has step %q and result %q, want both for %s", digest.Steps[i], refs[i], step)
		}
	}

	// Lose one member's mark after the automatic digest has settled.
	pgtest.Exec(t, openStoreDB(t, path), "DELETE FROM caller_events WHERE session=$1 AND event=$2", id, refs[0])
	if owed, err := db.OwedStepEnds(ctx); err != nil || len(owed) != 1 || owed[0].Step.Event != refs[0] {
		t.Fatalf("before repair of %s, owed %v, err %v", refs[0], owed, err)
	}
	restarted := Goals{DB: db}
	if err := restarted.PrepareWakes(ctx); err != nil {
		t.Fatal(err)
	}
	pass(1)

	addEndedCallerStep(t, db, caller, "green")
	pass(2)
	pass(2)
	if calls[1].ID != id || calls[1].PromptID != callerStepEvent || calls[1].Text != wantStepEndBlock("green") {
		t.Fatalf("individual end %+v", calls[1])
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
