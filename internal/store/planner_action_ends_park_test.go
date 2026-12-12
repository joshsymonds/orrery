package store

import (
	"testing"
)

// TestPlannerActionEndsTheTaskParkItAnswers checks that a planner action carried out on an epic that holds a task park
// ends that park, so the task's work runs again: a change_approach, a fail_task and a send_back of the parked task each
// leave the task unparked and the epic unparked, with no question opened, as the planner's role tells it to answer such a
// park. A task park is kept on its task, not in the epic's park slot. Before, only retry_epic ended it, and an epic whose
// planner answered with change_approach stayed parked with nothing running.
func TestPlannerActionEndsTheTaskParkItAnswers(t *testing.T) {
	t.Parallel()
	rows := []struct {
		name   string
		action EpicActionInput
	}{
		{
			name: "change_approach",
			action: EpicActionInput{
				Kind: ActionChangeApproach, Task: 1, Deliverable: "the store is written another way",
				Reason: "the first approach cannot reach the store",
			},
		},
		{
			name:   "fail_task",
			action: EpicActionInput{Kind: ActionFailTask, Task: 1, Reason: "the build cannot reach the store"},
		},
		{
			name:   "send_back",
			action: EpicActionInput{Kind: ActionSendBack, Task: 1, Reason: "the store write must hold the lock"},
		},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			s := openEpicStore(t)
			createEpic(t, s, fullEpic(claimEpic))
			completePlannerTurn(t, s, PlannerTurnResult{Tasks: []EpicTaskInput{chainTask("write the store")}})
			const reason = "the orchestrator of T1 decided fail"
			parkTaskBuild(t, s, 1, reason)
			if park := taskParkOf(t, s, claimEpic, 1); park.Reason != reason || park.Class != ParkClassTask {
				t.Fatalf("park of T1 before the action = %q %q, want %q %q",
					park.Class, park.Reason, ParkClassTask, reason)
			}
			if epic := closeRow(t, s, claimEpic); epic.Parked != "" || epic.ParkClass != "" {
				t.Fatalf("park of epic before the action = %q %q, want none: a task park is kept on its task",
					epic.ParkClass, epic.Parked)
			}

			completePlannerTurn(t, s, PlannerTurnResult{Actions: []EpicActionInput{row.action}})
			carryOutPending(t, s)

			if park := taskParkOf(t, s, claimEpic, 1); park.Parked() {
				t.Errorf("park of T1 after the planner's %s = %q %q, want none: the action answers the park",
					row.name, park.Class, park.Reason)
			}
			if epic := closeRow(t, s, claimEpic); epic.Parked != "" || epic.ParkClass != "" {
				t.Errorf("park of epic after the planner's %s = %q %q, want none",
					row.name, epic.ParkClass, epic.Parked)
			}
			if got := questionsOf(t, s); len(got) != 0 {
				t.Errorf("questions after the planner's %s = %+v, want none", row.name, got)
			}
		})
	}
}
