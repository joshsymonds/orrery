package enginehost

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/wake"
)

func TestWakeHeldRecovery(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const actor = "prior"
	addSessions(t, db, actor)
	c := Goals{
		DB:           db,
		Wake:         func() {},
		DeliverEvent: func(context.Context, DeliverRequest) error { return ErrSessionBusy },
	}
	ops := []store.EngineOp{}
	for _, id := range []string{"done", "held", "limited", "checks"} {
		ops = append(ops, store.StepAdd{ID: id, Caller: store.Caller{Session: actor}})
		if id == "done" {
			ops = append(ops, store.StepEnd{ID: id, End: "done"})
		} else {
			ops = append(ops, store.StepLoop{ID: id, Stage: id, Held: id == "held", Limited: id == "limited"})
		}
	}
	if err := db.ApplyEngine(ctx, ops, now); err != nil {
		t.Fatal(err)
	}
	req := wake.Request{
		ID:       "test",
		Steps:    []string{"done", "held", "limited", "checks"},
		Mode:     "all",
		Commands: []string{},
	}
	for _, id := range []string{"test", "test", "overlap"} {
		req.ID = id
		w, e := c.registerWake(ctx, actor, req, now)
		if e != nil {
			t.Error(e)
			continue
		}
		for _, r := range w.Results {
			if r.Ref != "step:"+r.Phase || r.Blocked {
				t.Errorf("wrong phase %+v", r)
			}
		}
	}
	for i, id := range []string{"test", "overlap"} {
		if _, e := c.cancelWake(ctx, actor, id, now); e != nil {
			t.Fatal(e)
		}
		if rows, e := db.OwedStepEnds(ctx); e != nil || len(rows) != i {
			t.Errorf("after %s: %v, %v", id, rows, e)
		}
	}
	if err := db.ApplyEngine(ctx, []store.EngineOp{store.StepEnd{ID: "checks", End: "failed"}}, now); err != nil {
		t.Fatal(err)
	}
	rows, e := db.OwedStepEnds(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = c.routeSteps(ctx, rows); e != nil {
		t.Fatal(e)
	}
	ws, e := c.openWakes(ctx)
	if e != nil || len(ws) != 1 {
		t.Fatalf("digest %v %v", ws, e)
	}
	if _, e = c.wakeAction(ctx, actor, "wake_inspect", wake.Request{ID: ws[0].ID}); e != nil {
		t.Errorf("read own digest: %v", e)
	}
}

func TestWakeDesignTransfer(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	addSessions(t, db, "director")
	allowed := true
	c := Goals{
		DB:           db,
		Wake:         func() {},
		Design:       func(context.Context, string, string) (string, bool, bool, error) { return "same", allowed, false, nil },
		DeliverEvent: func(context.Context, DeliverRequest) error { return ErrSessionBusy },
	}
	if err := db.ApplyEngine(
		ctx,
		[]store.EngineOp{
			store.StepAdd{ID: "s", Caller: store.Caller{Session: "director"}},
			store.StepEnd{ID: "s", End: "done"},
		},
		now,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := c.registerWake(
		ctx,
		"director",
		wake.Request{ID: "test", Steps: []string{"s"}, DesignID: "D"},
		now,
	); err != nil {
		t.Fatal(err)
	}
	for _, allowed = range []bool{true, false} {
		if _, err := c.passWakes(ctx, now); err != nil {
			t.Fatal(err)
		}
		if rows, err := db.OwedStepEnds(ctx); err != nil || (len(rows) == 0) != allowed {
			t.Fatalf("allowed %v owed %v err %v", allowed, rows, err)
		}
	}
}

func TestWakeGoalSnapshot(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const id = "director"
	addSessions(t, db, id)
	var g goal.State
	if err := g.Set(id, goalOwner, goal.Spec{Objective: "work"}, now); err != nil {
		t.Fatal(err)
	}
	phase := "running"
	fingerprint := "1"
	c := Goals{
		DB:     db,
		Wake:   func() {},
		Design: func(context.Context, string, string) (string, bool, bool, error) { return fingerprint, true, true, nil },
		Command: func(context.Context, string, string) (string, time.Time, error) {
			if phase == "" {
				return "", time.Time{}, errors.New("transient")
			}
			return phase, now, nil
		},
	}
	if err := c.save(ctx, &g, 0); err != nil {
		t.Fatal(err)
	}
	due := now.Add(time.Hour)
	if _, err := c.registerWake(
		ctx,
		id,
		wake.Request{ID: "trigger", Commands: []string{"build"}, DesignID: "D", ReconsiderAt: due.Format(time.RFC3339)},
		now,
	); err != nil {
		t.Fatal(err)
	}
	g, err := c.load(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint = "2"
	if _, err = c.passWakes(ctx, now); err != nil {
		t.Fatal(err)
	}
	if err = c.receive(ctx, &g, now); err != nil || g.Ready {
		t.Fatalf("extra Goal prompt on mandatory notice: %v %v", g.Reason, err)
	}
	phase = ""
	if _, err = c.passWakes(ctx, due); err == nil {
		t.Fatal("wanted transient failure")
	}
	if err = c.receive(ctx, &g, due); g.Ready {
		t.Fatalf("premature %s %v", g.Reason, err)
	}
	phase = "passed"
	if _, err = c.passWakes(ctx, due); err != nil {
		t.Fatal(err)
	}
	if err = c.receive(ctx, &g, due); err != nil || !g.Ready || !strings.Contains(g.Reason, "passed") {
		t.Fatalf("reason %s %v", g.Reason, err)
	}
}

func TestWakeCommandOrder(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const actor = "caller"
	addSessions(t, db, actor)
	seen := map[string]int{}
	c := Goals{
		DB:           db,
		Wake:         func() {},
		DeliverEvent: func(context.Context, DeliverRequest) error { return ErrSessionBusy },
		Command: func(_ context.Context, _, id string) (string, time.Time, error) {
			seen[id]++
			if id == "pending" {
				return "running", time.Time{}, nil
			}
			if id == "earlier" {
				return "passed", now.Add(-time.Minute), nil
			}
			return "passed", now, nil
		},
	}
	for _, r := range []wake.Request{
		{ID: "first", Commands: []string{"later", "earlier"}, Outcome: "success"},
		{ID: "all", Commands: []string{"done", "pending"}, Mode: "all"},
	} {
		if _, err := c.registerWake(ctx, actor, r, now); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if _, err := c.passWakes(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	w, err := c.readWake(ctx, actor, wakeExplicit, "first")
	if err != nil || !strings.Contains(w.Reason, "earlier") {
		t.Errorf("wrong winner %+v %v", w, err)
	}
	if seen["done"] != 1 {
		t.Errorf("read finished command %d times", seen["done"])
	}
}

func TestWakeNestedRepair(t *testing.T) {
	t.Parallel()
	db, path := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const actor = "parent"
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: actor, Kind: store.KindStep},
		store.StepAdd{ID: actor},
		store.StepAdd{ID: "child", Caller: store.Caller{Session: actor}},
		store.StepAdd{ID: "sibling", Caller: store.Caller{Session: actor}},
		store.StepAdd{ID: "owed", Caller: store.Caller{Session: actor}},
		store.StepAdd{ID: "running", Caller: store.Caller{Session: actor}},
	}, now); err != nil {
		t.Fatal(err)
	}
	c := &Goals{DB: db, Wake: func() {}}
	for id, steps := range map[string][]string{
		"consumed": {"child", "sibling"},
		"pending":  {"child", "owed", "running"},
	} {
		if _, err := c.registerWake(ctx, actor, wake.Request{ID: id, Mode: "all", Steps: steps}, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.StepEnd{ID: "child", End: "failed"},
		store.StepEnd{ID: "sibling", End: "done"},
		store.StepEnd{ID: "owed", End: "done"},
	}, now); err != nil {
		t.Fatal(err)
	}
	// Leave the first wait settled and the second still holding child.
	w, err := c.readWake(ctx, actor, wakeExplicit, "consumed")
	if err != nil || w == nil {
		t.Fatal(err)
	}
	w.Results, err = c.wakeResults(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	w.Status, w.Reason = wake.Evaluate(w.Request, now, w.Results, false)
	if err = c.saveWake(ctx, w, now, true); err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, openStoreDB(t, path), "DELETE FROM caller_events WHERE session=$1", actor)
	c = &Goals{DB: db, Wake: func() {}}
	if err = c.PrepareWakes(ctx); err != nil {
		t.Fatal(err)
	}
	if owed, e := db.OwedStepEnds(ctx); e != nil || len(owed) != 0 {
		t.Fatalf("before cancel %v %v", owed, e)
	}
	if _, err = c.cancelWake(ctx, actor, "pending", now); err != nil {
		t.Fatal(err)
	}
	if owed, e := db.OwedStepEnds(ctx); e != nil || len(owed) != 1 || owed[0].Step.ID != "owed" {
		t.Fatalf("after cancel %v %v", owed, e)
	}
}

func TestWakeMixedOrder(t *testing.T) {
	t.Parallel()
	db, path := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const actor = "caller"
	addSessions(t, db, actor)
	ms := func(n int) time.Time { return now.Add(time.Duration(n) * time.Millisecond) }
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.StepAdd{ID: "build", Caller: store.Caller{Session: actor}},
		store.StepEnd{ID: "build", End: "done"},
	}, ms(900)); err != nil {
		t.Fatal(err)
	}
	at := map[string]time.Time{"early": ms(100), "late": ms(950), "tie": ms(900), "unknown": {}}
	c := Goals{
		DB: db, Wake: func() {},
		Command:      func(_ context.Context, _, id string) (string, time.Time, error) { return "passed", at[id], nil },
		DeliverEvent: func(context.Context, DeliverRequest) error { return ErrSessionBusy },
	}
	check := func(id, want string) {
		t.Helper()
		r := wake.Request{ID: id, Steps: []string{"build"}, Commands: []string{id}, Outcome: "success"}
		if _, err := c.registerWake(ctx, actor, r, ms(1000)); err != nil {
			t.Fatal(err)
		}
		if _, err := c.passWakes(ctx, ms(1000)); err != nil {
			t.Fatal(err)
		}
		w, err := c.readWake(ctx, actor, wakeExplicit, id)
		if err != nil || w == nil || w.Status != wakeFired || !strings.Contains(w.Reason, want) {
			t.Errorf("%s: want %s, got %+v %v", id, want, w, err)
		}
	}
	check("early", "success command:early")
	check("late", "success step:build")
	check("tie", "order unknown")
	check("unknown", "order unknown")
	// Before upgrade a completed step had only a whole-second timestamp.
	pgtest.Exec(t, openStoreDB(t, path), "DELETE FROM scheduling_records WHERE key='step-clock/build'")
	at["prior"] = ms(400)
	check("prior", "order unknown")
}

