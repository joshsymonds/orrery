package enginehost

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestGoalLimitProvisionalSummary(t *testing.T) {
	t.Parallel()
	checkMixedUsage(t, 0, func(l *ledger.Ledger, at int64) {
		ctx := t.Context()
		for i, raw := range []string{
			`{"type":"assistant","message":{"id":"completion","usage":{"input_tokens":40,"output_tokens":8}}}`,
			`{"type":"result","user_message_uuids":["goal","ordinary"],"usage":{"input_tokens":55,"output_tokens":15}}`,
		} {
			if err := l.RecordClaude(ctx, limitSession, at+5+int64(i), session.ClaudeReport([]byte(raw))); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func TestGoalLimitProvisionalCompletion(t *testing.T) {
	t.Parallel()
	checkMixedUsage(t, 55, func(l *ledger.Ledger, at int64) {
		ctx := t.Context()
		request, err := l.Start(ctx, ledger.Start{ClaudeSession: "thread", Attempt: &ledger.Attempt{StartedMS: at + 5}})
		if err != nil {
			t.Fatal(err)
		}
		if err = l.Finish(ctx, request, ledger.Finish{InputTokens: 40, OutputTokens: 8,
			Attempt: &ledger.Attempt{Kind: "gateway", Usage: "complete", Outcome: "success"}}); err != nil {
			t.Fatal(err)
		}
		if err = l.RecordClaude(ctx, limitSession, at+6, &session.Report{
			ID: "assistant", WriteID: "goal", Input: new(int64(45)), Output: new(int64(10)),
		}); err != nil {
			t.Fatal(err)
		}
	})
}

func checkMixedUsage(t *testing.T, provisional int64, record func(*ledger.Ledger, int64)) {
	t.Helper()
	c, g, driver := limitFixture(t)
	ctx, now := t.Context(), fixedClock()
	limitOps(t, c,
		limitPrompt(g), limitStart("goal"),
		store.EnginePrompt{ID: limitSession, WriteID: "ordinary", Sender: store.PromptSenderOwner},
		limitStart("ordinary"),
	)
	l := c.Manager.nativeUsage
	at := g.Started.UnixMilli()
	if err := l.Observe(ctx, []ledger.Execution{
		{Session: limitSession, Action: "session", At: at},
		{Session: limitSession, Action: "bind", Thread: "thread", At: at},
		{Session: limitSession, Action: "prompt", At: at + 1, Ref: "goal"},
		{Session: limitSession, Action: "taken", At: at + 2, Ref: "goal"},
		{Session: limitSession, Action: "prompt", At: at + 3, Ref: "ordinary"},
		{Session: limitSession, Action: "taken", At: at + 4, Ref: "ordinary"},
	}); err != nil {
		t.Fatal(err)
	}
	record(l, at)
	// Restart between the durable report and replay of the answer.
	restarted := Goals{DB: c.DB, Manager: c.Manager, Wake: func() {}}
	check := func(tokens int64) {
		t.Helper()
		if _, err := restarted.reconcile(ctx, limitSession, now); err != nil {
			t.Fatal(err)
		}
		got, err := restarted.load(ctx, limitSession)
		if err != nil || got.Status != goalActive || got.Tokens != tokens || driver.sent != 0 {
			t.Errorf("status %q tokens=%d want %d interrupts=%d, %v", got.Status, got.Tokens, tokens, driver.sent, err)
		}
	}
	check(provisional)
	if provisional >= g.TokenBudget {
		s := Steps{Goals: &restarted, now: fixedClock}
		start := StepStart{Caller: store.Caller{Session: limitSession}}
		child := goal.State{Session: "child", Until: g.Until, Spec: goal.Spec{TokenBudget: 1}}
		if err := s.checkParentGoal(ctx, start, &child, &StepSession{}); err == nil {
			t.Error("reserved another token against provisional exhaustion")
		}
	}
	limitOps(t, c, store.EngineTurnEnded{ID: limitSession, Answered: []string{"goal", "ordinary"}})
	check(48)
}

func TestGoalLimitLiveCompletion(t *testing.T) {
	t.Parallel()
	c, g, driver := limitFixture(t)
	ctx, now := t.Context(), fixedClock()
	limitOps(t, c, limitPrompt(g), limitStart("goal"))
	if err := c.Manager.nativeUsage.RecordClaude(ctx, limitSession, now.UnixMilli(), &session.Report{
		ID: "live", WriteID: "goal", Input: new(int64(40)), Output: new(int64(10)),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.reconcile(ctx, limitSession, now); err != nil {
		t.Fatal(err)
	}
	got, err := c.load(ctx, limitSession)
	if err != nil || got.Status != goalLimited || got.Tokens != 50 || driver.sent != 1 {
		t.Fatalf("live limit %q tokens=%d interrupts=%d, %v", got.Status, got.Tokens, driver.sent, err)
	}
}
