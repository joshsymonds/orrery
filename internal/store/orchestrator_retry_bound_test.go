package store

import (
	"context"
	"fmt"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// retryBoundCheck is the node the node park tests park and retry.
const retryBoundCheck = "check"

// startCheckRun starts the check node of claimEpic at its first attempt.
func startCheckRun(t *testing.T, s *Store) {
	t.Helper()
	runs := []NodeRun{{Path: retryBoundCheck, ID: "id-check", Node: retryBoundCheck, Kind: "gate", Attempt: 1}}
	if err := s.StartNodes(context.Background(), claimEpic, runs, nil, claimedAt()); err != nil {
		t.Fatalf("StartNodes: %v", err)
	}
}

// parkCheckRun parks the running check node of claimEpic at attempt, as a node park with reason.
func parkCheckRun(t *testing.T, s *Store, attempt int64, reason string) {
	t.Helper()
	if err := s.ParkNode(context.Background(), claimEpic, retryBoundCheck, attempt, "failed", "no verdict",
		ParkClassNode, reason, completedAt()); err != nil {
		t.Fatalf("ParkNode: %v", err)
	}
}

// handOverQuestionOf returns the open park question of a park the planner handed over with text, at seq 1. The planner
// held the park when the owner's question opened, so the question offers other.
func handOverQuestionOf(text string) EpicQuestion {
	question := parkQuestionOf(1, text)
	question.OffersOther = true
	return question
}

// retryCheck is the action that reruns the check node, for reason.
func retryCheck(reason string) EpicActionInput {
	return EpicActionInput{Kind: ActionRetryNode, Node: retryBoundCheck, Reason: reason}
}

// retryBoundTask is a task that claims the Requirement R1, planned under title.
func retryBoundTask(title string) EpicTaskInput {
	return EpicTaskInput{Title: title, Deliverable: title + " works", Requirements: []string{"R1"}, Gate: "check"}
}

// pendingCauses returns the causes of the triggers of claimEpic that are pending, in trigger order.
func pendingCauses(t *testing.T, s *Store) []string {
	t.Helper()
	history, err := s.EpicHistory(context.Background(), claimEpic)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	var causes []string
	for _, trigger := range history.Triggers {
		if trigger.State == triggerPending {
			causes = append(causes, trigger.Cause)
		}
	}
	return causes
}

// completePlannerTurn claims the next planner turn of claimEpic and completes it with plan.
func completePlannerTurn(t *testing.T, s *Store, plan EpicPlan) {
	t.Helper()
	turn := claimTurnOf(t, s)
	if err := s.CompleteTurn(context.Background(), claimEpic, turn.Seq, plan, completedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
}

// carryOutPending carries out each pending action of claimEpic in position order.
func carryOutPending(t *testing.T, s *Store) {
	t.Helper()
	for _, action := range pendingActionsOf(t, s, claimEpic) {
		if _, err := s.CarryOutAction(context.Background(), action, closeAt()); err != nil {
			t.Fatalf("CarryOutAction of action %d of turn %d: %v", action.Position, action.Turn, err)
		}
	}
}

// retryBoundFailedTrigger adds the pending trigger T<seq>-failed of claimEpic with the cause a failed task had, at the
// closeAt time the action was carried out. A fail_task climbs the task and adds no trigger, so this stands in for the
// one ReplacedEpicTask reads, which the turn that plans the replacing task consumes.
func retryBoundFailedTrigger(t *testing.T, s *Store, seq int64, reason string) {
	t.Helper()
	if err := s.fixtureQueries().InsertEpicTrigger(context.Background(), sqlcgen.InsertEpicTriggerParams{
		Epic: claimEpic, ID: fmt.Sprintf("T%d-failed", seq), Cause: fmt.Sprintf("task T%d failed: %s", seq, reason),
		State: triggerPending, Turn: 0, Created: closeAt().Unix(),
	}); err != nil {
		t.Fatalf("insert failure trigger of task %d: %v", seq, err)
	}
}

// parkTaskBuild parks task seq of claimEpic as a task park with reason, moving its build from the zero build.
func parkTaskBuild(t *testing.T, s *Store, seq int64, reason string) {
	t.Helper()
	to := TaskBuild{Stage: "red", Base: "base-rev", Held: "parked"}
	if err := s.ParkTask(context.Background(), claimEpic, seq, TaskBuild{}, to, ParkClassTask, reason,
		completedAt()); err != nil {
		t.Fatalf("ParkTask of task %d: %v", seq, err)
	}
}
