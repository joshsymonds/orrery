package enginehost

import (
	"errors"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestGoalRecordedDispatch(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	const id = "dispatch"
	addSessions(t, db, id)
	ctx := t.Context()
	now := time.Unix(100, 0)
	c := Goals{DB: db}
	var g goal.State
	if err := g.Set(id, goalOwner, goal.Spec{Objective: "check"}, now); err != nil {
		t.Fatal(err)
	}
	if err := c.save(ctx, &g, 0); err != nil {
		t.Fatal(err)
	}
	// Stop after the prompt is committed but before the Goal's receipt is saved.
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.EnginePrompt{
			ID:       id,
			Sender:   store.PromptSenderCron,
			Text:     "check",
			PromptID: nextGoalPrompt(&g),
			WriteID:  "write",
		},
		store.EngineTurnEnded{ID: id, Answered: []string{"write"}},
	}, now); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		restored, err := c.load(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if err = c.observe(ctx, &restored, now); err != nil {
			t.Fatal(err)
		}
		if !restored.Ready || restored.Continuations != 1 || nextGoalPrompt(&restored) == nextGoalPrompt(&g) {
			t.Fatalf("lost receipt %+v", restored)
		}
	}
}

func TestGoalCronHold(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	const id = "watchdog"
	addSessions(t, db, id)
	ctx := t.Context()
	now := time.Unix(100, 0)
	c := Goals{DB: db}
	var g goal.State
	if err := g.Set(id, goalOwner, goal.Spec{Objective: "check"}, now); err != nil {
		t.Fatal(err)
	}
	g.Change(goalWaiting, "child", now)
	g.Dependency = "child"
	if err := c.save(ctx, &g, 0); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"cron:watch", "step:independent"} {
		skip, err := c.Absorb(ctx, DeliverRequest{ID: id, PromptID: key}, key == "cron:watch")
		if skip || !errors.Is(err, ErrSessionBusy) {
			t.Fatalf("%s lost %v %v", key, skip, err)
		}
	}
	version := g.Revision
	g.Change(goalCancelled, "stop", now)
	if err := c.save(ctx, &g, version); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"cron:watch", "step:independent"} {
		skip, err := c.Absorb(ctx, DeliverRequest{ID: id, PromptID: key}, key == "cron:watch")
		if skip || err != nil {
			t.Fatalf("%s still held %v %v", key, skip, err)
		}
	}
}
