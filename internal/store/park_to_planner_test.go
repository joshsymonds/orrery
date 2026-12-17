package store

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

// longParkReason returns a park reason of text followed by more than TurnReasonMax bytes, so the epic and its park row
// hold it cut, and the pending trigger holds all of it.
func longParkReason(text string) string {
	return text + ": " + strings.Repeat("the cause goes on past the cut ", TurnReasonMax/16)
}

// branchParkReasons are the four reasons an epic's branch parks with, each as the build or an integrate run words it,
// with invented names. Each is long enough that its epic row holds it cut.
func branchParkReasons() []struct{ name, reason string } {
	return []struct{ name, reason string }{
		{"branch_exists", longParkReason("epic/epic exists: a branch named epic/epic already exists")},
		{"branch_is_gone", longParkReason("epic/epic is gone: no branch of that name is left at the stored base")},
		{"branch_has_moved", longParkReason("epic/epic moved: at bbb, not the stored base aaa")},
		{
			"branch_is_checked_out_elsewhere",
			longParkReason("epic/epic is checked out in a worktree, so it was not moved"),
		},
	}
}

// requireParkToPlanner fails unless claimEpic holds the park reason of class as a planner park: the epic is parked with
// class and reason cut to TurnReasonMax bytes, its park history is that park's first park, a pending trigger holds all
// of reason as its cause and has a park id, no park question is open, and no tell is added.
func requireParkToPlanner(t *testing.T, s *Store, class ParkClass, reason string) {
	t.Helper()
	if len(reason) <= TurnReasonMax {
		t.Fatalf("reason is %d bytes, want more than TurnReasonMax (%d), so the test shows the cut",
			len(reason), TurnReasonMax)
	}
	epic := closeRow(t, s, claimEpic)
	if epic.ParkClass != class || epic.Parked != CapTurnText(reason) {
		t.Errorf("park of epic = %q %q, want %q %q", epic.ParkClass, epic.Parked, class, CapTurnText(reason))
	}
	if got := questionsOf(t, s); len(got) != 0 {
		t.Errorf("questions = %+v, want none: the planner answers the park", got)
	}
	if got := moveTellsOf(context.Background(), t, s); len(got) != 0 {
		t.Errorf("tells = %q, want none: a planner park adds no tell", got)
	}
	ids := storedStrings(t, s,
		`SELECT id FROM epic_triggers WHERE epic = $1 AND state = $2 AND cause = $3`, claimEpic, triggerPending, reason)
	if len(ids) != 1 || !strings.HasPrefix(ids[0], parkTriggerPrefix) {
		t.Errorf("pending park triggers with the whole reason = %v, want one park trigger", ids)
	}
	if history := parkHistoryOf(t, s); history.Seq != 1 || history.Park != epic.Parked {
		t.Errorf("park history = %+v, want the first park of its chain, %q", history, epic.Parked)
	}
}

// branchNodeParked starts the check node of a new claimEpic and parks it as a branch park with reason, through
// ParkNode.
func branchNodeParked(t *testing.T, s *Store, reason string) {
	t.Helper()
	createEpic(t, s, fullEpic(claimEpic))
	startCheckRun(t, s)
	if err := s.ParkNode(context.Background(), claimEpic, parkedCheck, 1, "failed", "no verdict", ParkClassBranch,
		reason, completedAt()); err != nil {
		t.Fatalf("ParkNode of a branch park: %v", err)
	}
}

