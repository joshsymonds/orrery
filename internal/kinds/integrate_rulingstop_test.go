package kinds

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestRulingStopIntegrateGateSaysStoppedByARuling: a Done gate that a ruling stopped, which keeps TimedOut true, is
// signed and reported as stopped by a ruling with the ruling's reason, not as timed out or as running past its limit. A
// gate that timed out on its own still says so.
func TestRulingStopIntegrateGateSaysStoppedByARuling(t *testing.T) {
	t.Parallel()
	stopped := failedGate{name: "just check", check: store.NodeCheck{
		TimedOut: true, Exit: -1, Stopped: "the owner stopped the run",
	}}
	if got, want := gateSignature(stopped), "gate just check stopped by a ruling"; got != want {
		t.Errorf("gateSignature of a stopped gate = %q, want %q", got, want)
	}
	const failedPrefix = "Done gate just check failed on commit cand-1: "
	wantStopped := failedPrefix + "it was stopped by a ruling: the owner stopped the run."
	if got := gateFailure("cand-1", stopped, nil); got != wantStopped {
		t.Errorf("gateFailure of a stopped gate = %q, want %q", got, wantStopped)
	}
	timedOut := failedGate{name: "just check", check: store.NodeCheck{TimedOut: true, Exit: -1}}
	wantTimedOut := failedPrefix + "it ran past its limit and was killed."
	if got := gateFailure("cand-1", timedOut, nil); got != wantTimedOut {
		t.Errorf("gateFailure of a gate that timed out = %q, want %q", got, wantTimedOut)
	}
}

// TestRulingStopIntegrateReproductionEndsUnjudged: a reproduction a ruling stopped ends like one killed at its limit:
// it gets no judge, and the integrate goes on with the reproductions of the other test items.
func TestRulingStopIntegrateReproductionEndsUnjudged(t *testing.T) {
	t.Parallel()
	epic := reproEpic()
	captured := []store.EvidenceRun{
		greenCapture("capture R1", true), greenCapture("capture R2", true), greenCapture("capture R3", true),
	}
	stoppedR1 := store.NodeCheck{
		ID: workID("repro R1"), State: store.NodeEnded, Exit: -1, TimedOut: true, Stopped: "the owner stopped the run",
	}
	// rows returns the epic with its captures green, its Done gates passed, and checks and rulings.
	rows := func(checks []store.NodeCheck, rulings []store.ReproRuling) Rows {
		return Rows{Epic: epic, Checks: append(gatesPassed(), checks...), Evidence: captured, Rulings: rulings}
	}
	const allGreen = "R1 green\nR2 green\nR3 green"
	cases := []decideCase{
		{
			"stopped reproduction gets no judge while the other test item's does",
			batchNode(testRev, composedOne(), true),
			rows([]store.NodeCheck{stoppedR1, passedCheck("repro R3")}, nil),
			reproJudgeAction(ReproJudgeStart, "R3", "repro R3", 0),
		},
		{
			"stopped reproduction adds no cause and the integrate advances",
			batchNode(testRev, composedOne(), true),
			rows([]store.NodeCheck{stoppedR1, passedCheck("repro R3")}, []store.ReproRuling{
				ruled("repro R3", evidence.VerdictHolds),
			}),
			Action{Kind: ActAdvance, Output: allGreen},
		},
	}
	checkDecisions(t, Integrate{}, cases)
}
