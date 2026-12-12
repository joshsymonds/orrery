package kinds

import (
	"encoding/json"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// rulingStopCheck returns a failed check a ruling stopped with no output kept, as its gate ended.
func rulingStopCheck() store.NodeCheck {
	return store.NodeCheck{
		ID: workID("check"), State: store.NodeEnded, Exit: -1, Stopped: "a hang the owner ruled broken",
	}
}

// TestRulingStopTriageEnvironmentQuotingItsLineStands: a triage of a check a ruling stopped, which kept no output, may
// quote the line that says so as its evidence, and its environment verdict stands with that quote.
func TestRulingStopTriageEnvironmentQuotingItsLineStands(t *testing.T) {
	t.Parallel()
	check := rulingStopCheck()
	line := check.StoppedLine()
	raw, err := json.Marshal(triageReturn{Verdict: TriageEnvironment, Evidence: line, Reason: "the ruling stopped it"})
	if err != nil {
		t.Fatalf("marshal triage return: %v", err)
	}
	if failures := TriageFailures(check, raw); len(failures) > 0 {
		t.Fatalf("TriageFailures() = %q, want none for evidence quoting %q", failures, line)
	}
	triage := JudgeTriage(check, store.StepRow{End: stepDone, Result: string(raw)})
	if triage.Verdict != TriageEnvironment || triage.Evidence != line {
		t.Errorf("JudgeTriage() = %+v, want environment quoting %q", triage, line)
	}
}

// TestRulingStopTriageSignSaysStoppedByARuling: the sign of a check a ruling stopped, with no output kept, says it was
// stopped by a ruling in place of timing out, and its kind is hang.
func TestRulingStopTriageSignSaysStoppedByARuling(t *testing.T) {
	t.Parallel()
	identity := SignIdentity(rulingStopCheck(), "lint")
	if want := "lint stopped by a ruling"; identity.Sign != want || identity.Description != want {
		t.Errorf("SignIdentity() sign = %q, description = %q; want both %q", identity.Sign, identity.Description, want)
	}
	if identity.Kind != store.FailureKindHang {
		t.Errorf("SignIdentity() kind = %q, want %q", identity.Kind, store.FailureKindHang)
	}
}
