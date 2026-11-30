package stage

import (
	"reflect"
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepEndsAt returns the time the step-end tests end a step at: a minute after the stage tests' clock, which is when the
// step starts.
func stepEndsAt() time.Time {
	return stageResearchNow().Add(time.Minute)
}

// endStepAt applies ops to the store at the time at, so that a step ends at it.
func endStepAt(t *testing.T, fx stageResearchFixture, at time.Time, ops ...store.EngineOp) {
	t.Helper()
	if err := fx.store.ApplyEngine(t.Context(), ops, at); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
}

// startStepEndsResearch starts a research step on stageDesign through the Stage service, with no session header, and
// returns its id.
func startStepEndsResearch(t *testing.T, fx stageResearchFixture) string {
	t.Helper()
	req := connect.NewRequest(&v1.ResearchRequest{
		Design: stageDesign, Repository: "/repo", Revision: "abc1234", Question: "Does Foo call Bar?",
	})
	req.Header().Set(protocol.HeaderSession, "session-one")
	reply, err := fx.service.Research(t.Context(), req)
	if err != nil {
		t.Fatalf("Research: %v", err)
	}
	return reply.Msg.GetStep().GetStep()
}

// onlyStageStep returns the one step GetStage reports for stageDesign, failing t when it reports another number.
func onlyStageStep(t *testing.T, fx stageResearchFixture) *v1.StageStep {
	t.Helper()
	steps := stageSteps(t, fx.service)
	if len(steps) != 1 {
		t.Fatalf("stage steps = %v, want exactly one", steps)
	}
	return steps[0]
}

// TestDesignStepEndsReturnedStepServesEndWithNoReason checks that a step that returned serves the time it ended and no
// reason, since a step that kept its return says nothing of why it ended. The records it read are none, as the research
// step read none.
func TestDesignStepEndsReturnedStepServesEndWithNoReason(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	id := startStepEndsResearch(t, fx)
	endStepAt(t, fx, stepEndsAt(),
		store.StepReturn{ID: id, Result: stageResearchReturn},
		store.StepEnd{ID: id, End: "returned", Status: "done"},
	)

	got := onlyStageStep(t, fx)
	if got.GetStatus() != "done" || got.GetReport() != stageResearchReturn {
		t.Fatalf("step = %v, want status done with the return as its report", got)
	}
	if got.GetEnded() != stepEndsAt().Unix() {
		t.Fatalf("Ended = %d, want %d, the time the step ended", got.GetEnded(), stepEndsAt().Unix())
	}
	if got.GetReason() != "" {
		t.Fatalf("Reason = %q, want none for a step that returned", got.GetReason())
	}
	if len(got.GetReads()) != 0 {
		t.Fatalf("Reads = %v, want none for a research step that read no record", got.GetReads())
	}
}

// TestDesignStepEndsFailedStepServesEndAndReason checks that a failed step serves the time it ended and the reason the
// store kept for the failure, with no return to say so.
func TestDesignStepEndsFailedStepServesEndAndReason(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	id := startStepEndsResearch(t, fx)
	const reason = "checks failed: the scout ran out of budget"
	endStepAt(t, fx, stepEndsAt(),
		store.StepEnd{ID: id, End: "failed", Status: "failed", Reason: reason},
	)

	got := onlyStageStep(t, fx)
	if got.GetStatus() != "failed" {
		t.Fatalf("Status = %q, want failed", got.GetStatus())
	}
	if got.GetEnded() != stepEndsAt().Unix() {
		t.Fatalf("Ended = %d, want %d, the time the step ended", got.GetEnded(), stepEndsAt().Unix())
	}
	if got.GetReason() != reason {
		t.Fatalf("Reason = %q, want the stored reason %q", got.GetReason(), reason)
	}
}

// TestDesignStepEndsReturnlessStepServesEndAsReason checks that a step that ended with no return and no stored reason
// serves its end value as its reason, so that it says why it ended: here, that the engine restarted.
func TestDesignStepEndsReturnlessStepServesEndAsReason(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	id := startStepEndsResearch(t, fx)
	endStepAt(t, fx, stepEndsAt(),
		store.StepEnd{ID: id, End: "engine_restarted"},
	)

	got := onlyStageStep(t, fx)
	if got.GetReport() != "" {
		t.Fatalf("Report = %q, want none for a step that kept no return", got.GetReport())
	}
	if got.GetEnded() != stepEndsAt().Unix() {
		t.Fatalf("Ended = %d, want %d, the time the step ended", got.GetEnded(), stepEndsAt().Unix())
	}
	if got.GetReason() != "engine_restarted" {
		t.Fatalf("Reason = %q, want the end value engine_restarted", got.GetReason())
	}
}

// TestDesignStepEndsSteelmanReadsOnceEnded checks that a steelman pass serves the records it read once it has ended:
// the contract at the version the discovery read, with the time it ended and no reason, as it returned. The reads were
// recorded when the pass started, and they are served from the end.
func TestDesignStepEndsSteelmanReadsOnceEnded(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	reply, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{})
	if err != nil {
		t.Fatalf("Steelman: %v", err)
	}
	id := reply.GetStep().GetStep()
	endStepAt(t, fx, stepEndsAt(),
		store.StepReturn{ID: id, Result: ledgerDiscoveryReturn(t)},
		store.StepEnd{ID: id, End: "returned", Status: "done"},
	)

	got := onlyStageStep(t, fx)
	if got.GetEnded() != stepEndsAt().Unix() || got.GetReason() != "" {
		t.Fatalf("Ended, Reason = %d, %q, want %d and no reason for a returned pass",
			got.GetEnded(), got.GetReason(), stepEndsAt().Unix())
	}
	want := []*v1.StageStepRead{{Contract: steelmanIDA, Version: 1}}
	if !reflect.DeepEqual(got.GetReads(), want) {
		t.Fatalf("Reads = %v, want the discovery's read of %s at version 1, %v", got.GetReads(), steelmanIDA, want)
	}
}

// TestDesignStepEndsRunningStepHasNone checks that a running step serves no end time, no reason and no reads, even
// though a steelman pass records the reads of its packet when it starts.
func TestDesignStepEndsRunningStepHasNone(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	if _, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{}); err != nil {
		t.Fatalf("Steelman: %v", err)
	}

	got := onlyStageStep(t, fx)
	if got.GetStatus() != "running" {
		t.Fatalf("Status = %q, want running", got.GetStatus())
	}
	if got.GetEnded() != 0 || got.GetReason() != "" || len(got.GetReads()) != 0 {
		t.Fatalf("running step has Ended %d, Reason %q, Reads %v, want none of them",
			got.GetEnded(), got.GetReason(), got.GetReads())
	}
}
