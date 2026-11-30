package store

import (
	"context"
	"fmt"
	"reflect"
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

// missingTaskRefusal is the refusal of a send_back action on claimEpic that names a task the epic does not hold.
const missingTaskRefusal = "task 9 of epic " + claimEpic + " does not exist"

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
// question is open, a pending trigger wakes the planner with the reason, and the park's history is its own.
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
	if history := parkHistoryOf(t, s); history.Park != reason {
		t.Errorf("park history = %+v, want the history of the release stop %q", history, reason)
	}
}

// TestReleaseStopsInARowStayThePlanners checks that release_step parks on one release all stay the planner's: five
// stops in a row, each answered by a taken retry_epic, open no question, and the fifth's history holds the four stops
// before it on the release's chain, the four retries, and those four stops as parks with no progress since.
func TestReleaseStopsInARowStayThePlanners(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	startRelease(t, s, releaseSteps())
	const retry = "the release runs again from the round's tip"
	var earlier, retries []string
	for n := int64(1); n <= 5; n++ {
		reason := releaseParkReason(n)
		integratorRoundStop(t, s, n, reason)
		requireReleasePark(t, s, reason)
		if n == 5 {
			break
		}
		earlier = append(earlier, reason)
		retries = append(retries, "retry epic: "+retry+" (taken)")
		answerPark(t, s, retryEpicAction(retry))
		if epic := closeRow(t, s, claimEpic); epic.Parked != "" {
			t.Fatalf("park after retry %d = %q %q, want none: the retry is taken", n, epic.ParkClass, epic.Parked)
		}
	}
	history := parkHistoryOf(t, s)
	if !reflect.DeepEqual(history.Earlier, earlier) || !reflect.DeepEqual(history.Actions, retries) ||
		history.Streak != 4 {
		t.Errorf("history of the fifth stop = %+v, want earlier %q, actions %q and a streak of 4", history, earlier,
			retries)
	}
}

// TestReleaseStopParksCountInTheStreak checks that a release_step park counts in the no-progress streak as any planner
// park does: a release stop after three node parks with no progress counts the three, and a node park after the stop
// counts the stop too.
func TestReleaseStopParksCountInTheStreak(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	startRelease(t, s, releaseSteps())
	for n := 1; n <= 3; n++ {
		parkChainNode(t, s, n)
		answerPark(t, s, retryEpicAction("the check runs again"))
	}
	const reason = "the publish step failed"
	releaseStepStop(t, s, reason)
	requireReleasePark(t, s, reason)
	if got := parkHistoryOf(t, s).Streak; got != 3 {
		t.Errorf("streak of the release stop = %d, want the 3 node parks before it", got)
	}
	answerPark(t, s, retryEpicAction("the release runs again"))

	parkChainNode(t, s, 4)
	requirePlannerPark(t, s, 4)
	if got := parkHistoryOf(t, s).Streak; got != 4 {
		t.Errorf("streak of the node park after the release stop = %d, want 4, the stop among them", got)
	}
}

// TestReleaseStopRefusalsWakeThePlanner checks that refused actions on a release_step park leave it the planner's: two
// refused send_back actions, each naming a task the epic does not hold, open no question, the refusal of the last is
// the one pending trigger, and the park's history lists both refusals.
func TestReleaseStopRefusalsWakeThePlanner(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	startRelease(t, s, releaseSteps())
	reason := "the publish step failed"
	releaseStepStop(t, s, reason)
	for range 2 {
		answerPark(t, s, EpicActionInput{Kind: ActionSendBack, Task: 9, Reason: "the publish step runs again"})
	}

	if epic := closeRow(t, s, claimEpic); epic.ParkClass != ParkClassReleaseStep || epic.Parked != reason {
		t.Errorf("park of epic after two refusals = %q %q, want %q %q", epic.ParkClass, epic.Parked,
			ParkClassReleaseStep, reason)
	}
	if got := questionsOf(t, s); len(got) != 0 {
		t.Errorf("questions after two refusals = %+v, want none: the planner answers a release stop", got)
	}
	want := []string{"planner send back task 9 refused: " + missingTaskRefusal}
	if got := pendingCauses(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("pending triggers after two refusals = %v, want %v", got, want)
	}
	refused := "send back task 9: the publish step runs again (refused: " + missingTaskRefusal + ")"
	if got := parkHistoryOf(t, s).Actions; !reflect.DeepEqual(got, []string{refused, refused}) {
		t.Errorf("actions in the history after two refusals = %q, want both refusals", got)
	}
}
