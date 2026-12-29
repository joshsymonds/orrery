package ledger_test

import (
	"fmt"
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
			l := observations(b)
			ctx := b.Context()
			const id = "shared"
			owned := make(map[string]string)
			batch := []ledger.Execution{{Session: id, Action: "session", At: 1}}
			for i := range n {
				event, goal := fmt.Sprintf("event%d", i), fmt.Sprintf("goal%d", i)
				owned[event], owned[goal] = event, event
				at := i * 20
				batch = append(batch,
					ledger.Execution{Session: id, Action: "prompt", At: at + 2, Ref: event},
					ledger.Execution{Session: id, Action: "taken", At: at + 3, Ref: event},
					ledger.Execution{Session: id, Action: "prompt", At: at + 4, Ref: goal},
					ledger.Execution{Session: id, Action: "taken", At: at + 5, Ref: goal},
					ledger.Execution{Session: id, Action: "turn_end", At: at + 20, Answered: []string{event, goal}, Outcome: "success"},
				)
				start := ledger.Start{Context: id, StartedAt: 1, ObservedMS: at + 10}
				u := session.Usage{ThreadID: "thread", TurnID: event, InputTokens: (i + 1) * 40, OutputTokens: (i + 1) * 8}
				if err := l.RecordCodex(ctx, ledger.NativeStart("host", start, u), u); err != nil {
					b.Fatal(err)
				}
				if err := l.RecordClaude(ctx, id, at + 20, &session.Report{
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