// plannedTaskStore returns a store holding claimEpic, planned by its one turn into task 1 with no question open, so the
// only park the epic holds afterwards is the one a test parks.
func plannedTaskStore(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	turn := claimTurnOf(t, s)
	plan := PlannerTurnResult{Tasks: []EpicTaskInput{chainTask("write the store")}}
	if err := s.CompleteTurn(ctx, claimEpic, turn.Seq, plan, completedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	return s
}

// refMoveTaskParked parks task 1 of claimEpic, planned by plannedTaskStore, as a ref_move park with reason, with tells
// that ParkTask must drop.
func refMoveTaskParked(t *testing.T, s *Store, reason string) {
	t.Helper()
	to := TaskBuild{Stage: "implement", Base: "base-rev", Attempt: 1, Step: "step-1", Held: "parked"}
	tells := moveTells("T1 implementer moved refs/heads/feature (c to d)")
	if err := s.ParkTask(context.Background(), claimEpic, 1, TaskBuild{}, to, ParkClassRefMove, reason,
		claimedAt(), tells...); err != nil {
		t.Fatalf("ParkTask of a ref_move park: %v", err)
	}
}

// TestParkToPlannerStoresThePlannerPark checks that a park of class branch or ref_move stores as any planner park: the
// epic is parked with its class, a pending trigger holds the whole reason, no park question opens and no tell is added.
// A ref_move park is parked through ParkTask, which drops its move tells, and a branch park through ParkNode is a node
// park of its run.
func TestParkToPlannerStoresThePlannerPark(t *testing.T) {
	t.Parallel()
	for _, tt := range branchParkReasons() {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := openEpicStore(t)
			createEpic(t, s, fullEpic(claimEpic))
			if err := s.ParkEpic(context.Background(), claimEpic, ParkClassBranch, tt.reason, claimedAt()); err != nil {
				t.Fatalf("ParkEpic: %v", err)
			}
			requireParkToPlanner(t, s, ParkClassBranch, tt.reason)
		})
	}
	t.Run("ref_move", func(t *testing.T) {
		t.Parallel()
		s := plannedTaskStore(t)
		reason := longParkReason("T1 implementer moved refs/heads/main (aaa to bbb)")
		refMoveTaskParked(t, s, reason)
		requireParkToPlanner(t, s, ParkClassRefMove, reason)
		if row := closeRow(t, s, claimEpic); row.Tasks[0].Build.Held != "parked" {
			t.Errorf("build of task 1 = %+v, want it parked with the move", row.Tasks[0].Build)
		}
	})
	t.Run("branch_node_run", func(t *testing.T) {
		t.Parallel()
		s := openEpicStore(t)
		reason := longParkReason("epic/epic is checked out in a worktree, so it was not moved")
		branchNodeParked(t, s, reason)
		requireParkToPlanner(t, s, ParkClassBranch, reason)
		if run := runAtPath(t, s, parkedCheck); run.State != NodeParked {
			t.Errorf("check run = state %q, want parked with the branch park", run.State)
		}
	})
}

