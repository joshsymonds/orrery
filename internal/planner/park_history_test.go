package planner

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// waitReturn is a planner return that waits, with actions, a list of JSON objects joined by commas.
func waitReturn(actions string) string {
	return `{"status":"done","decisions":[],"tasks":[],"verification":"","outline":"o","questions":[],"actions":[` + actions +
		`],"outcome":"wait"}`
}

// The actions the park history tests return.
const (
	retryAction = `{"kind":"retry_epic","args":"","reason":"the check runs again"}`
	otherAction = `{"kind":"retry_node","args":"{\"node\":\"other\"}","reason":"a node that is not parked"}`
)

// TestParkHistoryPromptShowsTheChain checks that the prompt of a turn whose epic holds a planner park has the Park
// history section between Triggers and Spent lines: the park, its chain's earlier parks, the actions on it with their
// outcomes, what changed since its previous park, and the no-progress line, which names one park alone or the first of
// several. The first park of a chain shows no earlier park, no action and no changes, and a turn with no planner park
// has no Park chain section.
func TestParkHistoryPromptShowsTheChain(t *testing.T) {
	t.Parallel()
	history := store.ParkHistory{
		Seq: 3, Park: "release step 1 failed: blocked",
		Earlier: []string{"merge of origin's commit c1 conflicts", "release step 1 failed: blocked"},
		Actions: []string{
			"resume release: the restart cut the step short (taken)",
			"retry node other: a node that is not parked (refused: node other is not parked)",
		},
		Changes: []string{"stored base: unchanged at b1", "release steps passed since: none"},
		Streak:  4,
	}
	const chain = "\n## Park chain\n" +
		"Park: release step 1 failed: blocked\n" +
		"Class: release_step\n" +
		"Earlier parks on this chain:\n" +
		"- merge of origin's commit c1 conflicts\n" +
		"- release step 1 failed: blocked\n" +
		"Planner actions on this chain:\n" +
		"- resume release: the restart cut the step short (taken)\n" +
		"- retry node other: a node that is not parked (refused: node other is not parked)\n" +
		"Changed since the chain's previous park:\n" +
		"- stored base: unchanged at b1\n" +
		"- release steps passed since: none\n"
	const several = "No progress since the first of the 4 planner parks before this one: no node run or release " +
		"step passed, and the stored base did not move.\n"
	inOrder(t, promptWithHistory(t, store.ParkClassReleaseStep, history),
		"## Triggers\n", chain+several, "## Spent lines\n")

	history.Streak = 1
	const one = "No progress since the planner park before this one: no node run or release step passed, and the " +
		"stored base did not move.\n"
	inOrder(t, promptWithHistory(t, store.ParkClassReleaseStep, history),
		"## Triggers\n", chain+one, "## Spent lines\n")

	first := store.ParkHistory{Seq: 1, Park: "workflow node check failed: exit 1", Actions: []string{}}
	const alone = "\n## Park chain\n" +
		"Park: workflow node check failed: exit 1\n" +
		"Class: node\n" +
		"This park starts its chain.\n" +
		"Planner actions on this chain: None.\n" +
		"\n## Spent lines\n"
	inOrder(t, promptWithHistory(t, store.ParkClassNode, first), "## Triggers\n", alone)

	if plain := promptWithHistory(t, "", store.ParkHistory{}); strings.Contains(plain, "## Park chain") {
		t.Errorf("prompt with no planner park has a Park chain section:\n%s", plain)
	}
}

// promptWithHistory returns the prompt of turn 2 of the synthetic epic with its triggers and history, parked with the
// history's park of class when history holds one, failing the test on error.
func promptWithHistory(t *testing.T, class store.ParkClass, history store.ParkHistory) string {
	t.Helper()
	epic := syntheticEpic()
	if history.Seq != 0 {
		epic.Parked, epic.ParkClass = history.Park, class
	}
	prompt, err := Prompt(epic, 2, syntheticTriggers(), nil, nil, Held{}, history)
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	return prompt
}

// doneSteps is a Steps whose steps end as done as soon as they start, each with result.
type doneSteps struct {
	*fakeSteps
	result string
}

// Start starts the step on the embedded fakeSteps and ends it as done with result.
func (s doneSteps) Start(ctx context.Context, start enginehost.StepStart) (string, error) {
	id, err := s.fakeSteps.Start(ctx, start)
	if err != nil {
		return "", err
	}
	s.end(id, store.StepRow{End: "done", Result: s.result})
	return id, nil
}

// historyParkReason is the reason of the node park n the runner park history test stores, counted from 1.
func historyParkReason(n int) string {
	return "workflow node check failed: run " + string(rune('0'+n))
}

