package planner

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestParkBoundPromptShowsTheChain checks that the prompt of a turn whose epic holds a park at the bound of its chain has
// the Park bound section between Triggers and Spent lines, with the park, its chain's earlier parks, the actions on it
// and what changed since its previous park, and that a turn with no such park has no Park bound section.
func TestParkBoundPromptShowsTheChain(t *testing.T) {
	t.Parallel()
	chain := store.BoundChain{
		Seq: 3, Park: "release step 1 failed: blocked",
		Earlier: []string{"merge of origin's commit c1 conflicts", "release step 1 failed: blocked"},
		Actions: []string{"resume release: the restart cut the step short (taken)"},
		Changes: []string{"stored base: unchanged at b1", "release steps passed since: none"},
	}
	prompt, err := Prompt(syntheticEpic(), 2, syntheticTriggers(), nil, nil, Held{Chain: chain})
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	const section = "\n## Park bound\n" +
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
	if strings.Contains(plain, "## Park bound") {
		t.Errorf("prompt with no park at the bound has a Park bound section:\n%s", plain)
	}
}
