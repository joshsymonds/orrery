package kinds

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// regressedLine is the cause of R1 when R1 was green at the stored base base-1 and its capture exited 0 and was judged
// fails for the reason the output shows TestX failing.
const regressedLine = "R1 regressed from green at the stored base base-1: its capture exited 0 and was judged fails: " +
	"the output shows TestX failing"

// judgedFailing returns an ended capture of id that exited 0 and was judged fails, for the reason regressedLine names.
func judgedFailing(id string) store.EvidenceRun {
	return store.EvidenceRun{
		ID: id, Phase: evidence.PhaseGreen, State: runEnded, Verdict: evidence.VerdictFails,
		JudgeReason: "the output shows TestX failing",
	}
}

// greenBatch returns the take main run that passed at the stored base base-1, and its capture of R1, which passed: R1
// is green at the stored base.
func greenBatch() (store.NodeRun, store.EvidenceRun) {
	run := store.NodeRun{
		ID: "int-run", Kind: kindTakeMain, Attempt: 1, State: store.NodeEnded, Outcome: outcomePassed,
		Revision: "base-1",
	}
	capture := store.EvidenceRun{
		ID: store.NodeWorkID("int-run", 1, "capture R1"), State: runEnded, Verdict: evidence.VerdictHolds, Passed: true,
	}
	return run, capture
}

// restingRows returns the rows of an epic at rest at the stored base base-1, where R1 is green, with the checks and the
// captures of the run being decided.
func restingRows(checks []store.NodeCheck, captured ...store.EvidenceRun) Rows {
	batch, green := greenBatch()
	return Rows{
		Epic: integrateEpic(), Runs: []store.NodeRun{batch}, Checks: checks, Evidence: append(captured, green),
	}
}

// At take-main the merge must preserve the previously proved Requirement.
func checkedMerge() Node {
	node := takeNode(testRev, `{"base":"base-1","branch":"main","origin":"upstream","merge":"rev-1"}`)
	node.Run.RefsChecked = true
	return node
}

const mergedLine = "merged origin's main at upstream into the stored base base-1 as rev-1\n"

func TestJudgeCarryRegressionNamesReason(t *testing.T) {
	t.Parallel()
	t.Run("take main", func(t *testing.T) {
		t.Parallel()
		rows := restingRows(gatesPassed(), judgedFailing(workID("capture R1")))
		checkDecisions(t, TakeMain{}, []decideCase{{
			"regression names the reason", checkedMerge(), rows,
			Action{Kind: ActEnd, Outcome: outcomeFailed, Output: regressedLine},
		}})
	})

}

// TestJudgeCarryHoldsWithReasonProceeds: a capture that holds and passed proceeds with its judge's reason, as one that
// holds without one does, so take main advances with R1 green.
func TestJudgeCarryHoldsWithReasonProceeds(t *testing.T) {
	t.Parallel()
	held := greenCapture("capture R1", true)
	held.JudgeReason = "the output shows TestX passing"
	rows := restingRows(gatesPassed(), held)
	checkDecisions(t, TakeMain{}, []decideCase{{
		"held capture advances", checkedMerge(), rows,
		Action{Kind: ActAdvance, Output: mergedLine + "R1 green\nR2 not yet green\nR3 not yet green"},
	}})
}
