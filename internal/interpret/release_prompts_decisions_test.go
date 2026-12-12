package interpret

import (
	"math"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/store"
)

// decisionsSection returns the Decisions section the release integrator's prompt gives epic: the section
// planner.WriteSection writes from planner.DecisionsSummary, as release_integrator_prompt.go writes it.
func decisionsSection(epic store.ChangeRow) string {
	var out strings.Builder
	planner.WriteSection(&out, "Decisions", planner.DecisionsSummary(epic, math.MaxInt64, ""))
	return out.String()
}

// decidedReleaseEpic returns a release epic with two decisions: the answer to its question Q1, which was answered with
// the choice v-prefixed, and a decision whose text runs over two sentences, so a cut of it shows.
func decidedReleaseEpic() store.ChangeRow {
	epic := releaseDecisionsEpic()
	epic.Questions = []store.EpicQuestion{{Seq: 1, Text: "Which tag name?", Choice: "v-prefixed"}}
	epic.Decisions = []store.EpicDecision{
		{ID: "D1", Text: "Tag with the v prefix.", Question: 1, Maker: store.Maker{By: store.MakerOwner}},
		{
			ID: "D2", Text: "Keep the tag on origin. The owner asked for it to stay.",
			Maker: store.Maker{By: store.MakerOwner},
		},
	}
	return epic
}

// releaseDecisionsEpic returns a release epic with one release step and no decision.
func releaseDecisionsEpic() store.ChangeRow {
	return store.ChangeRow{
		ID: "repo/epic-x", Title: "Release the epic", Repository: "/repo/epic-x", Base: "base111",
		ReleaseThen: "The tag is on main.",
		ReleaseSteps: []store.EpicReleaseStep{
			{Step: "tag the release", Target: "main", Undo: "delete the tag"},
		},
	}
}

// TestReleasePromptsCarryDecisions: the release step, judge and release review prompts each hold the epic's Decisions
// section, every decision with the choice its question was answered with, as the release integrator's prompt has it,
// and a None. section when the epic has no decision.
func TestReleasePromptsCarryDecisions(t *testing.T) {
	t.Parallel()
	t.Run("an epic with two decisions, one answering a question with a choice", func(t *testing.T) {
		t.Parallel()
		epic := decidedReleaseEpic()
		assertReleasePromptsHold(t, epic, decisionsSection(epic))
	})
	t.Run("an epic with no decision", func(t *testing.T) {
		t.Parallel()
		epic := releaseDecisionsEpic()
		assertReleasePromptsHold(t, epic, decisionsSection(epic))
	})
}

// assertReleasePromptsHold checks that the release step, judge and release review prompts of epic each hold want.
func assertReleasePromptsHold(t *testing.T, epic store.ChangeRow, want string) {
	t.Helper()
	prompts := []struct{ name, prompt string }{
		{"release step", releaseStepPrompt(epic.ReleaseSteps[0], "0123abcd", epic)},
		{"release judge", releaseJudgePrompt(epic, nil)},
		{"release review", releaseReviewPrompt(epic, "base111", "cand333")},
	}
	for _, p := range prompts {
		if !strings.Contains(p.prompt, want) {
			t.Errorf("%s prompt = %q, want it to hold the Decisions section %q", p.name, p.prompt, want)
		}
	}
}
