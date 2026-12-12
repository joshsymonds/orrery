package store

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// epicParkChain returns the park chain of claimEpic, failing the test on error.
func epicParkChain(t *testing.T, s *Store) ParkHistory {
	t.Helper()
	chain, err := s.ParkHistory(context.Background(), claimEpic)
	if err != nil {
		t.Fatalf("ParkHistory: %v", err)
	}
	return chain
}

// TestChainOnEveryPark checks that the park chain of a planner park is the chain every turn on the park reads: a park
// that starts its chain has no earlier park, a park later on its chain lists the earlier parks with each action taken
// or refused on the chain, and a park after a replaced task continues that task's chain.
func TestChainOnEveryPark(t *testing.T) {
	t.Parallel()
	t.Run("first_park_starts_chain", func(t *testing.T) {
		t.Parallel()
		s := openEpicStore(t)
		createEpic(t, s, fullEpic(claimEpic))
		if chain := epicParkChain(t, s); !reflect.DeepEqual(chain, ParkHistory{}) {
			t.Fatalf("park chain before any park = %+v, want none", chain)
		}
		parkChainNode(t, s, 1)
		chain := epicParkChain(t, s)
		if chain.Seq != 1 || chain.Park != parkChainReason(1) || len(chain.Earlier) != 0 ||
			len(chain.Actions) != 0 || len(chain.Changes) != 0 {
			t.Errorf("park chain of the first park = %+v, want park 1 with no earlier park, action or change", chain)
		}
	})

	t.Run("fifth_park_shows_four_earlier", func(t *testing.T) {
		t.Parallel()
		s := openEpicStore(t)
		startRelease(t, s, releaseSteps())
		var earlier, actions []string
		for n := int64(1); n <= 4; n++ {
			integratorRoundStop(t, s, n, releaseParkReason(n))
			answerPark(t, s, retryEpicAction("the release runs again from the round's tip"))
			earlier = append(earlier, releaseParkReason(n))
			actions = append(actions, "retry epic: the release runs again from the round's tip (taken)")
		}
		integratorRoundStop(t, s, 5, releaseParkReason(5))

		chain := epicParkChain(t, s)
		if chain.Park != releaseParkReason(5) || !reflect.DeepEqual(chain.Earlier, earlier) ||
			!reflect.DeepEqual(chain.Actions, actions) {
			t.Errorf(
				"park chain of the fifth park = park %q, earlier %q, actions %q; want park %q, earlier %q, actions %q",
				chain.Park,
				chain.Earlier,
				chain.Actions,
				releaseParkReason(5),
				earlier,
				actions,
			)
		}
	})

	t.Run("actions_with_outcomes", func(t *testing.T) {
		t.Parallel()
		s := openEpicStore(t)
		createEpic(t, s, fullEpic(claimEpic))
		parkChainNode(t, s, 1)
		answerPark(t, s, EpicActionInput{Kind: ActionRetryNode, Node: "other", Reason: "a node that is not parked"})
		answerPark(t, s, retryEpicAction("the check runs again"))
		parkChainNode(t, s, 2)

		chain := epicParkChain(t, s)
		want := []string{
			"retry node other: a node that is not parked (refused: node other of epic " + claimEpic + " is not parked, " +
				"and no run of the epic is parked or its node's latest failed integrate run, so no retry reruns anything)",
			"retry epic: the check runs again (taken)",
		}
		earlier := []string{parkChainReason(1)}
		if chain.Seq != 2 || chain.Park != parkChainReason(2) || !reflect.DeepEqual(chain.Earlier, earlier) ||
			!reflect.DeepEqual(chain.Actions, want) {
			t.Errorf("park chain of park 2 = %+v, want park 2 after park 1, actions %q", chain, want)
		}
	})

	t.Run("changed_since_lines", func(t *testing.T) {
		t.Parallel()
		s := openEpicStore(t)
		createEpic(t, s, fullEpic(claimEpic))
		base := closeRow(t, s, claimEpic).StoredBase
		parkChainNode(t, s, 1)
		answerPark(t, s, retryEpicAction("the check runs again"))
		startCheckRun(t, s)
		if err := s.EndNodes(context.Background(), claimEpic, []NodeEnd{
			{Path: parkedCheck, Outcome: "passed"},
		}, parkChainAt(1).Add(30*time.Second)); err != nil {
			t.Fatalf("EndNodes: %v", err)
		}

		parkChainNode(t, s, 2)
		sinceFirst := []string{
			"stored base: unchanged at " + commitOrNone(base), "candidate: unchanged at none",
			"node runs passed since: " + parkedCheck, "release steps passed since: none",
		}
		if got := epicParkChain(t, s).Changes; !reflect.DeepEqual(got, sinceFirst) {
			t.Errorf("changes of park 2 = %q, want %q: the node run passed after park 1", got, sinceFirst)
		}

		answerPark(t, s, retryEpicAction("the check runs once more"))
		parkChainNode(t, s, 3)
		sinceSecond := []string{
			"stored base: unchanged at " + commitOrNone(base), "candidate: unchanged at none",
			"node runs passed since: none", "release steps passed since: none",
		}
		if got := epicParkChain(t, s).Changes; !reflect.DeepEqual(got, sinceSecond) {
			t.Errorf("changes of park 3 = %q, want %q: nothing passed after park 2", got, sinceSecond)
		}
	})

	t.Run("replaced_task_continues_chain", func(t *testing.T) {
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

		chain := taskParkHistory(t, s, claimEpic, 2)
		earlier := []string{"the build of T1 parked"}
		actions := []string{"fail task 1: the build cannot reach the store (taken)"}
		if chain.Park != "the build of T2 parked" || !reflect.DeepEqual(chain.Earlier, earlier) ||
			!reflect.DeepEqual(chain.Actions, actions) {
			t.Errorf(
				"park chain of the replacing park = %+v, want park T2 after %q with actions %q",
				chain,
				earlier,
				actions,
			)
		}
	})
}
