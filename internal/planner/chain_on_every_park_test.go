package planner

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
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
	plan := store.PlannerTurnResult{
		Actions: []store.EpicActionInput{{Kind: store.ActionRetryEpic, Reason: chainRoundRetry}},
	}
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
	steps := parkSteps{fakeSteps: newFakeSteps(), result: parkReturn("", retryAction)}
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
			"## Park chain\nPark: "+chainRoundReason(1)+"\nClass: release_step\nThis park starts its chain.\n"+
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
			"## Park chain\nPark: "+chainRoundReason(5)+"\nClass: release_step\n",
			"Earlier parks on this chain:\n"+strings.Join(earlier, "\n")+"\n",
			"Planner actions on this chain:\n"+strings.Join(actions, "\n")+"\n",
			"Changed since the chain's previous park:\n",
			"## Spent lines\n",
		)
	})
}

// parkReturn is a planner return that waits, with questions and actions, each a list of JSON objects joined by commas.
func parkReturn(questions, actions string) string {
	return `{"status":"done","decisions":[],"tasks":[],"verification":"","outline":"o","questions":[` + questions + `],"actions":[` +
		actions + `],"outcome":"wait"}`
}

// parkSteps is a Steps whose steps end as done as soon as they start, each with result.
type parkSteps struct {
	*fakeSteps
	result string
}

// Start starts the step on the embedded fakeSteps and ends it as done with result.
func (s parkSteps) Start(ctx context.Context, start enginehost.StepStart) (string, error) {
	id, err := s.fakeSteps.Start(ctx, start)
	if err != nil {
		return "", err
	}
	s.end(id, store.StepRow{End: "done", Result: s.result})
	return id, nil
}

// TestChainOnEveryParkPromptShowsTheChain checks that a turn whose epic holds a planner park and was given gap turns has
// the Park chain section after the Gap turns section and before the Spent lines, with the park, its chain's earlier
// parks, the actions on it and what changed since its previous park.
func TestChainOnEveryParkPromptShowsTheChain(t *testing.T) {
	t.Parallel()
	history := store.ParkHistory{
		Seq: 3, Park: "release step 1 failed: blocked",
		Earlier: []string{"merge of origin's commit c1 conflicts", "release step 1 failed: blocked"},
		Actions: []string{"resume release: the restart cut the step short (taken)"},
		Changes: []string{"stored base: unchanged at b1", "release steps passed since: none"},
	}
	held := Held{Gaps: []string{"gap reviewer:floor: turn 1 of the gap"}}
	epic := syntheticEpic()
	epic.Parked, epic.ParkClass = history.Park, store.ParkClassReleaseStep
	prompt, err := Prompt(epic, 2, syntheticTriggers(), nil, nil, held, history)
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	inOrder(t, prompt,
		"## Gap turns\n",
		"## Park chain\nPark: release step 1 failed: blocked\nClass: release_step\n"+
			"Earlier parks on this chain:\n"+
			"- merge of origin's commit c1 conflicts\n"+
			"- release step 1 failed: blocked\n"+
			"Planner actions on this chain:\n"+
			"- resume release: the restart cut the step short (taken)\n"+
			"Changed since the chain's previous park:\n"+
			"- stored base: unchanged at b1\n"+
			"- release steps passed since: none\n",
		"## Spent lines\n",
	)
}
