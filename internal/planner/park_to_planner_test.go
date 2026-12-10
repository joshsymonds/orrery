package planner

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// parkToPlannerReason returns a park reason of text followed by more than store.TurnReasonMax bytes, so the epic's row
// holds it cut while the planner's trigger holds all of it.
func parkToPlannerReason(text string) string {
	return text + ": " + strings.Repeat("the cause goes on past the cut ", store.TurnReasonMax/16)
}

// parkToPlannerPark is a park of the runner epic that the planner answers: a branch park of one of the four reasons a
// branch parks with, or a ref_move park of task T1. setup stores the park with reason, a reason longer than the epic's
// row holds.
type parkToPlannerPark struct {
	name   string
	class  store.ParkClass
	reason string
	setup  func(t *testing.T, s *store.Store, reason string)
}

// parkEpicAsBranch stores the runner epic parked as a branch park with reason.
func parkEpicAsBranch(t *testing.T, s *store.Store, reason string) {
	t.Helper()
	createRunnerEpic(t, s)
	if err := s.ParkEpic(context.Background(), runnerEpicID, store.ParkClassBranch, reason, claimedAt()); err != nil {
		t.Fatalf("ParkEpic of a branch park: %v", err)
	}
}

// parkTaskAsRefMove plans the runner epic into two tasks and parks T1 as a ref_move park with reason, whose move tells
// ParkTask drops.
func parkTaskAsRefMove(t *testing.T, s *store.Store, reason string) {
	t.Helper()
	createRunnerEpic(t, s)
	planTwoTasks(t, s)
	to := store.TaskBuild{Stage: "red", Base: "base-rev", Held: "parked"}
	tells := []store.Tell{{Text: "T1 implementer moved refs/heads/feature (c to d)", Audience: store.TellNone}}
	if err := s.ParkTask(context.Background(), runnerEpicID, 1, store.TaskBuild{}, to, store.ParkClassRefMove,
		reason, claimedAt(), tells...); err != nil {
		t.Fatalf("ParkTask of a ref_move park: %v", err)
	}
}

// parkToPlannerParks returns the parks the tests of this file park the runner epic with.
func parkToPlannerParks() []parkToPlannerPark {
	return []parkToPlannerPark{
		{
			name: "branch_exists", class: store.ParkClassBranch, setup: parkEpicAsBranch,
			reason: parkToPlannerReason("epic/runner exists: a branch named epic/runner already exists"),
		},
		{
			name: "branch_is_gone", class: store.ParkClassBranch, setup: parkEpicAsBranch,
			reason: parkToPlannerReason("epic/runner is gone: no branch of that name is left at the stored base"),
		},
		{
			name: "branch_has_moved", class: store.ParkClassBranch, setup: parkEpicAsBranch,
			reason: parkToPlannerReason("epic/runner moved: at bbb, not the stored base aaa"),
		},
		{
			name: "branch_is_checked_out_elsewhere", class: store.ParkClassBranch, setup: parkEpicAsBranch,
			reason: parkToPlannerReason("epic/runner is checked out in a worktree, so it was not moved"),
		},
		{
			name: "ref_move", class: store.ParkClassRefMove, setup: parkTaskAsRefMove,
			reason: parkToPlannerReason("T1 implementer moved refs/heads/main (aaa to bbb)"),
		},
	}
}

// TestParkToPlannerNextTurnShowsThePark checks that the planner's next turn on a branch park or a ref_move park shows
// the park: the trigger that woke the turn holds the whole reason, and the Park chain section names the park with its
// class, as the first park of its chain, and no planner action on it.
func TestParkToPlannerNextTurnShowsThePark(t *testing.T) {
	t.Parallel()
	for _, park := range parkToPlannerParks() {
		t.Run(park.name, func(t *testing.T) {
			t.Parallel()
			s := openRunnerStore(t)
			park.setup(t, s, park.reason)

			prompt := plannerPrompt(t, s)
			inOrder(t, prompt,
				"## Triggers\n",
				": "+park.reason,
				"## Park chain\nPark: "+store.CapTurnText(park.reason)+"\nClass: "+string(park.class)+"\n"+
					"This park starts its chain.\nPlanner actions on this chain: None.\n",
				"## Spent lines\n",
			)
		})
	}
}

