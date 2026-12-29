package ledger_test

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/ledger"
)

func TestGoalUsageMixedPriority(t *testing.T) {
	l := observations(t)
	ctx := t.Context()
	const id = "shared"
	if err := l.Observe(ctx, []ledger.Execution{
		{Session: id, Action: "session", At: 1},
		{Session: id, Action: "prompt", At: 2, Ref: "event"},
		{Session: id, Action: "taken", At: 3, Ref: "event"},
		{Session: id, Action: "prompt", At: 4, Ref: "goal"},
		{Session: id, Action: "taken", At: 5, Ref: "goal"},
		{Session: id, Action: "turn_end", At: 20, Answered: []string{"event", "goal"}, Outcome: "success"},
	}); err != nil {
		t.Fatal(err)
	}
	// Native advances can lack a write ID. Both overlapping spans must
	// be accounted for by the same actual answer before resolving it.
	start := ledger.Start{Context: id, StartedAt: 1, ObservedMS: 10}
	u := session.Usage{ThreadID: "thread", TurnID: "provider", InputTokens: 40, CachedTokens: 15, OutputTokens: 8}
	if err := l.RecordCodex(ctx, ledger.NativeStart("host", start, u), u); err != nil {
		t.Fatal(err)
	}
	if err := l.RecordClaude(ctx, id, 20, &session.Report{
		Summary: true, WriteID: "event", Input: new(int64(55)), Output: new(int64(15)),
	}); err != nil {
		t.Fatal(err)
	}
	owned := map[string]string{"goal": "goal"}
	got, err := l.GoalTurnUsage(ctx, id, 1, owned)
	if err != nil || got.Tokens != 0 || !got.Incomplete || got.Billed != nil {
		t.Fatalf("ambiguous turn debited: %+v %v", got, err)
	}
	owned["event"] = "goal"
	l.reopen(t)
	got, err = l.GoalTurnUsage(ctx, id, 1, owned)
	if err != nil || got.Tokens != 48 || got.Requests != 1 || got.Incomplete || got.Billed != nil {
		t.Fatalf("mixed turn native priority: %+v %v", got, err)
	}
	got, err = l.GoalTurnUsage(ctx, id, 11, owned)
	if err != nil || got.Tokens != 70 || got.Requests != 0 || !got.Incomplete {
		t.Fatalf("summary fallback: %+v %v", got, err)
	}
}

// Each pass reads the same open Goal, as on a scheduler kick from another session.
func BenchmarkGoalUsageMixedPriority(b *testing.B) {
	for _, n := range []int64{64, 256, 1024} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			ctx := b.Context()
			l, err := ledger.Open(ctx, filepath.Join(b.TempDir(), "ledger.db"))
			if err != nil {
				b.Fatal(err)
			}
			defer l.Close()
			const id = "shared"
			owned := make(map[string]string, 2*n)
			batch := make([]ledger.Execution, 1, 1+5*n)
			batch[0] = ledger.Execution{Session: id, Action: "session", At: 1}
			for i := range n {
				event, goal := fmt.Sprintf("event%d", i), fmt.Sprintf("goal%d", i)
				owned[event], owned[goal] = event, event
				at := i * 20
				batch = append(
					batch,
					ledger.Execution{Session: id, Action: "prompt", At: at + 2, Ref: event},
					ledger.Execution{Session: id, Action: "taken", At: at + 3, Ref: event},
					ledger.Execution{Session: id, Action: "prompt", At: at + 4, Ref: goal},
					ledger.Execution{Session: id, Action: "taken", At: at + 5, Ref: goal},
					ledger.Execution{
						Session:  id,
						Action:   "turn_end",
						At:       at + 20,
						Answered: []string{event, goal},
						Outcome:  "success",
					},
				)
				start := ledger.Start{Context: id, StartedAt: 1, ObservedMS: at + 10}
				u := session.Usage{
					ThreadID:     "thread",
					TurnID:       event,
					InputTokens:  (i + 1) * 40,
					OutputTokens: (i + 1) * 8,
				}
				if err := l.RecordCodex(ctx, ledger.NativeStart("host", start, u), u); err != nil {
					b.Fatal(err)
				}
				if err := l.RecordClaude(ctx, id, at+20, &session.Report{
					Summary: true, WriteID: goal, Input: new(int64(55)), Output: new(int64(15)),
				}); err != nil {
					b.Fatal(err)
				}
			}
			if err := l.Observe(ctx, batch); err != nil {
				b.Fatal(err)
			}
			for b.Loop() {
				got, err := l.GoalTurnUsage(ctx, id, 1, owned)
				if err != nil || got.Tokens != 48*n || got.Requests != n || got.Incomplete || got.Billed != nil {
					b.Fatalf("mixed turn native priority: %+v %v", got, err)
				}
			}
		})
	}
}

