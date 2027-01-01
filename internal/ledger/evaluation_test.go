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
	// A partial sample belongs to the reporting execution even on a shared thread.
	other := ledger.Start{Context: "other", AgentID: "other", AgentType: "reviewer"}
	partial := session.Usage{ThreadID: u.ThreadID, InputTokens: 20, MissingOutput: true}
	if err := l.RecordCodex(t.Context(), ledger.NativeStart("host", other, partial), partial); err != nil {
		t.Fatal(err)
	}
	price, ok := ratecard.Price(u.Model, ratecard.Usage{Input: 10, CacheRead: 2, Output: 5})
	if !ok {
		t.Fatal("expected a priced native model")
	}
	checkEvaluation(t, l.Reader, "step", ledger.EvaluationUsage{
		Requests: 1, InputTokens: 10, CacheReadTokens: 2, OutputTokens: 5, ListUSD: new(float64(price.Total()) / 1e9),
	})
	checkEvaluation(t, l.Reader, "execution", ledger.EvaluationUsage{})
	checkEvaluation(t, l.Reader, "other", ledger.EvaluationUsage{TokensMissing: true})
}

func TestEvaluationNativePartial(t *testing.T) {
	l := observations(t)
	s := ledger.Start{Context: "execution", AgentID: "step", AgentType: "reviewer"}
	record := func(u session.Usage) {
		t.Helper()
		if err := l.RecordCodex(t.Context(), ledger.NativeStart("host", s, u), u); err != nil {
			t.Fatal(err)
		}
	}
	u := session.Usage{ThreadID: "thread", Model: ratecard.Astra, InputTokens: 12, CachedTokens: 2, OutputTokens: 5}
	record(u)
	record(
		session.Usage{
			ThreadID:         u.ThreadID,
			InputTokens:      20,
			MissingCached:    true,
			MissingOutput:    true,
			MissingReasoning: true,
		},
	)
	want := ledger.EvaluationUsage{
		TokensMissing:   true,
		Requests:        1,
		InputTokens:     10,
		CacheReadTokens: 2,
		OutputTokens:    5,
	}
	checkEvaluation(t, l.Reader, "step", want)

	// Another advance need not cover the missing usage yet.
	u.InputTokens = 16
	record(u)
	want.Requests++
	want.InputTokens += 4
	checkEvaluation(t, l.Reader, "step", want)

	u.InputTokens = 20
	record(u)
	want.Requests++
	want.InputTokens += 4
	price, ok := ratecard.Price(u.Model, ratecard.Usage{Input: 18, CacheRead: 2, Output: 5})
	if !ok {
		t.Fatal("expected a priced native model")
	}
	want.TokensMissing = false
	want.ListUSD = new(float64(price.Total()) / 1e9)
	checkEvaluation(t, l.Reader, "step", want)

	// A different thread's advance cannot cover a gap, even in the same execution.
	record(session.Usage{ThreadID: "other", InputTokens: 1, MissingOutput: true})
	u.OutputTokens++
	record(u)
	want.Requests++
	want.OutputTokens++
	want.TokensMissing = true
	want.ListUSD = nil
	checkEvaluation(t, l.Reader, "step", want)
}

func TestEvaluationCountTokens(t *testing.T) {
	l := observations(t)
	zero, price := new(int64), new(int64(100_000_000))
	for _, tc := range []struct {
		name, billing        string
		billed, list         *int64
		wantRouted, wantList *float64
	}{
		{"metered", "metered", zero, zero, new(0.1), new(0.1)},
		{"forward", "subscription", zero, zero, new(0.1), new(0.1)},
		{"unbilled", "metered", nil, zero, nil, new(0.1)},
		{"unlisted", "metered", zero, nil, new(0.1), nil},
		{"nonzero", "metered", price, price, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			if err := l.Observe(ctx, []ledger.Execution{
				{Action: "restore", Session: tc.name, Thread: tc.name, Role: "reviewer"},
			}); err != nil {
				t.Fatal(err)
			}
			a := ledger.Attempt{Billing: "metered", Usage: "complete", Outcome: "success"}
			evaluationRequest(t, l, tc.name, a, price, price)
			count := ledger.Attempt{Kind: "count_tokens", Billing: tc.billing, Usage: "missing", Outcome: "success"}
			start := ledger.Start{ClaudeSession: tc.name, Attempt: &count}
			if tc.billing == "subscription" {
				count.Provider = "anthropic"
				start.ResolvedAccount, start.Account, start.Reason = "first", "second", "failover 5h until 60"
			}
			id, err := l.Start(ctx, start)
			if err != nil {
				t.Fatal(err)
			}
			if err = l.Finish(ctx, id, ledger.Finish{
				CompletedAt: 2, Attempt: &count, BilledCostNanoUSD: tc.billed, ListCostNanoUSD: tc.list,
			}); err != nil {
				t.Fatal(err)
			}
			checkEvaluation(t, l.Reader, tc.name, ledger.EvaluationUsage{
				Requests: 2, InputTokens: 7, OutputTokens: 5, CacheReadTokens: 3, CacheWriteTokens: 1,
				RoutedUSD: tc.wantRouted, ListUSD: tc.wantList,
			})
		})
	}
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
				TokensMissing: tc.usage != "complete" || tc.outcome == "incomplete",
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
		TokensMissing: true, Requests: 1, InputTokens: 7, OutputTokens: 5, CacheReadTokens: 3, CacheWriteTokens: 1,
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

func TestUnobservedEvaluationTokens(t *testing.T) {
	l := observations(t)
	if err := l.Observe(
		t.Context(),
		[]ledger.Execution{{Action: "restore", Session: "step", Thread: "missing", Role: "reviewer"}},
	); err != nil {
		t.Fatal(err)
	}
	evaluationRequest(t, l, "missing", ledger.Attempt{Usage: "missing", Outcome: "success"}, nil, nil)
	got, err := l.Reader.Evaluation(t.Context(), "step")
	if err != nil || !got.TokensMissing {
		t.Fatalf("missing observation counted as zero: %+v %v", got, err)
	}
}
