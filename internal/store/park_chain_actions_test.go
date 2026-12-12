package store

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// parkedCheck is the node the park chain tests park and retry.
const parkedCheck = "check"

// startCheckRun starts the check node of claimEpic at its first attempt.
func startCheckRun(t *testing.T, s *Store) {
	t.Helper()
	runs := []NodeRun{{Path: parkedCheck, ID: "id-check", Node: parkedCheck, Kind: "gate", Attempt: 1}}
	if err := s.StartNodes(context.Background(), claimEpic, runs, nil, claimedAt()); err != nil {
		t.Fatalf("StartNodes: %v", err)
	}
}

// parkCheckRun parks the running check node of claimEpic at attempt, as a node park with reason.
func parkCheckRun(t *testing.T, s *Store, attempt int64, reason string) {
	t.Helper()
	if err := s.ParkNode(context.Background(), claimEpic, parkedCheck, attempt, "failed", "no verdict",
		ParkClassNode, reason, completedAt()); err != nil {
		t.Fatalf("ParkNode: %v", err)
	}
}

// retryCheck is the action that reruns the check node, for reason.
func retryCheck(reason string) EpicActionInput {
	return EpicActionInput{Kind: ActionRetryNode, Node: parkedCheck, Reason: reason}
}

// retryOther is the action that reruns the node other, which is never parked, so the engine refuses it, for reason.
func retryOther(reason string) EpicActionInput {
	return EpicActionInput{Kind: ActionRetryNode, Node: "other", Reason: reason}
}

// otherNotParked is the refusal of retryOther on claimEpic, which names the parked check run a retry does rerun.
const otherNotParked = "node other of epic " + claimEpic + " is not parked; a retry of one of these paths reruns it: " +
	"check (parked)"

