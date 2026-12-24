package ledger_test

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/ledger"
)

func TestGoalUsage(t *testing.T) {
	l := observations(t)
	ctx := t.Context()
	start := ledger.Start{Context: "investigation", StartedAt: 100, ObservedMS: 100000}
	u := session.Usage{
		ThreadID:        "thread",
		TurnID:          "turn",
		InputTokens:     40,
		CachedTokens:    15,
		OutputTokens:    8,
		ReasoningTokens: 3,
	}
	for range 2 {
		if err := l.RecordCodex(ctx, ledger.NativeStart("host", start, u), u); err != nil {
			t.Fatal(err)
		}
	}
	totals, err := l.GoalUsage(ctx, start.Context, 0)
	if err != nil || totals.Requests != 1 || totals.Tokens != 48 || totals.Billed != nil {
		t.Fatalf("%+v %v", totals, err)
	}
}
