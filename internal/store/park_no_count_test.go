package store

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// noCountClasses are the planner park classes the no-count tests park again and again on one chain: a node park, a loop
// park and a task park.
func noCountClasses() []ParkClass {
	return []ParkClass{ParkClassNode, ParkClassLoop, ParkClassTask}
}

// noCountRefusal is the cause of the trigger a refused retry of a node that is not parked adds (noCountRefuse), on a park
// of class. A task park leaves no run parked, so its refusal says so, and a node or loop park names the parked check run
// a retry does rerun.
func noCountRefusal(class ParkClass) string {
	cause := "planner retry node other refused: node other of epic " + claimEpic + " is not parked"
	if class == ParkClassTask {
		return cause + ", and no run of the epic is parked or its node's latest failed integrate run, so no retry reruns anything"
	}
	return cause + "; a retry of one of these paths reruns it: check (parked)"
}

// TestParkNoCount checks that no count sends a planner park to the owner: a park the planner holds on one chain is the
// planner's to answer however many actions were taken on the chain, however many were refused, and however many parks
// came before it. Each park is stored in state planner, adds its park trigger and is answered by a planner turn; each
// refusal wakes the planner; and no question opens. The subtests named for taken actions park one more time than they
// take actions, so two_actions_taken parks three times with two actions taken between them. five_parks_no_progress parks
// five times with four actions taken between them.
func TestParkNoCount(t *testing.T) {
	t.Parallel()
	t.Run("two_actions_taken", func(t *testing.T) {
		t.Parallel()
		runNoCountTaken(t, 3)
	})
	t.Run("three_actions_taken", func(t *testing.T) {
		t.Parallel()
		runNoCountTaken(t, 4)
	})
	t.Run("five_actions_taken", func(t *testing.T) {
		t.Parallel()
		runNoCountTaken(t, 6)
	})
	t.Run("two_refused", func(t *testing.T) {
		t.Parallel()
		runNoCountRefused(t, 2)
	})
	t.Run("three_refused", func(t *testing.T) {
		t.Parallel()
		runNoCountRefused(t, 3)
	})
	t.Run("five_parks_no_progress", func(t *testing.T) {
		t.Parallel()
		runNoCountTaken(t, 5)
	})
}

// runNoCountTaken parks each class of noCountClasses on one chain parks times, answering each park but the last with a
// taken action that lets its work run again.
func runNoCountTaken(t *testing.T, parks int64) {
	t.Helper()
	for _, class := range noCountClasses() {
		t.Run(string(class), func(t *testing.T) {
			t.Parallel()
			s := openEpicStore(t)
			createEpic(t, s, fullEpic(claimEpic))
			noCountSetUp(t, s, class)
			for n := int64(1); n <= parks; n++ {
				reason := noCountPark(t, s, class, n)
				requireNoCountPark(t, s, class, n, reason)
				if n < parks {
					noCountSettle(t, s, class, n, reason)
				}
			}
			if chain := noCountHistory(t, s, class, parks); int64(len(chain.Earlier)) != parks-1 {
				t.Errorf("earlier parks of the last park = %q, want the %d parks before it on its chain",
					chain.Earlier, parks-1)
			}
		})
	}
}

// runNoCountRefused parks each class of noCountClasses once, then answers that park with refusals actions the engine
// refuses, one after another. Each refusal wakes the planner with its refusal, and the park stays the planner's.
func runNoCountRefused(t *testing.T, refusals int) {
	t.Helper()
	for _, class := range noCountClasses() {
		t.Run(string(class), func(t *testing.T) {
			t.Parallel()
			s := openEpicStore(t)
			createEpic(t, s, fullEpic(claimEpic))
			noCountSetUp(t, s, class)
			reason := noCountPark(t, s, class, 1)
			requireNoCountPark(t, s, class, 1, reason)
			for range refusals {
				noCountRefuse(t, s)
				requireNoCountRefusal(t, s, class, 1, reason)
			}
		})
	}
}

// noCountSetUp starts the work a park of class is parked from: the check run of claimEpic for a node or loop park, or the
// first task for a task park.
func noCountSetUp(t *testing.T, s *Store, class ParkClass) {
	t.Helper()
	if class == ParkClassTask {
		completePlannerTurn(t, s, PlannerTurnResult{Tasks: []EpicTaskInput{chainTask("write the store")}})
		return
	}
	startCheckRun(t, s)
}

// noCountPark parks the work of class as park n of its chain and returns the park's reason: the check run at attempt n for
// a node or loop park, or task n for a task park, which replaces task n-1.
func noCountPark(t *testing.T, s *Store, class ParkClass, n int64) string {
	t.Helper()
	reason := fmt.Sprintf("%s park %d failed", class, n)
	if class == ParkClassTask {
		parkTaskBuild(t, s, n, reason)
		return reason
	}
	if err := s.ParkNode(context.Background(), claimEpic, parkedCheck, n, "failed", "no verdict", class, reason,
		completedAt()); err != nil {
		t.Fatalf("ParkNode of a %s park: %v", class, err)
	}
	return reason
}

