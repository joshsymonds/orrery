package ledger_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/joshsymonds/vada/internal/engine/session"
	"github.com/joshsymonds/vada/internal/ledger"
	"github.com/joshsymonds/vada/internal/ratecard"
)

func checkEvaluation(t *testing.T, r *ledger.Reader, step string, want ledger.EvaluationUsage) {
	t.Helper()
	got, err := r.Evaluation(t.Context(), step)
	if err != nil || !reflect.DeepEqual(got, want) {
		cost := func(usd *float64) any {
			if usd == nil {
				return nil
			}
			return *usd
		}
		t.Errorf("Evaluation(%q) = %+v (routed %v, list %v), %v, want %+v (routed %v, list %v)",
			step, got, cost(got.RoutedUSD), cost(got.ListUSD), err, want, cost(want.RoutedUSD), cost(want.ListUSD))
	}
}

func evaluationRequest(t *testing.T, l *observedLedger, thread string, a ledger.Attempt, billed, list *int64) {
	t.Helper()
	id, err := l.Start(t.Context(), ledger.Start{ClaudeSession: thread, Attempt: &a})
	if err != nil {
		t.Fatal(err)
	}
	a.Kind = "gateway"
	err = l.Finish(t.Context(), id, ledger.Finish{
		CompletedAt: 2, Attempt: &a, InputTokens: 7, OutputTokens: 5, CacheReadTokens: 3, CacheWriteTokens: 1,
		BilledCostNanoUSD: billed, ListCostNanoUSD: list,
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestEvaluationExactStep(t *testing.T) {
	l := observations(t)
	ctx := t.Context()
	a := ledger.Attempt{Billing: "metered", Usage: "complete", Outcome: "success"}
	evaluationRequest(t, l, "first", a, new(int64(1)), new(int64(500_000_000)))
	a.Outcome = "failed"
	evaluationRequest(t, l, "retry", a, new(int64(250_000_000)), new(int64(750_000_000)))
	for _, thread := range []string{"child", "shared", "session", "step"} {
		evaluationRequest(t, l, thread, a, nil, nil)
	}
	if err := l.Observe(ctx, []ledger.Execution{
		{Action: "restore", Session: "step", Thread: "first", Role: "reviewer"},
		{Action: "bind", Session: "step", Thread: "retry"},
		{Action: "bind", Session: "step", Thread: "shared"},
		{Action: "restore", Session: "step-child", Parent: "step", Thread: "child", Role: "reviewer"},
		{Action: "bind", Session: "step-child", Thread: "shared"},
		{Action: "restore", Session: "session", Thread: "session"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := l.RecordClaude(ctx, "step", 3, &session.Report{ID: "secondary", Input: new(int64(99))}); err != nil {
		t.Fatal(err)
	}
	checkEvaluation(t, l.Reader, "step", ledger.EvaluationUsage{
		Requests: 2, InputTokens: 14, OutputTokens: 10, CacheReadTokens: 6, CacheWriteTokens: 2,
		RoutedUSD: new(0.250000001), ListUSD: new(1.25),
	})
	for _, id := range []string{"session", "first", "STEP", ""} {
		checkEvaluation(t, l.Reader, id, ledger.EvaluationUsage{})
	}
}

func TestEvaluationNativeStep(t *testing.T) {
	l := observations(t)
	s := ledger.Start{Context: "execution", AgentID: "step", AgentType: "reviewer"}
	u := session.Usage{ThreadID: "shared", Model: ratecard.Astra, InputTokens: 12, CachedTokens: 2, OutputTokens: 5}
	if err := l.Observe(t.Context(), []ledger.Execution{
		{Action: "restore", Session: "other", Thread: "shared", Role: "reviewer"},
	}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := l.RecordCodex(t.Context(), ledger.NativeStart("host", s, u), u); err != nil {
			t.Fatal(err)
		}
	}
	price, ok := ratecard.Price(u.Model, ratecard.Usage{Input: 10, CacheRead: 2, Output: 5})
	if !ok {
		t.Fatal("expected a priced native model")
	}
	checkEvaluation(t, l.Reader, "step", ledger.EvaluationUsage{
		Requests: 1, InputTokens: 10, CacheReadTokens: 2, OutputTokens: 5, ListUSD: new(float64(price.Total()) / 1e9),
	})
	checkEvaluation(t, l.Reader, "execution", ledger.EvaluationUsage{})
	checkEvaluation(t, l.Reader, "other", ledger.EvaluationUsage{})
}

func TestEvaluationPrices(t *testing.T) {
	l := observations(t)
	zero, price := new(int64), new(int64(500_000_000))
	for _, tc := range []struct {
		name, billing, provider, usage, outcome string
		billed, list                            *int64
		wantRouted, wantList                    *float64
	}{
		{"zero", "metered", "", "complete", "success", zero, zero, new(0.0), new(0.0)},
		{"subscription", "subscription", "", "complete", "success", zero, price, nil, new(0.5)},
		{"self-hosted", "self_hosted", "", "complete", "success", zero, price, nil, new(0.5)},
		{"estimate", "metered", "bedrock", "complete", "success", price, price, nil, new(0.5)},
		{"unspecified", "", "", "complete", "success", zero, price, nil, new(0.5)},
		{"unbilled", "metered", "", "complete", "success", nil, price, nil, new(0.5)},
		{"unlisted", "metered", "", "complete", "success", price, nil, new(0.5), nil},
		{"missing", "metered", "", "missing", "failed", zero, zero, nil, nil},
		{"partial", "metered", "", "partial", "success", price, nil, nil, nil},
		{"incomplete", "metered", "", "complete", "incomplete", price, price, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := tc.name
			if err := l.Observe(t.Context(), []ledger.Execution{
				{Action: "restore", Session: id, Thread: id, Role: "reviewer"},
			}); err != nil {
				t.Fatal(err)
			}
			a := ledger.Attempt{Billing: "metered", Usage: "complete", Outcome: "success"}
			evaluationRequest(t, l, id, a, zero, zero)
			a = ledger.Attempt{Billing: tc.billing, Provider: tc.provider, Usage: tc.usage, Outcome: tc.outcome}
			evaluationRequest(t, l, id, a, tc.billed, tc.list)
			want := ledger.EvaluationUsage{
				Requests: 2, InputTokens: 14, OutputTokens: 10, CacheReadTokens: 6, CacheWriteTokens: 2,
				RoutedUSD: tc.wantRouted, ListUSD: tc.wantList,
			}
			if tc.usage == "missing" {
				want.InputTokens, want.OutputTokens, want.CacheReadTokens, want.CacheWriteTokens = 7, 5, 3, 1
			}
			checkEvaluation(t, l.Reader, id, want)
		})
	}
}

func TestEvaluationOpenRequest(t *testing.T) {
	l := observations(t)
	ctx := t.Context()
	if err := l.Observe(ctx, []ledger.Execution{
		{Action: "restore", Session: "step", Thread: "thread", Role: "reviewer"},
	}); err != nil {
		t.Fatal(err)
	}
	a := ledger.Attempt{Billing: "metered", Usage: "complete", Outcome: "success"}
	evaluationRequest(t, l, "thread", a, new(int64(1)), new(int64(2)))
	if _, err := l.Start(ctx, ledger.Start{ClaudeSession: "thread", Attempt: &a}); err != nil {
		t.Fatal(err)
	}
	checkEvaluation(t, l.Reader, "step", ledger.EvaluationUsage{
		Requests: 1, InputTokens: 7, OutputTokens: 5, CacheReadTokens: 3, CacheWriteTokens: 1,
	})
}

func TestEvaluationMissingObservations(t *testing.T) {
	checkEvaluation(t, ledger.NewReader(filepath.Join(t.TempDir(), "absent")), "step", ledger.EvaluationUsage{})
	l := observations(t)
	id, err := l.Start(t.Context(), ledger.Start{Context: "step", AgentID: "step", ClaudeSession: "step"})
	if err != nil {
		t.Fatal(err)
	}
	if err = l.Finish(t.Context(), id, ledger.Finish{CompletedAt: 2, InputTokens: 7}); err != nil {
		t.Fatal(err)
	}
	checkEvaluation(t, l.Reader, "step", ledger.EvaluationUsage{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = l.Evaluation(ctx, "step"); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled evaluation error = %v", err)
	}

	// Before observation storage, request metadata alone cannot prove a step ID.
	migrations, err := fs.Sub(ledger.MigrationFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, l.raw(t), migrations)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.DownTo(t.Context(), 9); err != nil {
		t.Fatal(err)
	}
	checkEvaluation(t, l.Reader, "step", ledger.EvaluationUsage{})
}