func TestGoalUsageOverlapBoundaries(t *testing.T) {
	l := observations(t)
	ctx := t.Context()
	const id = "overlap"
	if err := l.Observe(ctx, []ledger.Execution{
		{Session: id, Action: "session", At: 1},
		{Session: id, Action: "prompt", At: 2, Ref: "long"},
		{Session: id, Action: "taken", At: 3, Ref: "long"},
		{Session: id, Action: "prompt", At: 4, Ref: "nested"},
		{Session: id, Action: "taken", At: 5, Ref: "nested"},
		{Session: id, Action: "turn_end", At: 6, Answered: []string{"nested"}, Outcome: "success"},
		{Session: id, Action: "prompt", At: 7, Ref: "next"},
		{Session: id, Action: "taken", At: 8, Ref: "next"},
		{Session: id, Action: "turn_end", At: 8, Answered: []string{"long"}, Outcome: "success"},
	}); err != nil {
		t.Fatal(err)
	}
	// "long" starts before the cutoff. Its answer remains active after
	// "nested" ends. Both answers include millisecond 8 and "next" stays open.
	for _, sample := range []struct {
		at, tokens int64
		write      string
	}{
		{4, 100, ""}, {5, 1, ""}, {6, 2, ""}, {7, 4, ""}, {8, 100, ""}, {9, 8, ""},
		{8, 16, "long"}, // Explicit writes take precedence even at an ambiguous boundary.
		{9, 100, "unowned"},
	} {
		if err := l.RecordClaude(ctx, id, sample.at, &session.Report{
			ID: fmt.Sprintf("%d-%s", sample.at, sample.write), WriteID: sample.write,
			Input: &sample.tokens, Output: new(int64),
		}); err != nil {
			t.Fatal(err)
		}
	}
	owned := map[string]string{"long": "first", "nested": "first", "next": "second"}
	got, err := l.GoalTurnUsage(ctx, id, 5, owned)
	if err != nil || got.Tokens != 31 || got.Requests != 5 || got.Incomplete || got.Billed != nil {
		t.Fatalf("overlapping answers: %+v %v", got, err)
	}
}

func TestGoalUsageRunningPriority(t *testing.T) {
	l := observations(t)
	ctx := t.Context()
	const id = "live"
	owned := map[string]string{"goal": "goal"}
	check := func(tokens, requests, provisional int64, running ...string) {
		t.Helper()
		got, err := l.GoalTurnUsage(ctx, id, 1, owned, running...)
		if err != nil || got.Tokens != tokens || got.Requests != requests || got.ProvisionalTokens != provisional {
			t.Fatalf("running %v: %+v %v, want %d tokens in %d requests (%d provisional)",
				running, got, err, tokens, requests, provisional)
		}
	}
	if err := l.RecordClaude(ctx, id, 5, &session.Report{
		Summary: true, WriteID: "goal", Input: new(int64(55)), Output: new(int64(15)),
	}); err != nil {
		t.Fatal(err)
	}
	check(70, 0, 0, "goal")
	check(0, 0, 0, "goal", "ordinary")
	check(70, 0, 0, "ordinary") // Goal answered separately.
	if err := l.RecordClaude(ctx, id, 6, &session.Report{
		ID: "assistant", WriteID: "goal", Input: new(int64(45)), Output: new(int64(10)),
	}); err != nil {
		t.Fatal(err)
	}
	check(55, 1, 0, "goal")
	check(55, 1, 0, "goal", "ordinary")
	// A request on another running write can take precedence only if
	// the answer groups both. Separate answers retain the full charge.
	if err := l.RecordCompletion(ctx, "muse", "host", ledger.Start{Context: id, ObservedMS: 7}, session.TurnUsage{
		ID: "other", Model: "model", Thread: "thread", WriteID: "ordinary", Input: 40, Output: 8,
	}); err != nil {
		t.Fatal(err)
	}
	check(55, 1, 55, "goal", "ordinary")
	check(55, 1, 0, "ordinary")
	if err := l.RecordCompletion(ctx, "muse", "host", ledger.Start{Context: id, ObservedMS: 7}, session.TurnUsage{
		ID: "request", Model: "model", Thread: "thread", WriteID: "goal", Input: 45, Output: 6,
	}); err != nil {
		t.Fatal(err)
	}
	check(51, 1, 0, "goal", "ordinary")
}

func TestGoalUsageLateAttribution(t *testing.T) {
	l := observations(t)
	ctx := t.Context()
	const id = "paused"
	if err := l.Observe(ctx, []ledger.Execution{
		{Session: id, Action: "session"},
		{Session: id, Action: "prompt", Ref: "goal", At: 2},
		{Session: id, Action: "taken", Ref: "goal", At: 3},
		{Session: id, Action: "turn_end", Answered: []string{"goal"}, At: 10, Outcome: "success"},
		{Session: id, Action: "bind", Thread: "thread"},
	}); err != nil {
		t.Fatal(err)
	}
	check := func(tokens int64) {
		t.Helper()
		got, err := l.GoalTurnUsage(ctx, id, 1, map[string]string{"goal": "goal"})
		if err != nil || got.Tokens != tokens || got.Requests != 1 || got.Incomplete {
			t.Fatalf("usage %+v %v, want %d tokens", got, err, tokens)
		}
	}
	// The explicit completion arrives after the answer.
	if err := l.RecordClaude(ctx, id, 100, &session.Report{
		ID: "message", WriteID: "goal", Input: new(int64(40)), Output: new(int64(8)),
	}); err != nil {
		t.Fatal(err)
	}
	check(48)
	// A delayed gateway request takes priority only while uniquely bound.
	request, err := l.Start(ctx, ledger.Start{ClaudeSession: "thread", Attempt: &ledger.Attempt{StartedMS: 7}})
	if err != nil {
		t.Fatal(err)
	}
	if err = l.Finish(ctx, request, ledger.Finish{
		InputTokens:  60,
		OutputTokens: 10,
		Attempt:      &ledger.Attempt{Kind: "gateway", Usage: "complete", Outcome: "success"},
	}); err != nil {
		t.Fatal(err)
	}
	check(70)
	if err = l.Observe(ctx, []ledger.Execution{{Session: "other", Action: "bind", Thread: "thread"}}); err != nil {
		t.Fatal(err)
	}
	check(48)
}
