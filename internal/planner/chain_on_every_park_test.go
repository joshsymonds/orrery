package planner

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// chainRoundReason is the reason of the release_step park of round n that the chain tests park the runner epic with.
func chainRoundReason(n int) string {
	return fmt.Sprintf("the release integrator stopped round %d", n)
}

// chainRoundRetry is the reason of the retry_epic that answers each release_step park the chain tests park.
const chainRoundRetry = "the release runs again from the round's tip"

// parkRoundStop parks the runner epic as the release_step park of round n, n minutes after the claimed time, so the parks
// of a chain are stored in order.
func parkRoundStop(t *testing.T, s *store.Store, n int) {
	t.Helper()
	at := claimedAt().Add(time.Duration(n) * time.Minute)
	reason := chainRoundReason(n)
	if err := s.ParkEpic(context.Background(), runnerEpicID, store.ParkClassReleaseStep, reason, at); err != nil {
		t.Fatalf("ParkEpic of round %d: %v", n, err)
	}
}

// answerRoundStop claims the planner turn of the runner epic at round n, completes it with a retry_epic and carries the
// retry out, so the release_step park of round n ends.
func answerRoundStop(t *testing.T, s *store.Store, n int) {
	t.Helper()
	ctx := context.Background()
	at := claimedAt().Add(time.Duration(n) * time.Minute)
	turn, err := s.ClaimTurn(ctx, runnerEpicID, at)
	if err != nil {
		t.Fatalf("ClaimTurn of round %d: %v", n, err)
	}
	plan := store.EpicPlan{Actions: []store.EpicActionInput{{Kind: store.ActionRetryEpic, Reason: chainRoundRetry}}}
	if err = s.CompleteTurn(ctx, runnerEpicID, turn.Seq, plan, at); err != nil {
		t.Fatalf("CompleteTurn of round %d: %v", n, err)
	}
	actions, err := s.PendingActions(ctx)
	if err != nil {
		t.Fatalf("PendingActions: %v", err)
	}
	for _, action := range actions {
		if _, err = s.CarryOutAction(ctx, action, at); err != nil {
			t.Fatalf("CarryOutAction of round %d: %v", n, err)
		}
	}
}

// plannerPrompt passes the runner once over s and returns the prompt of the planner turn it starts for the park of the
// runner epic.
func plannerPrompt(t *testing.T, s *store.Store) string {
	t.Helper()
	steps := boundSteps{fakeSteps: newFakeSteps(), result: boundReturn("", retryAction)}
	var reads atomic.Int64
	runner := New(runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))
	runner.Pass(context.Background())
	runner.WaitTurns()
	starts := steps.started()
	if len(starts) != 1 {
		t.Fatalf("steps started = %d, want 1", len(starts))
	}
	return starts[0].Prompt
}

// TestChainOnEveryParkInThePrompt checks that the built prompt of a planner turn on a planner park has the Park chain
// section of the park the turn answers: on a chain's first park, which says that it starts the chain, and on the fifth
// park of the same chain, which lists the four earlier parks and the retry each of them took.
func TestChainOnEveryParkInThePrompt(t *testing.T) {
	t.Parallel()
	t.Run("first park", func(t *testing.T) {
		t.Parallel()
		s := openRunnerStore(t)
		createRunnerEpic(t, s)
		parkRoundStop(t, s, 1)

		prompt := plannerPrompt(t, s)
		inOrder(t, prompt,
			"## Triggers\n",
			"## Park chain\nPark: "+chainRoundReason(1)+"\nThis park starts its chain.\n"+
				"Planner actions on this chain: None.\n",
			"## Spent lines\n",
		)
		if strings.Contains(prompt, "Earlier parks on this chain") ||
			strings.Contains(prompt, "Changed since the chain's previous park") {
			t.Errorf("prompt of the first park lists earlier parks or changes:\n%s", prompt)
		}
	})

	t.Run("fifth park", func(t *testing.T) {
		t.Parallel()
		s := openRunnerStore(t)
		createRunnerEpic(t, s)
		var earlier, actions []string
		for n := 1; n <= 4; n++ {
			parkRoundStop(t, s, n)
			answerRoundStop(t, s, n)
			earlier = append(earlier, "- "+chainRoundReason(n))
			actions = append(actions, "- retry epic: "+chainRoundRetry+" (taken)")
		}
		parkRoundStop(t, s, 5)

		prompt := plannerPrompt(t, s)
		inOrder(t, prompt,
			"## Triggers\n",
			"## Park chain\nPark: "+chainRoundReason(5)+"\n",
			"Earlier parks on this chain:\n"+strings.Join(earlier, "\n")+"\n",
			"Planner actions on this chain:\n"+strings.Join(actions, "\n")+"\n",
			"Changed since the chain's previous park:\n",
			"## Spent lines\n",
		)
	})
}