// chainTask is a task that claims the Requirement R1, planned under title.
func chainTask(title string) EpicTaskInput {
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
func completePlannerTurn(t *testing.T, s *Store, plan PlannerTurnResult) {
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

// failedTaskTrigger adds the pending trigger T<seq>-failed of claimEpic with the cause a failed task had, at the
// closeAt time the action was carried out. A fail_task climbs the task and adds no trigger, so this stands in for the
// one ReplacedEpicTask reads, which the turn that plans the replacing task consumes.
func failedTaskTrigger(t *testing.T, s *Store, seq int64, reason string) {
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

// taskParkOf returns the park task seq of epic holds, as the store reads it back: the zero TaskPark for a task that is
// not parked.
func taskParkOf(t *testing.T, s *Store, epic string, seq int64) TaskPark {
	t.Helper()
	row, err := s.Epic(context.Background(), epic)
	if err != nil {
		t.Fatalf("Epic %s: %v", epic, err)
	}
	for _, task := range row.Tasks {
		if task.Seq == seq {
			return task.Park
		}
	}
	t.Fatalf("epic %s has no task %d", epic, seq)
	return TaskPark{}
}

// taskParkHistory returns the history of the park task seq of epic holds, read from the chain its park row joins as
// ParkHistory reads the planner park an epic holds. An epic holding no planner park has the zero ParkHistory, so a task
// park's history is read here.
func taskParkHistory(t *testing.T, s *Store, epic string, seq int64) ParkHistory {
	t.Helper()
	ctx := context.Background()
	queries := sqlcgen.New(s.read)
	head, err := epicHead(ctx, queries, epic)
	if err != nil {
		t.Fatalf("epicHead: %v", err)
	}
	held, found, err := latestParkOf(ctx, queries, epic, ParkClassTask, taskSubject(seq))
	if err != nil {
		t.Fatalf("latestParkOf: %v", err)
	}
	if !found {
		t.Fatalf("task %d of %s has no park row", seq, epic)
	}
	history, err := readParkHistory(ctx, queries, epic, head, held)
	if err != nil {
		t.Fatalf("readParkHistory: %v", err)
	}
	return history
}

// requireCheckPark fails unless claimEpic holds the node park reason as the planner's: no question is open, no tell was
// added, and the one pending trigger is want, which wakes the planner.
func requireCheckPark(t *testing.T, s *Store, reason, want string) {
	t.Helper()
	if epic := closeRow(t, s, claimEpic); epic.Parked != reason || epic.ParkClass != ParkClassNode {
		t.Errorf("park of epic = %q %q, want %q %q", epic.ParkClass, epic.Parked, ParkClassNode, reason)
	}
	if got := questionsOf(t, s); len(got) != 0 {
		t.Errorf("questions = %+v, want none: the planner answers a planner park", got)
	}
	if got := moveTellsOf(context.Background(), t, s); len(got) != 0 {
		t.Errorf("tells = %q, want none: a planner park tells no one", got)
	}
	if got := pendingCauses(t, s); !reflect.DeepEqual(got, []string{want}) {
		t.Errorf("pending triggers = %v, want %v", got, []string{want})
	}
}

// TestParkChainRepeatedParkAfterOneActionWakesThePlanner checks that a node park which returns after one planner action
// on its node wakes the planner again, even with a different reason: the park is stored as the node class, opens no
// question, adds no tell, and adds one pending park trigger whose cause is the new reason.
func TestParkChainRepeatedParkAfterOneActionWakesThePlanner(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	startCheckRun(t, s)
	parkCheckRun(t, s, 1, "no verdict at attempt 1")
	completePlannerTurn(t, s, PlannerTurnResult{Actions: []EpicActionInput{retryCheck("the verdict file was missing")}})
	carryOutPending(t, s)

	const again = "no verdict at attempt 2, with a different reason"
	parkCheckRun(t, s, 2, again)
	requireCheckPark(t, s, again, again)
}

// TestParkChainTwoTakenAndTwoRefusedActionsWakeThePlanner checks that a chain holding two refused and two taken actions
// sends nothing to the owner. Each refusal wakes the planner with the refusal, the second as the first, and the third
// park of the check, which comes to the chain with all four, wakes the planner too, with no question and no tell. Its
// history holds both earlier parks and the four actions with their outcomes.
func TestParkChainTwoTakenAndTwoRefusedActionsWakeThePlanner(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	startCheckRun(t, s)
	const first = "no verdict at attempt 1"
	parkCheckRun(t, s, 1, first)
	for _, reason := range []string{"the verdict file was missing", "the verdict file is written now"} {
		completePlannerTurn(t, s, PlannerTurnResult{Actions: []EpicActionInput{retryOther(reason)}})
		carryOutPending(t, s)
		requireCheckPark(t, s, first, "planner retry node other refused: "+otherNotParked)
	}
	completePlannerTurn(t, s, PlannerTurnResult{Actions: []EpicActionInput{retryCheck("the check runs again")}})
	carryOutPending(t, s)
	parkCheckRun(t, s, 2, "no verdict at attempt 2")
	completePlannerTurn(t, s, PlannerTurnResult{Actions: []EpicActionInput{retryCheck("the check runs once more")}})
	carryOutPending(t, s)

	const third = "no verdict at attempt 3"
	parkCheckRun(t, s, 3, third)
	requireCheckPark(t, s, third, third)
	history := parkHistoryOf(t, s)
	wantEarlier := []string{first, "no verdict at attempt 2"}
	wantActions := []string{
		"retry node other: the verdict file was missing (refused: " + otherNotParked + ")",
		"retry node other: the verdict file is written now (refused: " + otherNotParked + ")",
		"retry node check: the check runs again (taken)",
		"retry node check: the check runs once more (taken)",
	}
	if history.Park != third || !reflect.DeepEqual(history.Earlier, wantEarlier) ||
		!reflect.DeepEqual(history.Actions, wantActions) {
		t.Errorf("park history = %+v, want park %q, earlier %q and actions %q", history, third, wantEarlier,
			wantActions)
	}
}

// TestParkChainActionOnAParkAfterTwoActionsIsCarriedOut checks that an action on a park whose chain holds two taken
// actions is carried out as any action is: the retry reruns the parked check at its next attempt and ends the park, and
// no question opens.
func TestParkChainActionOnAParkAfterTwoActionsIsCarriedOut(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	startCheckRun(t, s)
	parkCheckRun(t, s, 1, "no verdict at attempt 1")
	answerPark(t, s, retryCheck("the verdict file was missing"))
	parkCheckRun(t, s, 2, "no verdict at attempt 2")
	answerPark(t, s, retryCheck("the verdict file is written now"))
	parkCheckRun(t, s, 3, "no verdict at attempt 3")
	answerPark(t, s, retryCheck("the check runs a third time"))

	if epic := closeRow(t, s, claimEpic); epic.Parked != "" {
		t.Errorf("park after the third retry = %q %q, want none: the retry is taken", epic.ParkClass, epic.Parked)
	}
	if run := runAtPath(t, s, parkedCheck); run.State != NodeRunning || run.Attempt != 4 {
		t.Errorf("check run after the third retry = %+v, want running at attempt 4", run)
	}
	if got := questionsOf(t, s); len(got) != 0 {
		t.Errorf("questions after the third retry = %+v, want none", got)
	}
}

// TestParkChainReplacedTaskParkJoinsItsPredecessorsChain checks that a task park on a task that replaces one the
// planner failed joins that task's chain. Task 2 replaces task 1, and task 3 replaces task 2, so the park of task 3
// holds the parks of tasks 1 and 2 and both fails in its history, and it wakes the planner with no question.
func TestParkChainReplacedTaskParkJoinsItsPredecessorsChain(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	completePlannerTurn(t, s, PlannerTurnResult{Tasks: []EpicTaskInput{chainTask("write the store")}})
	parkTaskBuild(t, s, 1, "the build of T1 parked")
	completePlannerTurn(t, s, PlannerTurnResult{Actions: []EpicActionInput{{
		Kind: ActionFailTask, Task: 1, Reason: "the build cannot reach the store",
	}}})
	carryOutPending(t, s)
	failedTaskTrigger(t, s, 1, "the build cannot reach the store")
	completePlannerTurn(t, s, PlannerTurnResult{Tasks: []EpicTaskInput{chainTask("write the store again")}})
	parkTaskBuild(t, s, 2, "the build of T2 parked")
	completePlannerTurn(t, s, PlannerTurnResult{Actions: []EpicActionInput{{
		Kind: ActionFailTask, Task: 2, Reason: "the build cannot reach the store again",
	}}})
	carryOutPending(t, s)
	failedTaskTrigger(t, s, 2, "the build cannot reach the store again")
	completePlannerTurn(t, s, PlannerTurnResult{Tasks: []EpicTaskInput{chainTask("write the store a third time")}})
	const third = "the build of T3 parked"
	parkTaskBuild(t, s, 3, third)

	history := taskParkHistory(t, s, claimEpic, 3)
	earlier := []string{"the build of T1 parked", "the build of T2 parked"}
	actions := []string{
		"fail task 1: the build cannot reach the store (taken)",
		"fail task 2: the build cannot reach the store again (taken)",
	}
	if history.Park != third || !reflect.DeepEqual(history.Earlier, earlier) ||
		!reflect.DeepEqual(history.Actions, actions) {
		t.Errorf("park history of the replacing park = %+v, want park %q, earlier %q and actions %q",
			history, third, earlier, actions)
	}
	if got := questionsOf(t, s); len(got) != 0 {
		t.Errorf("questions after the replacing park = %+v, want none", got)
	}
	if got, want := pendingCauses(t, s), []string{third}; !reflect.DeepEqual(got, want) {
		t.Errorf("pending triggers after the replacing park = %v, want %v", got, want)
	}
}

// TestParkChainParkOfAnotherClassStartsItsOwnChain checks that a park of another class on the node whose chain holds
// two actions starts a chain of its own: it wakes the planner, opens no question, and its history holds no earlier
// park, no action and no changes.
func TestParkChainParkOfAnotherClassStartsItsOwnChain(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	startCheckRun(t, s)
	parkCheckRun(t, s, 1, "no verdict at attempt 1")
	answerPark(t, s, retryCheck("the verdict file was missing"))
	parkCheckRun(t, s, 2, "no verdict at attempt 2")
	answerPark(t, s, retryCheck("the verdict file is written now"))

	const loop = "the loop ran out of rounds"
	if err := s.ParkNode(context.Background(), claimEpic, parkedCheck, 3, "failed", "no verdict",
		ParkClassLoop, loop, completedAt()); err != nil {
		t.Fatalf("ParkNode of the loop class: %v", err)
	}

	if epic := closeRow(t, s, claimEpic); epic.Parked != loop || epic.ParkClass != ParkClassLoop {
		t.Errorf("park of epic = %q %q, want %q %q", epic.ParkClass, epic.Parked, ParkClassLoop, loop)
	}
	if got := questionsOf(t, s); len(got) != 0 {
		t.Errorf("questions after the loop park = %+v, want none", got)
	}
	if want := []string{loop}; !reflect.DeepEqual(pendingCauses(t, s), want) {
		t.Errorf("pending park triggers after the loop park = %v, want %v", pendingCauses(t, s), want)
	}
	history := parkHistoryOf(t, s)
	if history.Park != loop || history.Earlier != nil || len(history.Actions) != 0 || history.Changes != nil {
		t.Errorf("park history of the loop park = %+v, want the park alone on a chain of its own", history)
	}
}
