package enginehost

import (
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// The producer passed. A receiver can reuse the measurement and still reject
// its own assertion. A new run is warranted if the review leaves doubt.
func TestPriorCheckReceivingFailure(t *testing.T) {
	t.Parallel()
	const reuse = `{"status":"done","action":"reuse","observation":"obs","basis":"same inputs",` +
		`"reason":"same measurement","separateSample":false,"uncertainties":[]}`
	const review = `{"status":"done","reason":"measured regression","execution":"SUCCEEDED",` +
		`"executionReason":"completed","assertion":"FAILED","assertionReason":"latency exceeds the limit",` +
		`"uncertainties":`
	for _, tc := range []struct {
		name, doubts string
		rerun        bool
	}{
		{"decisive", "[]", false},
		{"uncertain", `["sample may be incomplete"]`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig := newExclusionRig(t, nil, []string{reuse, review + tc.doubts + "}"})
			rig.key.Stage = "integrate"
			rig.in.Binding.Stage = rig.key.Stage
			rig.in.Binding.Scope.Phases = []string{"check"}
			member := stageFixture("latency", rig.replay)
			rig.in.Members = []StageMember{member}
			receiver := member.Set.Inputs.Receiver
			receiver.Scope.Base, receiver.Scope.Candidate = exclusionCommit, exclusionCommit
			receiver.Phase, receiver.Obligation = "check", member.Obligation.Id
			receiver.Expectation = "latency"
			source := member.Prior[0].Attempt.GetAttempt().Consumers[0]
			source.Phase, source.Obligation, source.Expectation = receiver.Phase, receiver.Obligation, receiver.Expectation

			out, err := rig.driver.Drive(t.Context(), rig.replay.auth, rig.key, rig.in)
			if err != nil {
				t.Fatal(err)
			}
			if len(out) != 1 {
				t.Fatalf("got %d outcomes, want one", len(out))
			}
			got := out[0]
			assertion := got.Review.GetResult().GetReview().GetAssertion()
			if assertion.GetOutcome() != v1.ProofRecord_OUTCOME_FAILED ||
				assertion.Reason != "latency exceeds the limit" {
				t.Fatalf("lost receiving verdict: %v", assertion)
			}
			if tc.rerun {
				if len(rig.model.offers) != 1 || len(rig.filing.done) != 0 || got.Choice.Action != "run" {
					t.Fatalf("uncertain evidence settled or left unmeasured: %+v", got)
				}
				return
			}
			if len(rig.model.offers) != 0 || got.Choice.Action != "reuse" || len(rig.filing.done) != 1 ||
				rig.filing.done[0].VerdictID != got.Review.Id || rig.filing.done[0].Obligation != receiver.Obligation {
				t.Fatalf("choice %s, offers %d, progress %+v, want the receiving failure without a new run",
					got.Choice.Action, len(rig.model.offers), rig.filing.done)
			}
		})
	}
}
