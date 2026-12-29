package enginehost

import (
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestGoalStopBeforeReplacement(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), time.Now()
	const id = "replace"
	if err := db.ApplyEngine(ctx, []store.EngineOp{store.EngineAdd{ID: id, ManagedGoals: true}}, now); err != nil {
		t.Fatal(err)
	}
	c := Goals{Logger: slog.Default(), DB: db, Manager: NewManager(Config{Store: db}), Wake: func() {}}
	set := func(op string) error {
		_, err := c.apply(ctx, "", "goal_set", goal.Command{Session: id, Operation: op, Spec: goal.Spec{Objective: op}})
		return err
	}
	if err := set("first"); err != nil {
		t.Fatal(err)
	}
	g, err := c.load(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	d := &retryGoalInterrupt{}
	c.Manager.sessions[id] = &liveSession{id: id, turning: true, sess: &session.Attached{Driver: d}}
	limitOps(
		t,
		&c,
		store.EnginePrompt{ID: id, WriteID: "current", Sender: store.PromptSenderEvent, PromptID: nextGoalPrompt(&g)},
		store.EnginePromptState{ID: id, WriteID: "current", State: store.PromptStarted},
	)
	if _, err = c.apply(
		ctx,
		"",
		goalControl,
		goal.Command{Session: id, Operation: "stop", Action: "cancel"},
	); err != nil {
		t.Fatal(err)
	}
	if d.sent != 1 {
		t.Fatalf("first interrupt attempts = %d", d.sent)
	}
	if err = set("next"); err == nil {
		t.Fatal("replaced Goal with pending stop")
	}
	if _, err = c.reconcile(ctx, id, now); err != nil || d.sent != 2 {
		t.Fatalf("interrupt retries = %d, %v", d.sent, err)
	}
	if err = set("next"); err != nil {
		t.Fatal(err)
	}
}

func TestGoalObservedAllocation(t *testing.T) {
	t.Parallel()
	c, g, _ := limitFixture(t)
	ctx := t.Context()
	limitOps(t, c, limitPrompt(g), limitStart("goal"))
	if _, err := c.reconcile(ctx, limitSession, fixedClock()); err != nil {
		t.Fatal(err)
	}
	report := session.Report{ID: "goal", WriteID: "goal", Input: new(int64(25)), Output: new(int64(5))}
	if err := c.Manager.nativeUsage.RecordClaude(ctx, limitSession, fixedClock().UnixMilli(), &report); err != nil {
		t.Fatal(err)
	}
	if _, err := c.reconcile(ctx, limitSession, fixedClock()); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		s := Steps{Goals: c, now: fixedClock}
		start := StepStart{Caller: store.Caller{Session: limitSession}}
		child := goal.State{Session: "child", Until: g.Until, Spec: goal.Spec{TokenBudget: 25}}
		if err := s.checkParentGoal(ctx, start, &child, &StepSession{}); err == nil {
			t.Error("allocated 25 after spending 30 of 50")
		}
		child.TokenBudget = 19
		if err := s.checkParentGoal(ctx, start, &child, &StepSession{}); err != nil {
			t.Fatal(err)
		}
	}
	check()
	limitOps(t, c, store.EnginePrompt{ID: limitSession, WriteID: "ordinary", Sender: store.PromptSenderOwner},
		limitStart("ordinary"))
	if _, err := c.reconcile(ctx, limitSession, fixedClock()); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestGoalSettlementFinalUsage(t *testing.T) {
	t.Parallel()
	c, g, _ := limitFixture(t)
	ctx := t.Context()
	// Keep the fixture open at the report's wall time.
	g.Until = time.Time{}
	if err := c.save(ctx, g, g.Revision); err != nil {
		t.Fatal(err)
	}
	limitOps(t, c, limitPrompt(g), limitStart("goal"))
	cmd := goal.Command{Session: limitSession, Operation: "report", Status: "complete", Evidence: "passed"}
	if _, err := c.apply(ctx, limitSession, "goal_update", cmd); err != nil {
		t.Fatal(err)
	}
	before, err := c.load(ctx, limitSession)
	if err != nil || !before.Settling || before.Status != "complete" {
		t.Fatalf("before final usage %+v, %v", before, err)
	}
	report := session.Report{ID: "final", WriteID: "goal", Input: new(int64(25)), Output: new(int64(5))}
	if err = c.Manager.nativeUsage.RecordClaude(ctx, limitSession, fixedClock().UnixMilli(), &report); err != nil {
		t.Fatal(err)
	}
	limitOps(t, c, store.EngineTurnEnded{ID: limitSession, Answered: []string{"goal"}})
	c.Manager.sessions[limitSession].turning = false
	for range 2 {
		if _, err = c.reconcile(ctx, limitSession, fixedClock()); err != nil {
			t.Fatal(err)
		}
	}
	got, err := c.load(ctx, limitSession)
	if err != nil || got.Settling || got.Status != "complete" || got.Tokens != 30 || got.Revision != before.Revision+1 {
		t.Fatalf("after final usage %+v, %v", got, err)
	}
}

func TestGoalResumeAfterInterrupt(t *testing.T) {
	t.Parallel()
	fx, c := newGoalFireTest(t)
	now, ctx := fx.clock.read(), t.Context()
	const id = cronFireSession
	storeWaitingGoal(t, c, now, time.Time{}, "child")
	limitOps(t, c, store.StepAdd{ID: "child", Caller: store.Caller{Session: id}}, store.EngineInterrupt{ID: id})
	if _, err := c.apply(
		ctx,
		"",
		goalControl,
		goal.Command{Session: id, Action: goalResume, Operation: "resume"},
	); err != nil {
		t.Fatal(err)
	}
	next, err := c.reconcile(ctx, id, now)
	g, readErr := c.load(ctx, id)
	if err != nil || readErr != nil || g.Status != goalWaiting || next.IsZero() || !next.Equal(g.ReconsiderAt) {
		t.Fatalf("after resume: %s due %v, %v %v", g.Status, next, err, readErr)
	}
	limitOps(t, c, store.EngineInterrupt{ID: id})
	if _, err = c.reconcile(ctx, id, now); err != nil {
		t.Fatal(err)
	}
	if g, err = c.load(ctx, id); err != nil || g.Status != "paused" {
		t.Fatalf("new interrupt: %s %v", g.Status, err)
	}
}

func TestGoalDispatchReceiptRetry(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	addSessions(t, db, cronFireSession)
	c := Goals{Logger: slog.Default(), DB: db, Manager: NewManager(Config{Store: db}), Now: fixedClock}
	storeWaitingGoal(t, &c, now, now, "")
	fault := errors.New("receipt unavailable")
	c.Manager.store = failingStore{err: fault}
	_, err := c.reconcile(ctx, cronFireSession, now)
	g, readErr := c.load(ctx, cronFireSession)
	if !errors.Is(err, fault) || readErr != nil || g.Status != goalActive || !g.Ready {
		t.Fatalf("dispatch %v, saved %s ready=%t, %v", err, g.Status, g.Ready, readErr)
	}
	c.Manager.store = db
	limitOps(
		t,
		&c,
		store.EnginePrompt{
			ID:       cronFireSession,
			Sender:   store.PromptSenderEvent,
			WriteID:  "sent",
			PromptID: nextGoalPrompt(&g),
		},
	)
	if _, err = c.reconcile(ctx, cronFireSession, now); err != nil {
		t.Fatal(err)
	}
	if g, err = c.load(ctx, cronFireSession); err != nil || g.Status != goalActive || g.QueuedWrite != "sent" {
		t.Fatalf("retry: %s write=%q, %v", g.Status, g.QueuedWrite, err)
	}
}
