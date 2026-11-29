package planner

import (
	"context"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// boundReturn is a planner return that waits, with questions and actions, each a list of JSON objects joined by commas.
func boundReturn(questions, actions string) string {
	return `{"status":"done","decisions":[],"tasks":[],"outline":"o","questions":[` + questions + `],"actions":[` +
		actions + `],"outcome":"wait"}`
}

// retryAction is a retry_epic action a park test returns.
const retryAction = `{"kind":"retry_epic","args":"","reason":"the check runs again"}`

// TestChainOnEveryParkPromptShowsTheChain checks that the prompt of a turn whose epic holds a planner park has the Park
// chain section between Triggers and Spent lines, with the park, its chain's earlier parks, the actions on it and what
// changed since its previous park, and that a turn with no planner park has no Park chain section.
func TestChainOnEveryParkPromptShowsTheChain(t *testing.T) {
	t.Parallel()
	chain := store.ParkChain{
		Seq: 3, Park: "release step 1 failed: blocked",
		Earlier: []string{"merge of origin's commit c1 conflicts", "release step 1 failed: blocked"},
		Actions: []string{"resume release: the restart cut the step short (taken)"},
		Changes: []string{"stored base: unchanged at b1", "release steps passed since: none"},
	}
	prompt, err := Prompt(syntheticEpic(), 2, syntheticTriggers(), nil, nil, Held{Chain: chain})
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	const section = "\n## Park chain\n" +
		"Park: release step 1 failed: blocked\n" +
		"Earlier parks on this chain:\n" +
		"- merge of origin's commit c1 conflicts\n" +
		"- release step 1 failed: blocked\n" +
		"Planner actions on this chain:\n" +
		"- resume release: the restart cut the step short (taken)\n" +
		"Changed since the chain's previous park:\n" +
		"- stored base: unchanged at b1\n" +
		"- release steps passed since: none\n"
	inOrder(t, prompt, "## Triggers\n", section, "## Spent lines\n")

	plain, err := Prompt(syntheticEpic(), 2, syntheticTriggers(), nil, nil, Held{})
	if err != nil {
		t.Fatalf("Prompt with no bound chain: %v", err)
	}
	if strings.Contains(plain, "## Park chain") {
		t.Errorf("prompt with no planner park has a Park chain section:\n%s", plain)
	}
}

// boundSteps is a Steps whose steps end as done as soon as they start, each with result.
type boundSteps struct {
	*fakeSteps
	result string
}

// Start starts the step on the embedded fakeSteps and ends it as done with result.
func (s boundSteps) Start(ctx context.Context, start enginehost.StepStart) (string, error) {
	id, err := s.fakeSteps.Start(ctx, start)
	if err != nil {
		return "", err
	}
	s.end(id, store.StepRow{End: "done", Result: s.result})
	return id, nil
}
