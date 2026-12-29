package enginehost

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/wake"
)

func TestWakeStaggeredAggregate(t *testing.T) {
	t.Parallel()
	opt, calls := storetest.Counting()
	db, _ := openStore(t, opt)
	ctx, now := t.Context(), fixedClock()
	const actor = "caller"
	addSessions(t, db, actor)
	req := wake.Request{ID: "research", Mode: "all", OrBlocked: true}
	const count = 32
	ops := make([]store.EngineOp, 0, count)
	for i := range count {
		id := fmt.Sprintf("child-%02d", count-i)
		req.Steps = append(req.Steps, id)
		ops = append(ops, store.StepAdd{ID: id, Caller: store.Caller{Session: actor}})
	}
	if err := db.ApplyEngine(ctx, ops, now); err != nil {
		t.Fatal(err)
	}
	sent := 0
	create := func() *Goals {
		return &Goals{DB: db, Wake: func() {}, DeliverEvent: func(ctx context.Context, r DeliverRequest) error {
			sent++
			return startWakePrompt(ctx, db, r, now)
		}}
	}
	c := create()
	if _, err := c.registerWake(ctx, actor, req, now); err != nil {
		t.Fatal(err)
	}
	for i, id := range req.Steps {
		now = now.Add(time.Millisecond)
		if err := db.ApplyEngine(ctx, []store.EngineOp{store.StepEnd{ID: id, End: "done"}}, now); err != nil {
			t.Fatal(err)
		}
		if _, err := c.passWakes(ctx, now); err != nil {
			t.Fatal(err)
		}
		if i == len(req.Steps)/2 {
			// Inspect with an empty scheduler cache, then continue after restart.
			c = create()
			view, err := c.inspectWake(ctx, actor, req.ID)
			if err != nil {
				t.Fatal(err)
			}
			pending, ok := view.(wakeView)
			if !ok || pending.Status != wakePending {
				t.Fatalf("expected pending inspection, got %+v", view)
			}
			checkAggregate(t, pending, req, i+1)
		}
		if i == len(req.Steps)-2 {
			if n := calls.WritesRunning("ReplaceSchedulingRecord"); n != 0 || sent != 0 {
				t.Errorf("pending wait had %d rewrites and %d deliveries", n, sent)
			}
		}
	}
	// Registration, one read per pass, and one inspection.
	if n := calls.Reads("WakeSteps"); n > len(req.Steps)+2 {
		t.Errorf("staggered wait made %d step queries", n)
	}
	if n := calls.Reads("GetGoal"); n != 0 {
		t.Errorf("staggered wait made %d individual Goal queries", n)
	}
	if _, err := create().passWakes(ctx, now); err != nil {
		t.Fatal(err)
	}
	w, err := create().readWake(ctx, actor, wakeExplicit, req.ID)
	if err != nil || w == nil || w.Status != wakeFired || sent != 1 {
		t.Fatalf("durable decision %+v, sent %d, error %v", w, sent, err)
	}
	checkAggregate(t, w.wakeView, req, len(req.Steps))
}

func checkAggregate(t *testing.T, view wakeView, req wake.Request, ended int) {
	t.Helper()
	if len(view.Results) != len(req.Steps) {
		t.Fatalf("got %d results for %d steps", len(view.Results), len(req.Steps))
	}
	for i, r := range view.Results {
		if i < ended {
			if !r.Terminal || !r.Success || r.Ref != "step:"+req.Steps[i] {
				t.Fatalf("completion %d = %+v", i, r)
			}
		} else if r.Terminal || r.Phase != "running" {
			t.Fatalf("still running %d = %+v", i, r)
		}
	}
}

