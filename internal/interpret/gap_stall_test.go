package interpret

import (
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// gapStallTurn returns turn round of gap, recorded at base with signature.
func gapStallTurn(gap string, round int64, base, signature string) store.GapTurn {
	return store.GapTurn{Gap: gap, Turn: round, Reason: "reason of " + gap, Base: base, Signature: signature}
}

// TestStalledRoundsCompareBaseAndSignatureWithEveryEarlierTurn: a gap is stalled since each earlier turn of its own
// key that had the stored base it has now and the signature it has now. A turn of another gap never counts, a turn at
// another stored base does not, and a gap that cycled back to an earlier signature at the same base is stalled since
// that turn. A gap with no signature, and a turn recorded with none, match nothing.
func TestStalledRoundsCompareBaseAndSignatureWithEveryEarlierTurn(t *testing.T) {
	t.Parallel()
	turns := []store.GapTurn{
		gapStallTurn("reviewer:a", 1, "base-1", "end failed"),
		gapStallTurn("reviewer:a", 2, "base-1", "end overtime"),
		gapStallTurn("reviewer:b", 1, "base-1", "end failed"),
		gapStallTurn("reviewer:a", 3, "base-2", "end failed"),
		gapStallTurn("reviewer:c", 1, "base-2", ""),
	}
	p := newPass(kinds.Rows{GapTurns: turns}, nil, gapRoundFlow())
	cases := []struct {
		name, key, base, signature string
		want                       []int64
	}{
		{"a cycle back to an earlier signature at one base", "reviewer:a", "base-1", "end failed", []int64{1}},
		{"the same signature at the base another gap's work moved to", "reviewer:a", "base-2", "end failed",
			[]int64{3}},
		{"a new base", "reviewer:a", "base-3", "end failed", nil},
		{"a new signature", "reviewer:a", "base-1", "end silent", nil},
		{"another gap's turns", "reviewer:b", "base-2", "end failed", nil},
		{"no signature", "reviewer:c", "base-2", "", nil},
	}
	for _, tc := range cases {
		if got := p.stalledRounds(tc.key, tc.base, tc.signature); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: stalledRounds = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestGapRoundNumbersEachTurnByItsRound: a gap first given a turn in the conclusion's second gap round is recorded as
// turn 2, with the stored base and its signature, as is a gap the first round gave a turn too, and the cause of a gap
// with no earlier turn at that base and signature says nothing of progress and ends with no blank line.
func TestGapRoundNumbersEachTurnByItsRound(t *testing.T) {
	t.Parallel()
	conclude := store.NodeRun{Path: "conclude", Kind: "conclude", State: store.NodeRunning}
	first := store.NodeRun{Path: "conclude/G1/fix", Kind: kindPlan, State: store.NodeEnded}
	rows := kinds.Rows{
		Epic: store.ChangeRow{ID: runEpic, StoredBase: "base-1"},
		Runs: []store.NodeRun{conclude, first},
		Review: store.Review{Frozen: "rev", Verdicts: []store.ReviewVerdict{
			{Reviewer: "old", Verdict: "gap", Reason: "old reason"},
			{Reviewer: "new", Verdict: "gap", Reason: "new reason"},
		}},
		GapTurns: []store.GapTurn{gapStallTurn("reviewer:old", 1, "base-0", "verdict gap")},
	}
	act := kinds.Action{Kind: kinds.ActGapRound, Gaps: []kinds.Gap{
		{Key: "reviewer:old", Reason: "reviewer old: old reason"},
		{Key: "reviewer:new", Reason: "reviewer new: new reason"},
	}}
	got := newPass(rows, nil, gapRoundFlow()).gapRound(conclude, act)
	want := []store.GapTurn{
		{Gap: "reviewer:old", Turn: 2, Reason: "reviewer old: old reason", Base: "base-1", Signature: "verdict gap"},
		{Gap: "reviewer:new", Turn: 2, Reason: "reviewer new: new reason", Base: "base-1", Signature: "verdict gap"},
	}
	if !reflect.DeepEqual(got.GapTurns, want) {
		t.Errorf("gap turns = %+v, want %+v", got.GapTurns, want)
	}
	for _, trigger := range got.Triggers {
		if strings.Contains(trigger.Cause, noProgressPrefix) || strings.HasSuffix(trigger.Cause, "\n") {
			t.Errorf("cause %q: want no progress line and no trailing newline", trigger.Cause)
		}
	}
}
