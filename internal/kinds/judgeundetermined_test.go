package kinds

import (
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// judgeMissing is the reason the judge of an undetermined capture gives: what it found missing.
const judgeMissing = "the log shows no test; missing evidence: the output of TestSuite"

// undeterminedRun returns an ended capture with the work id that ran and exited 0, and that its judge found
// undetermined, with judgeMissing as its reason.
func undeterminedRun(id string) store.EvidenceRun {
	return store.EvidenceRun{
		ID: id, Phase: evidence.PhaseGreen, State: runEnded, Verdict: evidence.VerdictUndetermined,
		JudgeReason: judgeMissing,
	}
}

// TestJudgeUndeterminedCapture: a capture its judge found undetermined was judged, so it is never a failed capture. For
// a Requirement green at the stored base its earlier verdict carries, with a note that names what the judge found; for
// one that is not, the Requirement is not yet green, and its line names what the judge found missing. Neither is a
// cause.
func TestJudgeUndeterminedCapture(t *testing.T) {
	t.Parallel()
	node := checkedMerge()
	carried := "R1 green: the judge found undetermined its exit-0 capture (" + judgeMissing +
		"), so its verdict at the stored base base-1 carries"
	checkDecisions(t, TakeMain{}, []decideCase{
		{
			"a Requirement green at the base carries", node,
			restingRows(gatesPassed(), undeterminedRun(workID("capture R1"))),
			Action{Kind: ActAdvance, Output: mergedLine + carried + "\nR2 not yet green\nR3 not yet green"},
		},
	})
}

// TestJudgeUndeterminedGreenAtNeedsTheBase: GreenAt counts a passed run's judgeless capture as green, since only the
// carry lets a passed run hold one, but an undetermined capture only when its Requirement was green at the run's base:
// a passed run may hold an undetermined capture of a Requirement it never made green.
func TestJudgeUndeterminedGreenAtNeedsTheBase(t *testing.T) {
	t.Parallel()
	batch, green := greenBatch()
	passing := store.NodeRun{
		ID: "carry-run", Kind: kindTakeMain, Attempt: 1, State: store.NodeEnded, Outcome: outcomePassed,
		Revision: "cand-1",
	}
	rows := Rows{
		Epic:     integrateEpic(),
		Runs:     []store.NodeRun{batch, passing},
		Evidence: []store.EvidenceRun{green, undeterminedRun(store.NodeWorkID("carry-run", 1, "capture R1"))},
	}
	if got := GreenAt(rows, "cand-1"); !reflect.DeepEqual(got, map[string]bool{}) {
		t.Errorf("GreenAt(cand-1) = %v, want none: the run's base names no green for its undetermined capture", got)
	}
}
