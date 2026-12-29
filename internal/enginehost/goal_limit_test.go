package enginehost

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
)

const limitSession = "limit"

func limitFixture(t *testing.T) (*Goals, *goal.State, *goalInterruptDriver) {
	t.Helper()
	db, _ := openStore(t)
	addSessions(t, db, limitSession)
	l, err := ledger.Open(t.Context(), filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	m := NewManager(Config{Store: db, NativeUsage: l})
	driver := &goalInterruptDriver{}
	m.sessions[limitSession] = &liveSession{id: limitSession, turning: true, sess: &session.Attached{Driver: driver}}
	c := &Goals{DB: db, Manager: m, Wake: func() {}}
	var g goal.State
	spec := goal.Spec{Objective: "verify", TokenBudget: 50, Duration: "1h"}
	if err = g.Set(limitSession, goalOwner, spec, fixedClock()); err != nil {
		t.Fatal(err)
	}
	if err = c.save(t.Context(), &g, 0); err != nil {
		t.Fatal(err)
	}
	return c, &g, driver
}

func limitOps(t *testing.T, c *Goals, ops ...store.EngineOp) {
	t.Helper()
	if err := c.DB.ApplyEngine(t.Context(), ops, fixedClock()); err != nil {
		t.Fatal(err)
	}
}

func limitPrompt(g *goal.State) store.EnginePrompt {
	return store.EnginePrompt{
		ID:       limitSession,
		WriteID:  "goal",
		Sender:   store.PromptSenderCron,
		PromptID: nextGoalPrompt(g),
	}
}

func limitStart(write string) store.EnginePromptState {
	return store.EnginePromptState{ID: limitSession, WriteID: write, State: store.PromptStarted}
}

func TestGoalLimitRelaunch(t *testing.T) {
	t.Parallel()
	c, g, driver := limitFixture(t)
	ctx := t.Context()
	limitOps(t, c, limitPrompt(g), limitStart("goal"))
	if _, err := c.goalTurns(ctx, g); err != nil {
		t.Fatal(err)
	}
	limitOps(t, c,
		store.EngineLaunch{ID: limitSession},
		store.EnginePrompt{ID: limitSession, WriteID: "ordinary", Sender: store.PromptSenderOwner},
		limitStart("ordinary"),
	)
	report := session.Report{ID: "ordinary", WriteID: "ordinary", Input: new(int64(90)), Output: new(int64(5))}
	if err := c.Manager.nativeUsage.RecordClaude(ctx, limitSession, fixedClock().UnixMilli(), &report); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		usage, err := c.goalUsage(ctx, g)
		if err != nil || usage.Tokens != 0 {
			t.Errorf("another holder's work charged %+v, %v", usage, err)
		}
		if err = c.interruptGoal(ctx, g); err != nil || driver.sent != 0 {
			t.Errorf("interrupted another holder %d, %v", driver.sent, err)
		}
		claimed, err := c.claimGoalTurn(ctx, g, nil)
		if err != nil || !slices.Equal(claimed, []string{"ordinary"}) {
			t.Errorf("explicit report claimed %v, %v", claimed, err)
		}
		c.turnIndex = nil
	}
}

func TestGoalLimitLateStart(t *testing.T) {
	t.Parallel()
	c, g, driver := limitFixture(t)
	ctx := t.Context()
	limitOps(t, c, limitPrompt(g),
		store.EnginePromptState{ID: limitSession, WriteID: "goal", State: store.PromptQueued})
	_, err := c.reconcile(ctx, limitSession, g.Until)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.load(ctx, limitSession)
	if err != nil || got.Status != goalLimited || !got.Settling || driver.sent != 0 {
		t.Errorf("before start %s settling=%t interrupts=%d, %v", got.Status, got.Settling, driver.sent, err)
	}
	limitOps(t, c, limitStart("goal"))
	c.turnIndex = nil
	if _, err = c.reconcile(ctx, limitSession, g.Until); err != nil {
		t.Fatal(err)
	}
	got, err = c.load(ctx, limitSession)
	if err != nil || got.Settling || driver.sent != 1 {
		t.Errorf("after start settling=%t interrupts=%d, %v", got.Settling, driver.sent, err)
	}
}

func TestGoalLimitLateEvidence(t *testing.T) {
	t.Parallel()
	c, g, driver := limitFixture(t)
	ctx := t.Context()
	limitOps(t, c, limitPrompt(g), limitStart("goal"))
	cmd := goal.Command{Session: limitSession, Operation: "late", Evidence: "partial"}
	if _, err := c.apply(ctx, limitSession, "goal_update", cmd); err != nil {
		t.Fatal(err)
	}
	if _, err := c.reconcile(ctx, limitSession, g.Until); err != nil {
		t.Fatal(err)
	}
	got, err := c.load(ctx, limitSession)
	if err != nil || got.Evidence != "partial" || got.Status != goalLimited || got.Settling || driver.sent != 1 {
		t.Fatalf("late evidence %+v interrupts=%d, %v", got, driver.sent, err)
	}
}

