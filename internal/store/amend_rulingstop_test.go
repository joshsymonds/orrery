package store

import (
	"testing"
)

// TestRulingStopAmendmentOutcomeNamesTheRuling: an amendment whose reproduction at the epic's base a ruling stopped
// says so, with the ruling's reason, in place of timed out, though a stopped check keeps TimedOut true; a reproduction
// that timed out on its own still says timed out.
func TestRulingStopAmendmentOutcomeNamesTheRuling(t *testing.T) {
	t.Parallel()
	amendment := EvidenceAmendment{Base: "base-1", StoredBase: "stored-2", ReproCheck: "repro-1"}
	green := EvidenceRun{ID: "green-1", Passed: true}
	const outcome = "the green run green-1 at the stored base stored-2 passed; " +
		"its reproduction repro-1 at the epic's base "
	stopped := NodeCheck{ID: "repro-1", TimedOut: true, Stopped: "the owner stopped the run"}
	wantStopped := outcome + "was stopped by a ruling: the owner stopped the run"
	if got := greenOutcome(amendment, green, stopped, ""); got != wantStopped {
		t.Errorf("greenOutcome for a stopped reproduction = %q, want %q", got, wantStopped)
	}
	timedOut := NodeCheck{ID: "repro-1", TimedOut: true}
	if got := greenOutcome(amendment, green, timedOut, ""); got != outcome+"timed out" {
		t.Errorf("greenOutcome for a reproduction that timed out = %q, want %q", got, outcome+"timed out")
	}
}
