package enginehost

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/protocol"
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
	// The first and last prompts committed before their caller marks were lost.
	prior := []string{"prior-1", "prior-1000"}
	want := make([]string, ends)
	for i := range want {
		want[i] = fmt.Sprintf("fresh-%02d", i)
	}
	ops := make([]store.EngineOp, 0, 1+2*(len(prior)+ends))
	ops = append(ops, store.EngineAdd{ID: actor, ManagedGoals: true})
	for _, id := range slices.Concat(prior, want) {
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
	if single, batch := count.Reads("GetGoal"), count.Reads("GoalSnapshots"); single != 0 || batch != 1 {
		t.Fatalf("Goal reads without a caller Goal: %d individual, %d batched, want 0 and 1", single, batch)
	}
}

func TestWakeDigestGoalBatch(t *testing.T) {
	t.Parallel()
	opt, count := storetest.Counting()
	db, _ := openStore(t, opt)
	ctx, now := t.Context(), fixedClock()
	const actor = "caller"
	addSessions(t, db, actor, "current", "retired")
	ids := []string{"held", "seen", "retired", "current", "independent"}
	ops := make([]store.EngineOp, 0, 3+2*len(ids))
	ops = append(ops,
		store.GoalWrite{ID: actor, Version: 1, Active: true, Data: []byte(
			`{"id":"live","status":"waiting","dependency":"held","received":["seen"]}`)},
		store.GoalWrite{ID: "current", Version: 1, Data: []byte(`{"parent":"live"}`)},
		store.GoalWrite{ID: "retired", Version: 1, Data: []byte(`{"parent":"old"}`)},
	)
	for _, id := range ids {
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
	if single, batch := count.Reads("GetGoal"), count.Reads("GoalSnapshots"); single != 0 || batch != 2 {
		t.Fatalf("Goal reads with child Goals: %d individual, %d batched, want 0 and 2", single, batch)
	}
}

func TestWakeDigestCallerBoundaries(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	allowed := protocol.NewDeliverySession("Director")
	closed := protocol.NewDeliverySession("Director")
	addSessions(t, db, "owner", "child", allowed, closed)
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.GoalWrite{ID: "owner", Version: 1, Data: []byte(`{"id":"ended","status":"cancelled"}`)},
		store.GoalWrite{ID: "child", Version: 1, Data: []byte(`{"parent":"ended"}`)},
	}, now); err != nil {
		t.Fatal(err)
	}
	c := Goals{DB: db, Steps: &Steps{deliveryAllowed: func(_ context.Context, actor string) bool {
		return actor == allowed
	}}}
	actors := map[string]string{"child": "owner", "plain": "owner", "live": allowed, "expired": closed}
	rows := make([]store.OwedStepEnd, 0, len(actors))
	for id, actor := range actors {
		rows = append(rows, store.OwedStepEnd{
			Caller: store.CallerSession{ID: actor, Kind: store.KindEngine},
			Step:   store.PendingStep{ID: id, Event: "step:" + id},
		})
	}
	absorbed, err := c.absorbedSteps(ctx, rows)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		req := DeliverRequest{ID: row.Caller.ID, PromptID: row.Step.Event}
		skip, e := c.Absorb(ctx, req, false)
		if e != nil || skip != absorbed[row.Step.ID] {
			t.Errorf("%s: batched %t, individual %t, error %v", row.Step.ID, absorbed[row.Step.ID], skip, e)
		}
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
