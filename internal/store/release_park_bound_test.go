package store

import (
	"context"
	"fmt"
	"slices"
	"testing"
)

// releaseSteps are the release steps of claimEpic in these tests. The publish step's undo is not none, so a stop at it is a
// release_step stop.
func releaseSteps() []EpicReleaseStep {
	return []EpicReleaseStep{
		{Step: "push tag", Target: "origin", Undo: "delete tag"},
		{Step: "publish", Target: "registry", Undo: "delete version"},
	}
}

// releaseParkReason is the reason of the release stop of claimEpic at the blocked round of generation n.
func releaseParkReason(n int64) string {
	return fmt.Sprintf("the release integrator stopped round %d", n)
}

// integratorRoundStop stops the release of claimEpic on the blocked round of its release integrator at generation, from a
// tip of its own, at attempt 1 with reason. A retry of such a stop is taken: it replans the round.
func integratorRoundStop(t *testing.T, s *Store, generation int64, reason string) {
	t.Helper()
	ctx := context.Background()
	if err := s.RecordRelease(ctx, claimEpic, ReleaseRun{
		Part: ReleasePartIntegrator, Position: ReleaseIntegratorPosition(generation), Attempt: 1,
		Step: "release integrator", Start: fmt.Sprintf("tip-%d", generation), End: integratorReturnedEnd,
		Reason: reason, At: claimedAt(),
	}); err != nil {
		t.Fatalf("RecordRelease of round %d: %v", generation, err)
	}
	if err := s.StopRelease(ctx, claimEpic, "release", 1, reason, claimedAt()); err != nil {
		t.Fatalf("StopRelease of round %d: %v", generation, err)
	}
}

// releaseStepStop stops the release of claimEpic at its publish step, which failed at attempt 1, with reason. That is a
// release_step stop, and a retry_epic on it replans the release.
func releaseStepStop(t *testing.T, s *Store, reason string) {
	t.Helper()
	ctx := context.Background()
	if err := s.RecordRelease(ctx, claimEpic, ReleaseRun{
		Part: ReleasePartStep, Position: 2, Attempt: 1, Step: "publish", Reason: "rejected", At: claimedAt(),
	}); err != nil {
		t.Fatalf("RecordRelease of the failed step: %v", err)
	}
	if err := s.StopRelease(ctx, claimEpic, "release", 1, reason, claimedAt()); err != nil {
		t.Fatalf("StopRelease at the failed step: %v", err)
	}
}

// requireReleasePark fails unless claimEpic holds the release_step park with reason as the planner's to answer: no
// question is open, and a pending trigger wakes the planner with the reason.
func requireReleasePark(t *testing.T, s *Store, reason string) {
	t.Helper()
	if epic := closeRow(t, s, claimEpic); epic.Parked != reason || epic.ParkClass != ParkClassReleaseStep {
		t.Errorf("park of epic = %q %q, want %q %q", epic.ParkClass, epic.Parked, ParkClassReleaseStep, reason)
	}
	if got := questionsOf(t, s); len(got) != 0 {
		t.Errorf("questions = %+v, want none: the planner answers a release stop", got)
	}
	if !slices.Contains(pendingCauses(t, s), reason) {
		t.Errorf("pending triggers = %v, want one that wakes the planner with %q", pendingCauses(t, s), reason)
	}
}