// noCountSettle answers park n of class, reason, with a taken action that lets its work run again: a retry of the check run
// for a node or loop park, or fail_task of task n for a task park, after which the planner plans task n+1 to replace it.
// The planner turn that returns the action is the one that answers the park.
func noCountSettle(t *testing.T, s *Store, class ParkClass, n int64, reason string) {
	t.Helper()
	if class != ParkClassTask {
		answerPark(t, s, retryCheck(reason))
		return
	}
	answerPark(t, s, EpicActionInput{Kind: ActionFailTask, Task: n, Reason: reason})
	failedTaskTrigger(t, s, n, reason)
	completePlannerTurn(
		t,
		s,
		PlannerTurnResult{Tasks: []EpicTaskInput{chainTask(fmt.Sprintf("write the store %d", n+1))}},
	)
}

// noCountRefuse answers the park the planner holds with an action the engine refuses: a retry of a node that is not
// parked, which noCountRefusal names.
func noCountRefuse(t *testing.T, s *Store) {
	t.Helper()
	answerPark(t, s, EpicActionInput{Kind: ActionRetryNode, Node: "other", Reason: "a node that is not parked"})
}

// noCountHistory returns the history of park last of class, the last park of a run of parks of class: a task park's
// history is read from the task that holds it, since the epic's park chain holds no task park, and any other park's
// from the epic's held park.
func noCountHistory(t *testing.T, s *Store, class ParkClass, last int64) ParkHistory {
	t.Helper()
	if class == ParkClassTask {
		return taskParkHistory(t, s, claimEpic, last)
	}
	return epicParkChain(t, s)
}

// requireNoCountHeld fails unless the park reason of class is held where a park of class is kept: a task park on task
// n, which leaves the epic's park slot empty, and any other class in the epic's park slot.
func requireNoCountHeld(t *testing.T, s *Store, class ParkClass, n int64, reason string) {
	t.Helper()
	epic := closeRow(t, s, claimEpic)
	if class != ParkClassTask {
		if epic.Parked != reason || epic.ParkClass != class {
			t.Errorf("park of epic = %q %q, want %q %q", epic.ParkClass, epic.Parked, class, reason)
		}
		return
	}
	if got := taskParkOf(t, s, claimEpic, n); got.Class != class || got.Reason != reason {
		t.Errorf("park of task %d = %q %q, want %q %q", n, got.Class, got.Reason, class, reason)
	}
	if epic.Parked != "" || epic.ParkClass != "" {
		t.Errorf("park of epic = %q %q, want none: a task park is kept on its task", epic.ParkClass, epic.Parked)
	}
}

// requireNoCountPark fails unless claimEpic holds the park reason of class as the planner's to answer: no question is
// open, the park's row is stored in state planner, and the one pending park trigger wakes the planner with the reason.
// n is the task a task park is held on.
func requireNoCountPark(t *testing.T, s *Store, class ParkClass, n int64, reason string) {
	t.Helper()
	requireNoCountHeld(t, s, class, n, reason)
	if got := questionsOf(t, s); len(got) != 0 {
		t.Errorf("questions = %+v, want none: the planner answers a %s park", got, class)
	}
	if state := latestParkState(t, s); state != parkStatePlanner {
		t.Errorf("state of the latest park row = %q, want %q", state, parkStatePlanner)
	}
	if got := pendingParkCauses(t, s); !reflect.DeepEqual(got, []string{reason}) {
		t.Errorf("pending park triggers = %v, want %v", got, []string{reason})
	}
}

// requireNoCountRefusal fails unless the park of claimEpic is still reason, on task n for a task park, no question is
// open, and the one pending trigger is the refusal, which wakes the planner.
func requireNoCountRefusal(t *testing.T, s *Store, class ParkClass, n int64, reason string) {
	t.Helper()
	requireNoCountHeld(t, s, class, n, reason)
	if got := questionsOf(t, s); len(got) != 0 {
		t.Errorf("questions after a refusal = %+v, want none", got)
	}
	if got, want := pendingCauses(t, s), []string{noCountRefusal(class)}; !reflect.DeepEqual(got, want) {
		t.Errorf("pending triggers after a refusal = %v, want %v", got, want)
	}
}

// latestParkState returns the state of the latest park row of claimEpic.
func latestParkState(t *testing.T, s *Store) string {
	t.Helper()
	var state string
	if err := s.db.DB.QueryRow(
		`SELECT state FROM epic_parks WHERE epic = $1 ORDER BY seq DESC LIMIT 1`, claimEpic,
	).Scan(&state); err != nil {
		t.Fatalf("read the latest park row of %s: %v", claimEpic, err)
	}
	return state
}

// pendingParkCauses returns the causes of the pending triggers of claimEpic that a park added, in trigger order. A park
// adds a trigger whose id starts with parkTriggerPrefix.
func pendingParkCauses(t *testing.T, s *Store) []string {
	t.Helper()
	history, err := s.EpicHistory(context.Background(), claimEpic)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	var causes []string
	for _, trigger := range history.Triggers {
		if trigger.State == triggerPending && strings.HasPrefix(trigger.ID, parkTriggerPrefix) {
			causes = append(causes, trigger.Cause)
		}
	}
	return causes
}

