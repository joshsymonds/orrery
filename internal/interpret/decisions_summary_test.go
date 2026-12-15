package interpret

import (
	"context"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/largeepictest"
	"github.com/joshsymonds/orrery/internal/store"
)

// largeDecisionsEpic returns epic with the decisions, questions and turns of the large epic of its id: 300 decisions
// and 40 turns.
func largeDecisionsEpic(epic store.ChangeRow) store.ChangeRow {
	large := largeepictest.Epic(epic.ID)
	epic.Decisions, epic.Questions, epic.Turns = large.Decisions, large.Questions, large.Turns
	return epic
}

// TestDecisionsSummaryReleaseIntegrator: the release integrator of an epic of 300 decisions and 40 turns, merging a
// clean merge in progress, is given the owner's and the conversation's decisions and every answer whole, orreryd's
// records cut to their first sentence, the latest deciding turn whole and older turns cut, and the read commands once.
func TestDecisionsSummaryReleaseIntegrator(t *testing.T) {
	t.Parallel()
	w := newCleanWorld(t, nodeRequirements()...)
	w.pass()
	ctx := context.Background()
	row, err := w.s.Epic(ctx, runEpic)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	epic := largeDecisionsEpic(row)
	merge := integratorMerge{repo: w.repo, worktree: w.worktree(), tip: w.tip, origin: w.origin}
	prompt, err := w.runner.integratorPrompt(
		ctx, hostexec.NewLocal(), epic, store.EpicFlow{}, merge, kinds.ReleaseResult{}, integratorFacts{},
	)
	if err != nil {
		t.Fatalf("integratorPrompt: %v", err)
	}
	if !strings.Contains(prompt, "\n## Decisions\n- D1 (by owner): ") {
		t.Fatalf("prompt's Decisions section does not open with D1:\n%s", prompt)
	}
	largeepictest.CheckDecisions(t, prompt, largeepictest.Summary{ID: epic.ID, Turns: true})
}

// TestDecisionsSummaryClosureVerifier: the closure verifier of an epic of 300 decisions and 40 turns is given the
// owner's and the conversation's decisions and every answer whole and orreryd's records cut to their first sentence,
// under Owner decisions and before the finding, with no turn line, and the read commands once.
func TestDecisionsSummaryClosureVerifier(t *testing.T) {
	t.Parallel()
	epic := largeDecisionsEpic(rpEpic())
	prompt := closureStart(epic, "frozen111", "rev222", rpFinding(), "step-9", "verifier").Prompt
	decisions, _, found := strings.Cut(prompt, "\nFinding correctness-2: ")
	if !found || !strings.Contains(decisions, "\nRecorded decisions by maker:\n- D1 (by owner): ") {
		t.Fatalf("prompt lacks Owner decisions before the finding:\n%s", prompt)
	}
	largeepictest.CheckDecisions(t, decisions, largeepictest.Summary{ID: epic.ID})
}
