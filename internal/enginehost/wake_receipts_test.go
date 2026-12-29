package enginehost

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/wake"
)

func TestWakePriorStepBatch(t *testing.T) {
	t.Parallel()
	opt, count := storetest.Counting()
	db, path := openStore(t, opt)
	ctx, now := t.Context(), fixedClock()
	const actor = "caller"
	const ends = 100
	ops := []store.EngineOp{store.EngineAdd{ID: actor, ManagedGoals: true}}
	// The first and last prompts committed before their caller marks were lost.
	prior := []string{"prior-1", "prior-1000"}
	for _, id := range prior {
		ops = append(ops,
			store.StepAdd{ID: id, Caller: store.Caller{Session: actor}},
			store.StepEnd{ID: id, End: "done"},
		)
	}
	want := make([]string, 0, ends)
	for i := range ends {
		id := fmt.Sprintf("fresh-%02d", i)
		want = append(want, id)
		ops = append(ops,
			store.StepAdd{ID: id, Caller: store.Caller{Session: actor}},
			store.StepEnd{ID: id, End: "done"},
		)
	}
	if err := db.ApplyEngine(ctx, ops, now); err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, openStoreDB(t, path), `
		INSERT INTO events (session_id, kind, at, payload, write_id)
		SELECT $1, 'engine_prompt', $2,
		       json_build_object('promptId', 'step:prior-' || i, 'sender', 'event', 'text', 'prior')::text,
		       'prior-' || i FROM generate_series(1, 1000) AS i`, actor, now.Unix())
	c := &Goals{DB: db, Wake: func() {}}
	events := StepEndEvents{Store: db, Goals: func() *Goals { return c }}
	if err := events.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	ws, err := c.openWakes(ctx)
	if err != nil || len(ws) != 1 || ws[0].Kind != wakeDigest || !slices.Equal(ws[0].Steps, want) {
		t.Fatalf("want one digest of all fresh steps, got %+v, %v", ws, err)
	}
	if single, batch := count.Reads("WakeReceipt"), count.Reads("PriorStepWrites"); single != 0 || batch != 1 {
		t.Fatalf("prior prompt history scans: %d individual, %d batched, want 0 and 1", single, batch)
	}
	for _, id := range prior {
		if marked, e := db.CallerEventMarked(ctx, "step:"+id, actor); e != nil || !marked {
			t.Fatalf("lost prior receipt %s: marked %t, error %v", id, marked, e)
		}
	}
	if n := count.Reads("GetGoal"); n > 1 {
		t.Fatalf("one caller without a Goal took %d individual Goal reads", n)
	}
}

func TestWakeDigestGoalBatch(t *testing.T) {
	t.Parallel()
	opt, count := storetest.Counting()
	db, _ := openStore(t, opt)
	ctx, now := t.Context(), fixedClock()
	const actor = "caller"
	addSessions(t, db, actor, "current", "retired")
	ops := []store.EngineOp{
		store.GoalWrite{ID: actor, Version: 1, Active: true, Data: []byte(
			`{"id":"live","status":"waiting","dependency":"held","received":["seen"]}`)},
		store.GoalWrite{ID: "current", Version: 1, Data: []byte(`{"parent":"live"}`)},
		store.GoalWrite{ID: "retired", Version: 1, Data: []byte(`{"parent":"old"}`)},
	}
	for _, id := range []string{"held", "seen", "retired", "current", "independent"} {
		ops = append(ops,
			store.StepAdd{ID: id, Caller: store.Caller{Session: actor}},
			store.StepEnd{ID: id, End: "done"},
		)
	}
	if err := db.ApplyEngine(ctx, ops, now); err != nil {
		t.Fatal(err)
	}
	c := &Goals{DB: db, Wake: func() {}}
	events := StepEndEvents{Store: db, Goals: func() *Goals { return c }}
	if err := events.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	ws, err := c.openWakes(ctx)
	want := []string{"current", "independent"}
	if err != nil || len(ws) != 1 || ws[0].Kind != wakeDigest || !slices.Equal(ws[0].Steps, want) {
		t.Fatalf("want digest of %v, got %+v, %v", want, ws, err)
	}
	if owed, e := db.OwedStepEnds(ctx); e != nil || len(owed) != 0 {
		t.Fatalf("unmarked ends %+v, error %v", owed, e)
	}
	if n := count.Reads("GetGoal"); n > 1 {
		t.Fatalf("one caller with child Goals took %d individual Goal reads", n)
	}
}

func TestWakePriorStepDiscard(t *testing.T) {
	t.Parallel()
	for _, settled := range []bool{false, true} {
		t.Run(fmt.Sprintf("settled=%t", settled), func(t *testing.T) {
			t.Parallel()
			testWakePriorStepDiscard(t, settled)
		})
	}
}

func testWakePriorStepDiscard(t *testing.T, settled bool) {
	t.Helper()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const actor = "caller"
	apply := func(ops ...store.EngineOp) {
		t.Helper()
		if err := db.ApplyEngine(ctx, ops, now); err != nil {
			t.Fatal(err)
		}
	}
	apply(store.EngineAdd{ID: actor, ManagedGoals: true},
		store.StepAdd{ID: "a", Caller: store.Caller{Session: actor}},
		store.StepAdd{ID: "b", Caller: store.Caller{Session: actor}},
		store.StepEnd{ID: "a", End: "done"})
	var sent []string
	deliver := func(_ context.Context, r DeliverRequest) error {
		sent = append(sent, r.PromptID)
		write := fmt.Sprint(len(sent))
		apply(store.EnginePrompt{
			ID: actor, PromptID: r.PromptID, WriteID: write, Text: r.Text, Sender: store.PromptSenderEvent,
		}, store.EnginePromptState{ID: actor, WriteID: write, State: store.PromptQueued})
		return nil
	}
	c := &Goals{DB: db, Wake: func() {}, DeliverEvent: deliver}
	events := StepEndEvents{Store: db, Goals: func() *Goals { return c }, Sender: deliverSender(t, db, deliver)}
	if err := events.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	req := wake.Request{ID: "both", Mode: "all", Steps: []string{"a", "b"}}
	if _, err := c.registerWake(ctx, actor, req, now); err != nil {
		t.Fatal(err)
	}
	apply(store.StepEnd{ID: "b", End: "done"})
	if _, err := c.passWakes(ctx, now); err != nil {
		t.Fatal(err)
	}
	discard := store.EnginePromptState{ID: actor, WriteID: "1", State: store.PromptDiscarded}
	start := store.EnginePromptState{ID: actor, WriteID: "2", State: store.PromptStarted}
	if settled {
		apply(start)
		if _, err := c.passWakes(ctx, now); err != nil {
			t.Fatal(err)
		}
		apply(discard)
	} else {
		apply(discard, start)
	}
	if err := events.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sent, []string{"step:a", "wake:both"}) {
		t.Fatalf("deliveries after discard %v", sent)
	}
}
