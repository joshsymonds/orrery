package enginehost

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/wake"
)

func TestWakePriorStepBatch(t *testing.T) {
	t.Parallel()
	opt, count := storetest.Counting()
	db, _ := openStore(t, opt)
	ctx, now := t.Context(), fixedClock()
	const actor = "caller"
	const history, ends = 1000, 100
	ops := make([]store.EngineOp, 0, 1+history+2*ends)
	ops = append(ops, store.EngineAdd{ID: actor, ManagedGoals: true})
	for i := range history {
		id := fmt.Sprintf("prior-%d", i)
		ops = append(ops, store.EnginePrompt{
			ID: actor, PromptID: "step:" + id, WriteID: id, Sender: store.PromptSenderEvent, Text: "prior",
		})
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