func TestGoalLimitProvisionalUsage(t *testing.T) {
	t.Parallel()
	c, g, _ := limitFixture(t)
	ctx := t.Context()
	limitOps(t, c,
		limitPrompt(g), limitStart("goal"),
		store.EnginePrompt{ID: limitSession, WriteID: "ordinary", Sender: store.PromptSenderOwner},
		limitStart("ordinary"),
	)
	report := session.Report{ID: "ordinary", WriteID: "ordinary", Input: new(int64(90)), Output: new(int64(5))}
	if err := c.Manager.nativeUsage.RecordClaude(ctx, limitSession, fixedClock().UnixMilli(), &report); err != nil {
		t.Fatal(err)
	}
	if err := c.account(ctx, g, fixedClock()); err != nil || g.Status != goalActive || g.Tokens != 0 {
		t.Errorf("provisional grouping exhausted budget %q tokens=%d, %v", g.Status, g.Tokens, err)
	}
	limitOps(t, c, store.EngineTurnEnded{ID: limitSession, Answered: []string{"ordinary", "goal"}})
	if err := c.account(ctx, g, fixedClock()); err != nil || g.Status != goalLimited || g.Tokens != 95 {
		t.Errorf("confirmed answer %q tokens=%d, %v", g.Status, g.Tokens, err)
	}
}

func TestGoalLimitEvidenceDuringRetry(t *testing.T) {
	t.Parallel()
	c, g, _ := limitFixture(t)
	ctx := t.Context()
	driver := &retryGoalInterrupt{}
	c.Manager.sessions[limitSession].sess.Driver = driver
	limitOps(t, c, limitPrompt(g), limitStart("goal"))
	if _, err := c.reconcile(ctx, limitSession, g.Until); err == nil || driver.sent != 1 {
		t.Fatalf("first stop interrupts=%d, %v", driver.sent, err)
	}
	cmd := goal.Command{Session: limitSession, Operation: "late", Evidence: "partial"}
	if _, err := c.apply(ctx, limitSession, "goal_update", cmd); err != nil {
		t.Fatal(err)
	}
	got, err := c.load(ctx, limitSession)
	if err != nil || !got.Settling || got.Evidence != cmd.Evidence {
		t.Errorf("late report while stopping %+v, %v", got, err)
	}
	if _, err = c.reconcile(ctx, limitSession, g.Until); err != nil || driver.sent != 2 {
		t.Fatalf("retried stop interrupts=%d, %v", driver.sent, err)
	}
}

func TestGoalLimitBeforeAttachment(t *testing.T) {
	t.Parallel()
	c, g, driver := limitFixture(t)
	ctx := t.Context()
	limitOps(t, c, store.EngineLaunch{ID: limitSession}, limitPrompt(g), limitStart("goal"))
	live := c.Manager.sessions[limitSession]
	delete(c.Manager.sessions, limitSession)
	due, err := c.reconcile(ctx, limitSession, g.Until)
	if err != nil || due.IsZero() || driver.sent != 0 {
		t.Errorf("while detached due=%v interrupts=%d, %v", due, driver.sent, err)
	}
	c.Manager.sessions[limitSession] = live
	if _, err = c.reconcile(ctx, limitSession, g.Until); err != nil || driver.sent != 1 {
		t.Fatalf("after attachment interrupts=%d, %v", driver.sent, err)
	}
}

func TestGoalLimitRetryIndependent(t *testing.T) {
	t.Parallel()
	c, g, driver := limitFixture(t)
	ctx := t.Context()
	limitOps(t, c, limitPrompt(g),
		store.EnginePromptState{ID: limitSession, WriteID: "goal", State: store.PromptQueued},
		store.EnginePrompt{ID: limitSession, WriteID: "ordinary", Sender: store.PromptSenderOwner},
		limitStart("ordinary"),
	)
	cmd := goal.Command{Session: limitSession, Operation: "late", Evidence: "partial"}
	if _, err := c.apply(ctx, limitSession, "goal_update", cmd); err != nil {
		t.Fatal(err)
	}
	due, err := c.reconcile(ctx, limitSession, g.Until)
	if err != nil || due.IsZero() || driver.sent != 0 {
		t.Errorf("independent work due=%v interrupts=%d, %v", due, driver.sent, err)
	}
	limitOps(t, c, store.EnginePromptState{ID: limitSession, WriteID: "goal", State: store.PromptDiscarded})
	if _, err = c.reconcile(ctx, limitSession, due); err != nil {
		t.Fatal(err)
	}
	got, err := c.load(ctx, limitSession)
	if err != nil || got.Settling || len(got.WorkWrites) != 0 || driver.sent != 0 {
		t.Fatalf("discarded write %+v interrupts=%d, %v", got, driver.sent, err)
	}
}