// answerRunnerPark claims a turn of the runner epic at at, completes it with actions and carries them out.
func answerRunnerPark(t *testing.T, s *store.Store, at time.Time, actions ...store.EpicActionInput) {
	t.Helper()
	ctx := context.Background()
	turn, err := s.ClaimTurn(ctx, runnerEpicID, at)
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	if err = s.CompleteTurn(ctx, runnerEpicID, turn.Seq, store.PlannerTurnResult{Actions: actions}, at); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	pending, err := s.PendingActions(ctx)
	if err != nil {
		t.Fatalf("PendingActions: %v", err)
	}
	for _, action := range pending {
		if _, err = s.CarryOutAction(ctx, action, at); err != nil {
			t.Fatalf("CarryOutAction: %v", err)
		}
	}
}

// parkRunnerEpic parks the runner epic as node park n, a minute after the one before it.
func parkRunnerEpic(t *testing.T, s *store.Store, n int) time.Time {
	t.Helper()
	at := claimedAt().Add(time.Duration(n) * time.Minute)
	if err := s.ParkEpic(
		context.Background(),
		runnerEpicID,
		store.ParkClassNode,
		historyParkReason(n),
		at,
	); err != nil {
		t.Fatalf("ParkEpic %d: %v", n, err)
	}
	return at
}

// TestParkHistoryRunnerTurnOnAThirdPark checks a planner turn on an epic whose third node park came to a chain holding
// a refused action and two taken retries, with two parks before it and no progress since: the turn's prompt shows the
// chain in its Park chain section, its actions with their outcomes and the no-progress line, its return check passes
// a return whose only action is a retry and refuses one with no action and no question, and the turn's retry, carried
// out by the next pass, ends the park.
func TestParkHistoryRunnerTurnOnAThirdPark(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	retry := store.EpicActionInput{Kind: store.ActionRetryEpic, Reason: "the check runs again"}
	at := parkRunnerEpic(t, s, 1)
	answerRunnerPark(t, s, at, store.EpicActionInput{
		Kind: store.ActionRetryNode, Node: "other", Reason: "a node that is not parked",
	})
	answerRunnerPark(t, s, at, retry)
	answerRunnerPark(t, s, parkRunnerEpic(t, s, 2), retry)
	parkRunnerEpic(t, s, 3)
	steps := doneSteps{fakeSteps: newFakeSteps(), result: waitReturn(retryAction)}
	var reads atomic.Int64
	runner := New(runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))

	runner.Pass(ctx)
	runner.WaitTurns()
	starts := steps.started()
	if len(starts) != 1 {
		t.Fatalf("steps started = %d, want 1", len(starts))
	}
	inOrder(t, starts[0].Prompt,
		"## Park chain\nPark: "+historyParkReason(3)+"\nClass: node\n",
		"Earlier parks on this chain:\n- "+historyParkReason(1)+"\n- "+historyParkReason(2)+"\n",
		"Planner actions on this chain:\n"+
			"- retry node other: a node that is not parked (refused: node other of epic "+runnerEpicID+
			" is not parked, and no run of the epic is parked or its node's latest failed integrate run, so no retry "+
			"reruns anything)\n"+
			"- retry epic: the check runs again (taken)\n"+
			"- retry epic: the check runs again (taken)\n",
		"Changed since the chain's previous park:\n- stored base: ",
		"No progress since the first of the 2 planner parks before this one: no node run or release step "+
			"passed, and the stored base did not move.\n",
		"## Spent lines\n",
	)
	if got := starts[0].ReturnCheck(t.Context(), json.RawMessage(waitReturn(retryAction))); len(got) != 0 {
		t.Errorf("return check of a return with a retry = %q, want none", got)
	}
	want := []string{"actions: the epic is parked (" + historyParkReason(3) +
		"); return an action for the park, a wait, or a catastrophe question"}
	if got := starts[0].ReturnCheck(t.Context(), json.RawMessage(waitReturn(""))); !reflect.DeepEqual(got, want) {
		t.Errorf("return check of a return with no action = %q, want %q", got, want)
	}
	if got := starts[0].ReturnCheck(t.Context(), json.RawMessage(waitReturn(otherAction))); len(got) != 0 {
		t.Errorf("return check of a return with an action the engine will refuse = %q, want none", got)
	}

	runner.Pass(ctx)
	runner.WaitTurns()
	if epic := epicOf(t, s); epic.Parked != "" {
		t.Errorf("park after the retry = %q %q, want none", epic.ParkClass, epic.Parked)
	}
}