type retryGoalInterrupt struct{ goalInterruptDriver }

func (d *retryGoalInterrupt) Interrupt() error {
	d.sent++
	if d.sent == 1 {
		return errors.New("transient interrupt failure")
	}
	return nil
}

func TestGoalRetryStop(t *testing.T) {
	t.Parallel()
	fx, c := newGoalFireTest(t)
	ctx, now := t.Context(), fx.clock.read()
	const id = cronFireSession
	d := &retryGoalInterrupt{}
	c.Manager.sessions[id] = &liveSession{id: id, turning: true, sess: &session.Attached{Driver: d}}
	var g goal.State
	if err := g.Set(id, goalOwner, goal.Spec{Objective: "stop", Duration: "1m"}, now); err != nil {
		t.Fatal(err)
	}
	if err := c.save(ctx, &g, 0); err != nil {
		t.Fatal(err)
	}
	if err := c.DB.ApplyEngine(ctx, []store.EngineOp{
		store.EnginePrompt{ID: id, WriteID: "current", Sender: store.PromptSenderCron, PromptID: nextGoalPrompt(&g)},
		store.EnginePromptState{ID: id, WriteID: "current", State: store.PromptStarted},
	}, now); err != nil {
		t.Fatal(err)
	}
	fx.clock.set(g.Until)
	if next := c.Pass(ctx, g.Until); !next.Equal(g.Until.Add(callerEventRetry)) {
		t.Errorf("retry due %v", next)
	}
	fx.clock.set(g.Until.Add(callerEventRetry))
	for range 2 {
		c.Pass(ctx, fx.clock.read())
	}
	if ids, err := c.DB.GoalSessions(ctx, false); err != nil || len(ids) != 0 || d.sent != 2 {
		t.Fatalf("interrupts %d, still open %v %v", d.sent, ids, err)
	}
}

