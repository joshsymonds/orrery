package interpret

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// TestCleanReviewPlansNothingConcludesWithoutTurn: after an end-of-epic review that confirmed no finding and holds no
// gap, the correction loop ends with no fix plan run and no ledger trigger, and no planner turn is taken between the
// review and conclude: the epic's turn count when the review starts is the count when conclude ends, and conclude ends
// passed.
func TestCleanReviewPlansNothingConcludesWithoutTurn(t *testing.T) {
	t.Parallel()
	turnsAtReview, turnsAtConclude := -1, -1
	turn := func(t *testing.T, s *store.Store) []string {
		t.Helper()
		turns := len(epicOf(t, s).Turns)
		if _, ok := reviewLoopRunAt(runsOf(t, s), reviewLoopReview); ok && turnsAtReview < 0 {
			turnsAtReview = turns
		}
		if conclude, ok := reviewLoopRunAt(runsOf(t, s), "conclude"); ok && conclude.State == store.NodeEnded &&
			turnsAtConclude < 0 {
			turnsAtConclude = turns
		}
		return reviewLoopPlanTurn(t, s)
	}
	got := reviewLoopCaseWith(t, reviewLoopHoldsScript(), turn)

	if turnsAtReview < 0 {
		t.Fatal("the review run never started")
	}
	if turnsAtConclude < 0 {
		t.Fatal("the conclude run never ended")
	}
	if turnsAtReview < 1 {
		t.Errorf("turns when the review started = %d, want the epic's created turn counted", turnsAtReview)
	}
	if turnsAtConclude != turnsAtReview {
		t.Errorf("turns at conclude = %d, want the %d the review started with: a planner turn was taken",
			turnsAtConclude, turnsAtReview)
	}
	for _, cause := range got.causes {
		if strings.HasPrefix(cause, "ledger round") {
			t.Errorf("planner turn cause = %q, want no ledger trigger for a review that left nothing to correct", cause)
		}
	}
	if _, ok := reviewLoopRunAt(runsOf(t, got.s), "correct@1/fix"); ok {
		t.Error("the round 1 fix plan ran, want none: the review left nothing to correct")
	}
	if loop := runAt(t, got.s, "correct"); loop.State != store.NodeEnded {
		t.Errorf("correct loop state = %q, want ended", loop.State)
	}
	if conclude := runAt(t, got.s, "conclude"); conclude.Outcome != "passed" {
		t.Errorf("conclude outcome = %q, want passed", conclude.Outcome)
	}
}

// TestCleanRoundPlansNothingEndsTheLoop: a round 2 whose closure left no open finding and no gap ends the correction
// loop with no plan run. Round 1's closure ended failed, and the finding it checked is closed in round 1, so round 2 has
// no work for its plan.
func TestCleanRoundPlansNothingEndsTheLoop(t *testing.T) {
	t.Parallel()
	closedInRound1 := store.Review{
		Frozen: "0123abc",
		Rounds: []store.ReviewRound{{Round: 1, Outcome: "failed"}},
		Ledger: []store.LedgerFinding{{
			ID: "security-1", Reviewer: "security", Result: "confirmed", Claim: "the claim", Citation: "the citation",
			Location: "the location", Evidence: "the evidence", Reason: "the reason",
			Closures: []store.Closure{{Finding: "security-1", Round: 1, Result: "closed", Reason: "checked"}},
		}},
	}
	turns := []store.EpicTurn{turnAt(1, "complete")}
	tasks := []store.ChangeTask{doneTask(1, 1)}
	decideCases(t, []decideCase{
		{
			name: "round 2 with nothing left open ends the loop with no plan run",
			flow: []workflow.Node{builtInCorrect(t)},
			rows: ledgerCorrecting(
				rowsOf(turns, tasks, correctLoop(2), correctFix(1), correctClosure(1)),
				closedInRound1,
			),
			want: []Action{{Kind: ActEnd, Ends: []store.NodeEnd{{Path: "correct"}}}},
		},
	})
}
