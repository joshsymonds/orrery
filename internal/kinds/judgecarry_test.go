package kinds

import (
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// judgeGaveNone is the reason the judge of a capture gives when it gives no verdict on the capture, and carryNote the
// note the line of R1 has when its capture is carried at the stored base base-1.
const (
	judgeGaveNone = "judge gave no verdict twice"
	carryNote     = "R1 green: the judge gave no verdict on its exit-0 capture (" + judgeGaveNone +
		"), so its verdict at the stored base base-1 carries"
)

// noVerdictRun returns an ended capture with the work id that ran and exited 0, yet whose judge gave no verdict.
func noVerdictRun(id string) store.EvidenceRun {
	return store.EvidenceRun{ID: id, Phase: evidence.PhaseGreen, State: runEnded, JudgeReason: judgeGaveNone}
}

// TestJudgeCarryNoVerdictCarries: a capture that ran and exited 0 but whose judge gave no verdict, for a Requirement
// green at the stored base, does not fail its node. Its earlier verdict carries, with a note, so take main advances
// and says so.
func TestJudgeCarryNoVerdictCarries(t *testing.T) {
	t.Parallel()
	t.Run("take main", func(t *testing.T) {
		t.Parallel()
		rows := restingRows(gatesPassed(), noVerdictRun(workID("capture R1")))
		checkDecisions(t, TakeMain{}, []decideCase{{
			"carried capture advances with the note", checkedMerge(), rows,
			Action{Kind: ActAdvance, Output: mergedLine + carryNote + "\nR2 not yet green\nR3 not yet green"},
		}})
	})
}

// TestJudgeCarryNoVerdictStillFails: a capture that did not run, timed out or exited non-zero is a cause as today, even
// for a Requirement green at the stored base, so take main fails with its capture failed and why: not captured with
// its reason, or not judged with the judge's. With no verdict it shows nothing about the Requirement, so it is not read
// as a regression from green.
func TestJudgeCarryNoVerdictStillFails(t *testing.T) {
	t.Parallel()
	const notJudged = "R1 capture failed: not judged: " + judgeGaveNone
	didNotRun := noVerdictRun(workID("capture R1"))
	didNotRun.NotCaptured = "the capture command is missing"
	timedOut := noVerdictRun(workID("capture R1"))
	timedOut.TimedOut = true
	exitedNonZero := noVerdictRun(workID("capture R1"))
	exitedNonZero.Exit = 1
	node := checkedMerge()
	checkDecisions(t, TakeMain{}, []decideCase{
		{
			"did not run", node,
			restingRows(gatesPassed(), didNotRun),
			Action{
				Kind: ActEnd, Outcome: outcomeFailed,
				Output: "R1 capture failed: not captured: the capture command is missing",
			},
		},
		{
			"timed out", node,
			restingRows(gatesPassed(), timedOut),
			Action{Kind: ActEnd, Outcome: outcomeFailed, Output: notJudged},
		},
		{
			"exited non-zero", node,
			restingRows(gatesPassed(), exitedNonZero),
			Action{Kind: ActEnd, Outcome: outcomeFailed, Output: notJudged},
		},
	})
}

// TestJudgeCarryGreenAtCountsCarried: GreenAt counts a carried capture of a passed take main run as green at the
// revision that run ran at, as the stored base the next integrate moves to.
func TestJudgeCarryGreenAtCountsCarried(t *testing.T) {
	t.Parallel()
	batch, green := greenBatch()
	carrying := store.NodeRun{
		ID: "carry-run", Kind: kindTakeMain, Attempt: 1, State: store.NodeEnded, Outcome: outcomePassed,
		Revision: "cand-1",
	}
	rows := Rows{
		Epic:     integrateEpic(),
		Runs:     []store.NodeRun{batch, carrying},
		Evidence: []store.EvidenceRun{green, noVerdictRun(store.NodeWorkID("carry-run", 1, "capture R1"))},
	}
	want := map[string]bool{"R1": true}
	if got := GreenAt(rows, "cand-1"); !reflect.DeepEqual(got, want) {
		t.Errorf("GreenAt(cand-1) = %v, want %v", got, want)
	}
}