func TestWakeRollback(t *testing.T) {
	t.Parallel()
	opt, count := storetest.Counting()
	db, _ := openStore(t, opt)
	ctx, now := t.Context(), fixedClock()
	addSessions(t, db, "caller")
	var sent []string
	c := Goals{
		DB:           db,
		Wake:         func() {},
		Command:      func(context.Context, string, string) (string, time.Time, error) { return "passed", now, nil },
		DeliverEvent: func(_ context.Context, r DeliverRequest) error { sent = append(sent, r.PromptID); return nil },
	}
	if err := c.CommandPending(ctx, "caller", "build"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.registerWake(ctx, "caller", wake.Request{ID: "test", Commands: []string{"build"}}, now); err != nil {
		t.Fatal(err)
	}
	fault := errors.New("transient")
	count.FailStatement(func(q string) bool { return q == "MarkWakeResults" }, fault)
	if _, err := c.passWakes(ctx, now); !errors.Is(err, fault) || len(sent) != 0 {
		t.Fatalf("failed commit sent %v: %v", sent, err)
	}
	if _, err := c.passWakes(ctx, now); err != nil || len(sent) != 1 || sent[0] != "wake:test" {
		t.Fatalf("retry sent %v: %v", sent, err)
	}
}

func TestWakeMissingAggregateProof(t *testing.T) {
	t.Parallel()
	db, path := openStore(t)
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
		apply(store.EnginePrompt{
			ID: actor, PromptID: r.PromptID, WriteID: r.PromptID, Text: r.Text, Sender: store.PromptSenderEvent,
		}, store.EnginePromptState{ID: actor, WriteID: r.PromptID, State: store.PromptQueued})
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
	apply(store.EnginePromptState{ID: actor, WriteID: "wake:both", State: store.PromptStarted})
	if _, err := c.passWakes(ctx, now); err != nil {
		t.Fatal(err)
	}
	// Only the independent proof is lost. The ordinary mark still hides
	// this end from pending_steps until the individual write is discarded.
	pgtest.Exec(
		t,
		openStoreDB(t, path),
		"DELETE FROM caller_events WHERE session=$1 AND event='aggregate/step:a'",
		actor,
	)
	c = &Goals{DB: db, Wake: func() {}, DeliverEvent: deliver}
	if err := c.PrepareWakes(ctx); err != nil {
		t.Fatal(err)
	}
	apply(store.EnginePromptState{ID: actor, WriteID: "step:a", State: store.PromptDiscarded})
	if err := events.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sent, []string{"step:a", "wake:both"}) {
		t.Fatalf("deliveries after restart and discard %v", sent)
	}
}