func TestWakeAggregateChildGoal(t *testing.T) {
	t.Parallel()
	opt, calls := storetest.Counting()
	db, _ := openStore(t, opt)
	ctx, now := t.Context(), fixedClock()
	const actor = "caller"
	addSessions(t, db, actor, "held", "limited", "finished")
	req := wake.Request{
		ID: "wait", OrBlocked: true, Mode: "all",
		Steps: []string{"held", "limited", "finished"}, Commands: []string{"build"},
	}
	ops := make([]store.EngineOp, 0, 2*len(req.Steps)+2)
	for _, id := range req.Steps {
		ops = append(ops,
			store.StepAdd{ID: id, Caller: store.Caller{Session: actor}},
			store.GoalWrite{ID: id, Version: 1, Active: true, Data: []byte(`{"status":"blocked"}`)},
		)
	}
	ops = append(ops, store.StepLoop{ID: "held", Held: true}, store.StepLoop{ID: "limited", Limited: true})
	if err := db.ApplyEngine(ctx, ops, now); err != nil {
		t.Fatal(err)
	}
	phase := "running"
	c := Goals{
		DB: db, Wake: func() {},
		Command:      func(context.Context, string, string) (string, time.Time, error) { return phase, now, nil },
		DeliverEvent: func(context.Context, DeliverRequest) error { return ErrSessionBusy },
	}
	if _, err := c.registerWake(ctx, actor, req, now); err != nil {
		t.Fatal(err)
	}
	pass := func(op store.EngineOp) {
		t.Helper()
		now = now.Add(time.Millisecond)
		if err := db.ApplyEngine(ctx, []store.EngineOp{op}, now); err != nil {
			t.Fatal(err)
		}
		if _, err := c.passWakes(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	pass(store.StepEnd{ID: "finished", End: "done"})
	view, err := c.registerWake(ctx, actor, req, now)
	if err != nil || view.Status != wakePending || len(view.Results) != 4 ||
		view.Results[0].Ref != "step:finished" || !view.Results[0].Success {
		t.Fatalf("pending snapshot %+v, %v", view, err)
	}
	if n := calls.WritesRunning("ReplaceSchedulingRecord"); n != 0 {
		t.Errorf("step completion rewrote mixed wait %d times", n)
	}
	phase = "passed"
	pass(store.StepLoop{ID: "held", Held: true})
	if n := calls.WritesRunning("ReplaceSchedulingRecord"); n != 1 {
		t.Errorf("expected one command snapshot, got %d", n)
	}
	pass(store.StepLoop{ID: "held", Stage: store.StepStageTurn})
	w, err := c.readWake(ctx, actor, wakeExplicit, req.ID)
	if err != nil || w == nil || w.Status != wakeFired || w.Reason != "blocked step:held" ||
		len(w.Results) != 4 || !w.Results[2].Blocked || w.Results[2].Terminal || w.Results[3].Blocked {
		t.Fatalf("blocker decision %+v, %v", w, err)
	}
}

func TestWakeChildBlockerAfterEnd(t *testing.T) {
	t.Parallel()
	for _, end := range []store.StepEnd{
		{ID: "child", End: stepLoopEndFailed, Reason: "missing input"},
		{ID: "child", End: stepLoopEndReturned, Status: "needs_input"},
	} {
		t.Run(end.End, func(t *testing.T) {
			t.Parallel()
			testWakeChildBlockerAfterEnd(t, end)
		})
	}
}

func testWakeChildBlockerAfterEnd(t *testing.T, end store.StepEnd) {
	t.Helper()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const actor = "caller"
	addSessions(t, db, actor, end.ID)
	req := wake.Request{ID: "all", Mode: "all", OrBlocked: true, Steps: []string{end.ID, "sibling"}}
	ops := make([]store.EngineOp, 0, len(req.Steps))
	for _, id := range req.Steps {
		ops = append(ops, store.StepAdd{ID: id, Caller: store.Caller{Session: actor}})
	}
	if err := db.ApplyEngine(ctx, ops, now); err != nil {
		t.Fatal(err)
	}
	sent := 0
	create := func() *Goals {
		return &Goals{DB: db, Wake: func() {}, DeliverEvent: func(ctx context.Context, r DeliverRequest) error {
			sent++
			return startWakePrompt(ctx, db, r, now)
		}}
	}
	c := create()
	if _, err := c.registerWake(ctx, actor, req, now); err != nil {
		t.Fatal(err)
	}
	g := goal.State{ID: "g", Session: end.ID, Caller: actor}
	g.Change(goalBlocked, "missing input", now)
	if err := c.save(ctx, &g, 0); err != nil {
		t.Fatal(err)
	}
	// Both commits precede the first scheduler pass. The sibling stays open.
	now = now.Add(time.Millisecond)
	if err := db.ApplyEngine(ctx, []store.EngineOp{end}, now); err != nil {
		t.Fatal(err)
	}
	check := func(id string, count int) {
		t.Helper()
		if _, err := create().passWakes(ctx, now); err != nil {
			t.Fatal(err)
		}
		w, err := create().readWake(ctx, actor, wakeExplicit, id)
		if err != nil || w == nil || w.Status != wakeFired || !strings.HasPrefix(w.Reason, "blocked step:child") ||
			len(w.Results) == 0 || sent != count {
			t.Fatalf("wake %s = %+v, sent %d, error %v", id, w, sent, err)
		}
		if r := w.Results[0]; !r.Blocked || !r.Terminal || r.Success || r.Phase != end.End || !r.Ended.Equal(now) {
			t.Fatalf("lost blocker or checked end: %+v", r)
		}
	}
	check(req.ID, 1)
	// Retirement changes the Goal status to cancelled before a late registration.
	if _, err := c.reconcile(ctx, end.ID, now); err != nil {
		t.Fatal(err)
	}
	late := wake.Request{ID: "late", Outcome: goalBlocked, Steps: []string{end.ID}}
	if _, err := c.registerWake(ctx, actor, late, now); err != nil {
		t.Fatal(err)
	}
	check(late.ID, 2)
}

func TestWakeChildBlockerHistory(t *testing.T) {
	t.Parallel()
	now := fixedClock()
	g := goal.State{ID: "g"}
	g.Change(goalBlocked, "missing input", now)
	g.Change(goalActive, "resumed", now)
	g.Change(goalCancelled, "step ended", now)
	if childBlocked(&g, true) {
		t.Error("retirement revived a resolved blocker")
	}
	g = goal.State{ID: "g"}
	g.Change(goalBlocked, "missing input", now)
	g.Change(goalCancelled, "cancelled by caller", now)
	if childBlocked(&g, true) {
		t.Error("caller cancellation retained a blocker")
	}
	g = goal.State{ID: "g"}
	g.Change(goalBlocked, "missing input", now)
	g.Change(goalCancelled, "step ended", now)
	if err := g.Report(goal.Command{Evidence: "late detail"}, now); err != nil {
		t.Fatal(err)
	}
	if !childBlocked(&g, true) || childBlocked(&g, false) {
		t.Error("late evidence changed the blocker at step end")
	}
}

func TestWakeStepsOmitChecks(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx := t.Context()
	addSessions(t, db, "caller")
	ops := []store.EngineOp{
		store.StepAdd{ID: "child", Caller: store.Caller{Session: "caller"}},
		store.StepReturn{ID: "child", Result: `{"status":"blocked"}`, Checks: []store.StepCheck{
			{Round: 1, Name: "schema", Detail: strings.Repeat("failure detail", 8192)},
		}},
		store.StepEnd{ID: "child", End: stepLoopEndChecksFailed},
	}
	if err := db.ApplyEngine(ctx, ops, fixedClock()); err != nil {
		t.Fatal(err)
	}
	rows, err := db.WakeSteps(ctx, "caller", []string{"child"}, true)
	if err != nil || len(rows) != 1 {
		t.Fatalf("got %d wake steps, error %v", len(rows), err)
	}
	if n := len(rows[0].Checks); n != 0 {
		t.Errorf("wake loaded %d checks", n)
	}
	r := wake.StepResult(rows[0].StepRow)
	if !r.Terminal || r.Blocked || r.Success || r.Phase != stepLoopEndChecksFailed {
		t.Errorf("unchecked return changed outcome: %+v", r)
	}
}
