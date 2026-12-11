package store

import (
	"testing"
)

// TestAmendmentOutcomesNameAnUndeterminedJudge: an amendment's red its judge found undetermined refuses the amendment,
// since it does not show that the new item fails at the base, and names the judge's reason; a green its judge found
// undetermined did not pass, and its outcome names the judge's reason, which says what was missing.
func TestAmendmentOutcomesNameAnUndeterminedJudge(t *testing.T) {
	t.Parallel()
	amendment := EvidenceAmendment{Base: "base-1", StoredBase: "stored-2"}
	undetermined := EvidenceRun{
		ID:          "run-1",
		Verdict:     "undetermined",
		JudgeReason: "the log names no test; missing evidence: the output of TestX",
	}
	wantRefusal := "the red run run-1 of the new item at the epic's base base-1 was judged undetermined, so it does " +
		"not show that the new item fails at the base: the log names no test; missing evidence: the output of TestX"
	if got := redRefusal(amendment, undetermined); got != wantRefusal {
		t.Errorf("redRefusal = %q, want %q", got, wantRefusal)
	}
	wantOutcome := "the green run run-1 at the stored base stored-2 did not pass: verdict undetermined, exit 0: " +
		"the log names no test; missing evidence: the output of TestX"
	if got := greenOutcome(amendment, undetermined, NodeCheck{}, ""); got != wantOutcome {
		t.Errorf("greenOutcome = %q, want %q", got, wantOutcome)
	}
}