// TestParkToPlannerPlannerAnswers checks what the planner's answers do to a planner park of class branch or ref_move:
// retry_epic and retry_node end it, a wait holds it with its park standing, and hand_over hands it to the owner as a
// handed_over park with its question. The owner's retry of that question reruns the node run a branch park parked.
func TestParkToPlannerPlannerAnswers(t *testing.T) {
	t.Parallel()
	t.Run("retry_epic", func(t *testing.T) {
		t.Parallel()
		s := openEpicStore(t)
		createEpic(t, s, fullEpic(claimEpic))
		const reason = "epic/epic is gone"
		if err := s.ParkEpic(context.Background(), claimEpic, ParkClassBranch, reason, claimedAt()); err != nil {
			t.Fatalf("ParkEpic: %v", err)
		}
		answerPark(t, s, retryEpicAction("the branch is back at the stored base"))
		if epic := closeRow(t, s, claimEpic); epic.Parked != "" || epic.ParkClass != "" {
			t.Errorf("park after retry_epic = %q %q, want none", epic.ParkClass, epic.Parked)
		}
		if got := parkHistoryOf(t, s); !reflect.DeepEqual(got, ParkHistory{}) {
			t.Errorf("park history after retry_epic = %+v, want none", got)
		}
	})
	t.Run("retry_epic_ref_move", func(t *testing.T) {
		t.Parallel()
		s := plannedTaskStore(t)
		refMoveTaskParked(t, s, "T1 implementer moved refs/heads/main (aaa to bbb)")
		answerPark(t, s, retryEpicAction("the move was explained"))
		if epic := closeRow(t, s, claimEpic); epic.Parked != "" || epic.ParkClass != "" {
			t.Errorf("park after retry_epic = %q %q, want none", epic.ParkClass, epic.Parked)
		}
	})
	t.Run("retry_node", func(t *testing.T) {
		t.Parallel()
		s := openEpicStore(t)
		branchNodeParked(t, s, "epic/epic is checked out in a worktree, so it was not moved")
		answerPark(t, s, retryCheck("the check runs again"))
		if run := runAtPath(t, s, parkedCheck); run.State != NodeRunning || run.Attempt != 2 {
			t.Errorf("check run after retry_node = state %q attempt %d, want running at attempt 2",
				run.State, run.Attempt)
		}
		if epic := closeRow(t, s, claimEpic); epic.Parked != "" {
			t.Errorf("park after retry_node = %q %q, want none", epic.ParkClass, epic.Parked)
		}
	})
	t.Run("wait", func(t *testing.T) {
		t.Parallel()
		s := openEpicStore(t)
		createEpic(t, s, fullEpic(claimEpic))
		reason := "epic/epic is checked out in a worktree, so it was not moved"
		if err := s.ParkEpic(context.Background(), claimEpic, ParkClassBranch, reason, claimedAt()); err != nil {
			t.Fatalf("ParkEpic: %v", err)
		}
		until := []WaitCondition{{Repository: "/work/synthetic-repo", Ref: "main", Path: "docs/contract.md"}}
		answerPark(t, s, waitInput("main", until, 10*time.Minute, 2*time.Hour))
		if epic := closeRow(t, s, claimEpic); epic.Parked != reason || epic.ParkClass != ParkClassBranch {
			t.Errorf("park after wait = %q %q, want %q %q held", epic.ParkClass, epic.Parked, ParkClassBranch, reason)
		}
		if _, found, err := s.StandingWait(context.Background(), claimEpic); err != nil || !found {
			t.Errorf("standing wait = found %t, error %v, want a wait standing for the park", found, err)
		}
	})
	t.Run("hand_over", func(t *testing.T) {
		t.Parallel()
		s := openEpicStore(t)
		createEpic(t, s, fullEpic(claimEpic))
		reason := longParkReason("epic/epic moved: at bbb, not the stored base aaa")
		if err := s.ParkEpic(context.Background(), claimEpic, ParkClassBranch, reason, claimedAt()); err != nil {
			t.Fatalf("ParkEpic: %v", err)
		}
		answerPark(t, s, handOverAction("the owner removes the branch"))
		text := CapTurnText(reason) + "\nPlanner actions on this chain:" +
			"\n- hand over: the owner removes the branch (taken)"
		requireHandedOverPark(t, s, CapTurnText(reason), text)
	})
	t.Run("hand_over_node_run_retry", func(t *testing.T) {
		t.Parallel()
		s := openEpicStore(t)
		branchNodeParked(t, s, "epic/epic is checked out in a worktree, so it was not moved")
		answerPark(t, s, handOverAction("the owner's call"))
		questions := questionsOf(t, s)
		if len(questions) != 1 {
			t.Fatalf("questions = %+v, want the one owner question of the handed-over branch park", questions)
		}
		answerAs(t, s, claimEpic, "D-retry", "", questions[0].Seq, ChoiceRetry, closeAt())
		if run := runAtPath(t, s, parkedCheck); run.State != NodeRunning || run.Attempt != 2 {
			t.Errorf("check run after the owner's retry = state %q attempt %d, want running at attempt 2",
				run.State, run.Attempt)
		}
	})
}
