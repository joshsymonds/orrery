package enginehost

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
	"github.com/joshsymonds/orrery/internal/wake"
)

func TestWakeAggregateReplay(t *testing.T) {
	t.Parallel()
	db, path := openStore(t)
	ctx := t.Context()
	const actor = "caller"
	now := fixedClock()
	var calls []DeliverRequest
	create := func() *Goals {
		return &Goals{DB: db, Wake: func() {}, DeliverEvent: func(ctx context.Context, r DeliverRequest) error {
			calls = append(calls, r)
			return db.ApplyEngine(
				ctx,
				[]store.EngineOp{
					store.EnginePrompt{
						ID:       actor,
						Text:     r.Text,
						Sender:   store.PromptSenderEvent,
						PromptID: r.PromptID,
						WriteID:  fmt.Sprint(len(calls)),
					},
				},
				now,
			)
		}}
	}
	c := create()
	payload := func(id string) string { return id + strings.Repeat("x", 4096) }
	req := wake.Request{ID: "all", Mode: "all"}
	ops := make([]store.EngineOp, 0, 301)
	ops = append(ops, store.EngineAdd{ID: actor, ManagedGoals: true})
	for i := range 100 {
		id := fmt.Sprintf("result-%03d", i)
		req.Steps = append(req.Steps, id)
		ops = append(
			ops,
			store.StepAdd{ID: id, Agent: "research", Prompt: "check", Caller: store.Caller{Session: actor}},
			store.StepReturn{ID: id, Result: payload(id)},
			store.StepEnd{ID: id, End: "done", Status: "passed"},
		)
	}
	if err := db.ApplyEngine(ctx, ops, now); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := c.registerWake(ctx, actor, req, now); err != nil {
			t.Fatal(err)
		}
		c = create()
		if _, err := c.passWakes(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	if len(calls) != 1 || len(calls[0].Text) > store.StepEndBlockCap || !strings.Contains(calls[0].Text, "100") {
		t.Fatalf("digest %+v", calls)
	}
	if err := db.ApplyEngine(
		ctx,
		[]store.EngineOp{store.EnginePromptState{ID: actor, WriteID: "1", State: store.PromptDiscarded}},
		now,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := create().passWakes(ctx, now); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || calls[1] != calls[0] {
		t.Fatalf("after discard %+v", calls)
	}
	if err := db.ApplyEngine(
		ctx,
		[]store.EngineOp{store.EnginePromptState{ID: actor, WriteID: "2", State: store.PromptStarted}},
		now,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := create().passWakes(ctx, now); err != nil {
		t.Fatal(err)
	}
	if owed, err := db.OwedStepEnds(ctx); err != nil || len(owed) != 0 || len(calls) != 2 {
		t.Fatalf("owed %d calls %d err %v", len(owed), len(calls), err)
	}
	// A crash with a missing per-result mark must not turn consumed work
	// back into an ordinary single-step prompt after restart.
	raw := openStoreDB(t, path)
	if _, err := pgtest.ExecContext(
		ctx, raw,
		"DELETE FROM caller_events WHERE session=$1 AND event=$2",
		actor,
		"step:"+req.Steps[0],
	); err != nil {
		t.Fatal(err)
	}
	if err := create().PrepareWakes(ctx); err != nil {
		t.Fatal(err)
	}
	if owed, err := db.OwedStepEnds(ctx); err != nil || len(owed) != 0 {
		t.Fatalf("after lost mark %v %v", owed, err)
	}
	rows, err := raw.QueryContext(ctx, "SELECT id,result FROM steps WHERE caller=$1 ORDER BY id", actor)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for _, want := range req.Steps {
		var id, result string
		if !rows.Next() || rows.Scan(&id, &result) != nil || id != want || result != payload(want) {
			t.Fatalf("wrong result for %s", want)
		}
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatalf("unexpected results: %v", rows.Err())
	}
	for _, id := range []string{req.Steps[0], req.Steps[len(req.Steps)-1]} {
		if row, err := db.Step(ctx, id); err != nil || row.Result != payload(id) {
			t.Fatalf("result %s %v", id, err)
		}
	}
}

func TestWakeCommandCoverage(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx := t.Context()
	addSessions(t, db, "caller")
	now := fixedClock()
	states := map[string]string{"a": "failed", "b": "running", "c": "passed"}
	var texts []string
	c := Goals{
		DB:      db,
		Wake:    func() {},
		Command: func(_ context.Context, _, op string) (string, time.Time, error) { return states[op], time.Time{}, nil },
		DeliverEvent: func(ctx context.Context, r DeliverRequest) error {
			texts = append(texts, r.Text)
			return db.ApplyEngine(
				ctx,
				[]store.EngineOp{
					store.EnginePrompt{
						ID:       r.ID,
						Text:     r.Text,
						PromptID: r.PromptID,
						WriteID:  r.PromptID,
						Sender:   store.PromptSenderEvent,
					},
				},
				now,
			)
		},
	}
	for op := range states {
		if err := c.CommandPending(ctx, "caller", op); err != nil {
			t.Fatal(err)
		}
	}
	r := wake.Request{
		ID:       "either",
		Commands: []string{"a", "b"},
		Outcome:  "success",
		At:       now.Add(time.Hour).Format(time.RFC3339),
	}
	if _, err := c.registerWake(ctx, "caller", r, now); err != nil {
		t.Fatal(err)
	}
	if due, err := c.passWakes(
		ctx,
		now,
	); err != nil || !due.Equal(now.Add(time.Hour)) || len(texts) != 1 ||
		!strings.Contains(texts[0], "command:c") {
		t.Fatalf("due %v %v calls %v", due, err, texts)
	}
	if _, err := c.cancelWake(ctx, "caller", r.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := c.passWakes(ctx, now); err != nil || len(texts) != 2 || !strings.Contains(texts[1], "command:a") {
		t.Fatalf("cancel %v calls %v", err, texts)
	}
}
