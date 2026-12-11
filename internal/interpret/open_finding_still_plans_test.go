package interpret

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/runcost"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// roundOneFixStart returns the action that starts round 1's fix plan of the ledger loop with the ledger trigger of
// cause.
func roundOneFixStart(cause string) []Action {
	return []Action{{
		Kind: ActStart, Runs: []store.NodeRun{startOf("refine@1/fix", "fix", "plan", 1)},
		Trigger: &store.NodeTrigger{
			ID:    "ledger:" + store.NodeRunID(decideEpic, "refine@1/fix", 1, "ledger"),
			Cause: cause,
		},
	}}
}

// roundOneRows returns the rows of a correcting epic whose plan has ended and whose loop runs round 1, with review as
// its review.
func roundOneRows(review store.Review) kinds.Rows {
	planDone := ended(startOf("plan", "plan", "plan", 0), "complete")
	return ledgerCorrecting(rowsOf(nil, nil, planDone, running(loopOf(1, 0))), review)
}

// TestOpenFindingStillPlansOneFinding: a round 1 with one open finding still starts its fix plan with the ledger
// trigger that lists the finding, and the loop goes on: the start is the whole action, with no end.
func TestOpenFindingStillPlansOneFinding(t *testing.T) {
	t.Parallel()
	review := store.Review{Frozen: "0123abc", Ledger: []store.LedgerFinding{{
		ID: "security-1", Reviewer: "security", Result: "confirmed", Claim: "the claim", Citation: "the citation",
		Location: "the location", Evidence: "the evidence", Reason: "the reason",
	}}}
	cause := "ledger round 1: open findings to correct\n" +
		"security-1 (security): claim: the claim; citation: the citation; location: the location; " +
		"evidence: the evidence; reason: the reason"
	decideCases(t, []decideCase{{
		name: "round 1 with one open finding starts its fix plan with the ledger trigger",
		flow: []workflow.Node{planNode(), ledgerLoop()},
		rows: roundOneRows(review),
		want: roundOneFixStart(cause),
	}})
}

// TestOpenFindingStillPlansCostRuling: a round 1 with an open cost ruling still starts its fix plan with the ledger
// trigger that lists the ruling and offers the task that cuts it or none, and the loop goes on.
func TestOpenFindingStillPlansCostRuling(t *testing.T) {
	t.Parallel()
	review := store.Review{Frozen: "0123abc", Ledger: []store.LedgerFinding{{
		ID: runcost.ReviewerName + "-1", Reviewer: runcost.ReviewerName, Result: "confirmed", Claim: "the claim",
		Citation: "the citation", Location: "the location", Evidence: "the evidence", Reason: "the reason",
	}}}
	cause := "ledger round 1: open findings to correct\n" +
		"run_cost-1 (run_cost): claim: the claim; citation: the citation; location: the location; " +
		"evidence: the evidence; reason: the reason; a cost ruling: plan a task that cuts the added time, " +
		"or plan none and the epic releases with this ruling recorded"
	decideCases(t, []decideCase{{
		name: "round 1 with an open cost ruling starts its fix plan with the ledger trigger",
		flow: []workflow.Node{planNode(), ledgerLoop()},
		rows: roundOneRows(review),
		want: roundOneFixStart(cause),
	}})
}

// TestOpenFindingStillPlansGapWithNoOpenFinding: a round 1 with a reviewer's gap and no open finding still starts its
// fix plan with the ledger trigger that names the gap to reconcile, and the loop goes on.
func TestOpenFindingStillPlansGapWithNoOpenFinding(t *testing.T) {
	t.Parallel()
	review := store.Review{Frozen: "0123abc", Verdicts: []store.ReviewVerdict{{
		Position: 1, Reviewer: "security", Verdict: "gap", Reason: "gave no verdict twice",
	}}}
	cause := "ledger round 1: no open findings; gaps to reconcile\n" +
		"gap reviewer:security: reviewer security: gave no verdict twice"
	decideCases(t, []decideCase{{
		name: "round 1 with a gap and no open finding starts its fix plan with the ledger trigger",
		flow: []workflow.Node{planNode(), ledgerLoop()},
		rows: roundOneRows(review),
		want: roundOneFixStart(cause),
	}})
}
