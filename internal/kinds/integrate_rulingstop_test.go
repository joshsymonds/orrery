package kinds

import (
	"testing"

	"strings"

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

func TestRulingStopIntegrateReproductionFailsBatch(t *testing.T) {
	t.Parallel()
	stopped := reproRan("repro R1", "overlay", -1)
	stopped.TimedOut, stopped.Stopped = true, "the owner stopped the run"
	rows := Rows{Epic: reproEpic(), Checks: append(gatesPassed(), stopped, reproRan("repro R3", "other", 0))}
	act := (Integrate{}).Decide(batchNode(testRev, plannedOne(), true), rows)
	if act.Kind != ActEnd || act.Outcome != outcomeFailed ||
		!strings.Contains(act.Output, "a ruling stopped it: the owner stopped the run") {
		t.Fatalf("stopped reproduction: %+v", act)
	}
}