// parkToPlannerAnswer is an answer the planner's turn gives a park: the planner's return, and what the store holds once
// the return's action is carried out.
type parkToPlannerAnswer struct {
	name   string
	result func(t *testing.T) string
	check  func(t *testing.T, s *store.Store, park parkToPlannerPark)
}

// parkToPlannerAnswers returns the answers the tests give each park: retry_epic ends it, wait holds it, and hand_over
// hands it to the owner.
func parkToPlannerAnswers() []parkToPlannerAnswer {
	return []parkToPlannerAnswer{
		{
			name:   "retry_epic",
			result: func(*testing.T) string { return parkReturn("", retryAction) },
			check: func(t *testing.T, s *store.Store, _ parkToPlannerPark) {
				t.Helper()
				if epic := epicOf(t, s); epic.Parked != "" || epic.ParkClass != "" {
					t.Errorf("park after retry_epic = %q %q, want none", epic.ParkClass, epic.Parked)
				}
			},
		},
		{
			name: "wait",
			result: func(t *testing.T) string {
				t.Helper()
				return string(waitActionReturn(t, "wait", waitHoldArgs))
			},
			check: func(t *testing.T, s *store.Store, park parkToPlannerPark) {
				t.Helper()
				epic := epicOf(t, s)
				if epic.ParkClass != park.class || epic.Parked != store.CapTurnText(park.reason) {
					t.Errorf("park after wait = %q %q, want %q %q held", epic.ParkClass, epic.Parked, park.class,
						store.CapTurnText(park.reason))
				}
				if _, found, err := s.StandingWait(context.Background(), runnerEpicID); err != nil || !found {
					t.Errorf("standing wait = found %t, error %v, want a wait standing for the park", found, err)
				}
			},
		},
		{
			name: "hand_over",
			result: func(*testing.T) string {
				return string(handOverReturn(`{"kind":"hand_over","args":"{}","reason":"the owner's call"}`))
			},
			check: func(t *testing.T, s *store.Store, _ parkToPlannerPark) {
				t.Helper()
				epic := epicOf(t, s)
				if epic.ParkClass != store.ParkClassHandedOver {
					t.Errorf("park class after hand_over = %q, want %q", epic.ParkClass, store.ParkClassHandedOver)
				}
				if len(epic.Questions) != 1 || epic.Questions[0].Label != store.ParkLabel ||
					epic.Questions[0].State != store.QuestionOpen {
					t.Errorf("questions after hand_over = %+v, want the one open park question", epic.Questions)
				}
				triggers, err := s.TurnTriggers(context.Background(), runnerEpicID, 0)
				if err != nil {
					t.Fatalf("TurnTriggers: %v", err)
				}
				for _, trigger := range triggers {
					if strings.HasPrefix(trigger.ID, "park:") {
						t.Errorf("trigger %s = %+v, want no planner park trigger after hand_over", trigger.ID, trigger)
					}
				}
			},
		},
	}
}

// TestParkToPlannerPlannerAnswers runs a planner turn on each park, whose step returns one answer, then carries the
// answer out in the runner's next pass. The answer's effect on the park is checked: retry_epic ends the park, a wait
// holds it standing, and hand_over hands it to the owner as a handed_over park with its question.
func TestParkToPlannerPlannerAnswers(t *testing.T) {
	t.Parallel()
	for _, park := range parkToPlannerParks() {
		for _, answer := range parkToPlannerAnswers() {
			t.Run(park.name+"/"+answer.name, func(t *testing.T) {
				t.Parallel()
				ctx := context.Background()
				s := openRunnerStore(t)
				park.setup(t, s, park.reason)
				steps := parkSteps{fakeSteps: newFakeSteps(), result: answer.result(t)}
				var reads atomic.Int64
				runner := New(runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))
				runner.Pass(ctx)
				runner.WaitTurns()
				runner.Pass(ctx)
				runner.WaitTurns()

				if pending, err := s.PendingActions(ctx); err != nil || len(pending) != 0 {
					t.Fatalf("pending actions = %+v, error %v, want the answer carried out", pending, err)
				}
				answer.check(t, s, park)
			})
		}
	}
}