// TestParkNoCountRepeatedParkWakesThePlanner checks that a node park which returns after one planner action on its node
// wakes the planner again, even with a different reason: the park is stored as the node class, opens no question, adds no
// tell, and adds one pending park trigger whose cause is the new reason.
func TestParkNoCountRepeatedParkWakesThePlanner(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	startCheckRun(t, s)
	parkCheckRun(t, s, 1, "no verdict at attempt 1")
	completePlannerTurn(t, s, PlannerTurnResult{Actions: []EpicActionInput{retryCheck("the verdict file was missing")}})
	carryOutPending(t, s)

	const again = "no verdict at attempt 2, with a different reason"
	parkCheckRun(t, s, 2, again)

	if epic := closeRow(t, s, claimEpic); epic.Parked != again || epic.ParkClass != ParkClassNode {
		t.Errorf("park of epic = %q %q, want %q %q", epic.ParkClass, epic.Parked, ParkClassNode, again)
	}
	if got := questionsOf(t, s); len(got) != 0 {
		t.Errorf("questions after the repeated park = %+v, want none: a planner park opens none", got)
	}
	if got := moveTellsOf(context.Background(), t, s); len(got) != 0 {
		t.Errorf("tells after the repeated park = %q, want none", got)
	}
	if want := []string{again}; !reflect.DeepEqual(pendingCauses(t, s), want) {
		t.Errorf("pending park triggers after the repeated park = %v, want %v", pendingCauses(t, s), want)
	}
}

// TestParkNoCountReplacedTaskParkContinuesItsChain checks that a task park on a task that replaces one the planner failed
// continues that task's chain. Task 2 replaces task 1, and task 3 replaces task 2, so the park of task 3 joins the chain
// of the parks of tasks 1 and 2 and holds both fails. It wakes the planner and opens no question: no count of the chain
// sends it to the owner.
func TestParkNoCountReplacedTaskParkContinuesItsChain(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	completePlannerTurn(t, s, PlannerTurnResult{Tasks: []EpicTaskInput{chainTask("write the store")}})
	parkTaskBuild(t, s, 1, "the build of T1 parked")
	answerPark(t, s, EpicActionInput{
		Kind: ActionFailTask, Task: 1, Reason: "the build cannot reach the store",
	})
	failedTaskTrigger(t, s, 1, "the build cannot reach the store")
	completePlannerTurn(t, s, PlannerTurnResult{Tasks: []EpicTaskInput{chainTask("write the store again")}})
	parkTaskBuild(t, s, 2, "the build of T2 parked")
	answerPark(t, s, EpicActionInput{
		Kind: ActionFailTask, Task: 2, Reason: "the build cannot reach the store again",
	})
	failedTaskTrigger(t, s, 2, "the build cannot reach the store again")
	completePlannerTurn(t, s, PlannerTurnResult{Tasks: []EpicTaskInput{chainTask("write the store a third time")}})
	const third = "the build of T3 parked"
	parkTaskBuild(t, s, 3, third)

	chain := taskParkHistory(t, s, claimEpic, 3)
	earlier := []string{"the build of T1 parked", "the build of T2 parked"}
	actions := []string{
		"fail task 1: the build cannot reach the store (taken)",
		"fail task 2: the build cannot reach the store again (taken)",
	}
	if chain.Park != third || !reflect.DeepEqual(chain.Earlier, earlier) || !reflect.DeepEqual(chain.Actions, actions) {
		t.Errorf("park chain of the replacing park = %+v, want park %q, earlier %q and actions %q",
			chain, third, earlier, actions)
	}
	if got := questionsOf(t, s); len(got) != 0 {
		t.Errorf("questions after the replacing park = %+v, want none", got)
	}
	if want := []string{third}; !reflect.DeepEqual(pendingParkCauses(t, s), want) {
		t.Errorf("pending park triggers after the replacing park = %v, want %v", pendingParkCauses(t, s), want)
	}
}

// TestParkNoCountParkOfAnotherClassStartsItsOwnChain checks that a park of another class on the node that already holds two
// planner actions starts a chain of its own: it wakes the planner, opens no question, and has no earlier park on its chain.
func TestParkNoCountParkOfAnotherClassStartsItsOwnChain(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	startCheckRun(t, s)
	parkCheckRun(t, s, 1, "no verdict at attempt 1")
	completePlannerTurn(t, s, PlannerTurnResult{Actions: []EpicActionInput{retryCheck("the verdict file was missing")}})
	carryOutPending(t, s)
	parkCheckRun(t, s, 2, "no verdict at attempt 2")
	completePlannerTurn(
		t,
		s,
		PlannerTurnResult{Actions: []EpicActionInput{retryCheck("the verdict file is written now")}},
	)
	carryOutPending(t, s)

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
	if chain := epicParkChain(t, s); len(chain.Earlier) != 0 {
		t.Errorf("earlier parks of the loop park = %q, want none: a park of another class starts its own chain",
			chain.Earlier)
	}
}
