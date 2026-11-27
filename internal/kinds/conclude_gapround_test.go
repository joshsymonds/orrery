package kinds

import (
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// parsimonyGapReason is the reason the test_parsimony reviewer gives its gap verdict in the gap round tests.
const parsimonyGapReason = "the test pins the output"

// parsimonyReview returns a review of testRev whose test_parsimony reviewer gives a gap verdict for parsimonyGapReason.
func parsimonyReview() store.Review {
	return store.Review{Frozen: testRev, Verdicts: []store.ReviewVerdict{{
		Position: 1, Reviewer: "test_parsimony", Verdict: "gap", Reason: parsimonyGapReason,
	}}}
}

// TestConcludeStartsGapRoundForLiveGaps: a gap that no planner turn was given yet is live, so the conclusion gives it a
// gap round of its own.
func TestConcludeStartsGapRoundForLiveGaps(t *testing.T) {
	t.Parallel()
	got := Conclude{}.Decide(nodeWith(testRev, false), concludeRows(parsimonyReview()))
	want := Action{Kind: ActGapRound, Gaps: []Gap{{
		Key: "reviewer:test_parsimony", Reason: "reviewer test_parsimony: " + parsimonyGapReason,
	}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Decide() = %+v, want %+v", got, want)
	}
}

// TestConcludeLeavesOnlyDeclaredGapsOutOfGapRound: a gap the latest turn declared is not live, and a gap that has had
// three planner turns still is, so the round gives a turn to every gap the planner did not declare.
func TestConcludeLeavesOnlyDeclaredGapsOutOfGapRound(t *testing.T) {
	t.Parallel()
	review := store.Review{Frozen: testRev, Verdicts: []store.ReviewVerdict{
		{Position: 1, Reviewer: "declared", Verdict: "gap", Reason: "declared reason"},
		{Position: 2, Reviewer: "turned", Verdict: "gap", Reason: "turned reason"},
		{Position: 3, Reviewer: "live", Verdict: "gap", Reason: "live reason"},
	}}
	rows := concludeRows(review)
	rows.Unresolvable = []store.GapDeclaration{{
		Gap: "reviewer:declared", Reason: "declared reason", Recommended: store.ChoiceRelease,
	}}
	rows.GapTurns = []store.GapTurn{
		{Gap: "reviewer:turned", Turn: 1, Reason: "first turn"},
		{Gap: "reviewer:turned", Turn: 2, Reason: "second turn"},
		{Gap: "reviewer:turned", Turn: 3, Reason: "third turn"},
	}
	got := Conclude{}.Decide(nodeWith(testRev, false), rows)
	want := Action{Kind: ActGapRound, Gaps: []Gap{
		{Key: "reviewer:turned", Reason: "reviewer turned: turned reason"},
		{Key: "reviewer:live", Reason: "reviewer live: live reason"},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Decide() = %+v, want %+v", got, want)
	}
}

// TestConcludeEndsWithGapsOnceNoGapIsLive: once the planner declares the gap, the conclusion ends with gaps, with the
// body and a question that lists the planner's reason and each turn's reason. A gap declared with correct gets the
// question that recommends correct, and a gap declared with release the one that recommends release.
func TestConcludeEndsWithGapsOnceNoGapIsLive(t *testing.T) {
	t.Parallel()
	body := EndingBody(phaseEndedWithGaps, []string{"reviewer test_parsimony: " + parsimonyGapReason}, nil)
	spent := concludeRows(parsimonyReview())
	spent.GapTurns = []store.GapTurn{
		{Gap: "reviewer:test_parsimony", Turn: 1, Reason: "first answer"},
		{Gap: "reviewer:test_parsimony", Turn: 2, Reason: "second answer"},
	}
	spent.Unresolvable = []store.GapDeclaration{{
		Gap: "reviewer:test_parsimony", Reason: "the test needs the owner", Recommended: store.ChoiceCorrect,
	}}
	declared := concludeRows(parsimonyReview())
	declared.Unresolvable = []store.GapDeclaration{{
		Gap: "reviewer:test_parsimony", Reason: "the owner decides", Recommended: store.ChoiceRelease,
	}}
	tests := []struct {
		name string
		rows Rows
		want store.GapsQuestion
	}{
		{
			name: "gap declared with correct asks correct with each turn's reason",
			rows: spent,
			want: store.GapsQuestion{
				Gaps: []string{"reviewer test_parsimony: " + parsimonyGapReason +
					" (planner: the test needs the owner; gap round G1: first answer; gap round G2: second answer)"},
				Recommended: store.ChoiceCorrect,
				Why:         "correct for: reviewer:test_parsimony",
			},
		},
		{
			name: "gap declared with release asks release",
			rows: declared,
			want: store.GapsQuestion{
				Gaps: []string{"reviewer test_parsimony: " + parsimonyGapReason +
					" (planner: the owner decides)"},
				Recommended: store.ChoiceRelease,
				Why:         "the planner recommends release for every gap",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Conclude{}.Decide(nodeWith(testRev, false), tc.rows)
			want := Action{
				Kind: ActEnd, Outcome: outcomePassed, Phase: phaseEndedWithGaps, Output: body, Question: tc.want,
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("Decide() = %+v, want %+v", got, want)
			}
		})
	}
}

// TestConcludeHoldsGapRoundWhilePaused: a paused epic with a live gap gives no action, so no gap round starts while the
// owner has paused it.
func TestConcludeHoldsGapRoundWhilePaused(t *testing.T) {
	t.Parallel()
	rows := concludeRows(parsimonyReview())
	rows.Epic.Paused = true
	got := Conclude{}.Decide(nodeWith(testRev, false), rows)
	if want := (Action{Kind: ActNone}); !reflect.DeepEqual(got, want) {
		t.Errorf("Decide() = %+v, want %+v", got, want)
	}
}
