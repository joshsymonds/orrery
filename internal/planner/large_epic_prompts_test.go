package planner

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/largeepictest"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestLargeEpicPromptsPlanner renders the planner's prompt of the last turn of the large epic: 300 decisions, 40 turns,
// its Requirements and tasks, and a ledger of 1,000 open items of which 200 are in the failing package, where its first
// task works. Its Known failures section lists whole only the first largeepictest.LedgerListed of the 20 the epic
// reported, and counts the rest, and the prompt stays under 256 KiB, counted in bytes.
func TestLargeEpicPromptsPlanner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	largeepictest.RecordLedger(t, s, runnerEpicID, runnerRepo)
	row, err := s.Epic(ctx, runnerEpicID)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	epic := largeepictest.Grow(row)
	known, err := s.KnownFailures(ctx, epic.ID)
	if err != nil {
		t.Fatalf("KnownFailures: %v", err)
	}
	if want := largeepictest.LedgerListed; len(known.Items) != want ||
		known.Others != largeepictest.LedgerOpen-want {
		t.Fatalf("known failures = %d listed, %d others; want %d listed and %d others", len(known.Items),
			known.Others, want, largeepictest.LedgerOpen-want)
	}
	prompt, err := Prompt(epic, largeepictest.TurnCount, nil, nil, nil, Held{Known: known}, store.ParkHistory{})
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	largeepictest.CheckSize(t, "planner", prompt)
	largeepictest.CheckDecisions(t, prompt, largeepictest.Summary{ID: epic.ID, Turns: true})
}

func TestLargeEpicPromptsPlannerIndexesEveryRequirementWithoutCaptures(t *testing.T) {
	t.Parallel()
	epic := largeepictest.Grow(store.ChangeRow{ID: "test-long"})
	large := strings.Repeat("é", 20000) + "not-in-the-index"
	for i := range epic.Requirements {
		r := &epic.Requirements[i]
		r.Text = r.ID + " restart " + large
		r.Evidence = "raw-evidence-" + large
		r.Item.Capture = []string{"raw-capture-" + large}
		r.Item.Conclusion = "raw-conclusion-" + large
	}
	epic.Requirements[0].Item.AfterRelease = true
	task := &epic.Tasks[0]
	task.Requirements = []string{"R2", "R15"}
	task.Writer, task.WriterReason = "builder", "The restart and cleanup share state."
	task.Evidence = epic.Requirements[1].Item
	task.AdditionalEvidence = []evidence.Item{epic.Requirements[14].Item}
	prompt := promptOf(t, epic, largeepictest.TurnCount, summaryTestTrigger("T1-approach"))
	largeepictest.CheckSize(t, "planner", prompt)
	largeepictest.CheckDecisions(t, prompt, largeepictest.Summary{ID: epic.ID, Turns: true})
	if !utf8.ValidString(prompt) {
		t.Fatal("a preview split a rune")
	}
	for _, marker := range []string{"not-in-the-index", "raw-evidence-", "raw-capture-", "raw-conclusion-"} {
		if strings.Contains(prompt, marker) {
			t.Errorf("planner prompt includes %s", marker)
		}
	}
	for _, r := range epic.Requirements {
		if n := strings.Count(prompt, "- "+r.ID+": "+r.ID+" restart é"); n != 1 {
			t.Errorf("got %d previews of %s, want 1", n, r.ID)
		}
	}
	inOrder(t, prompt,
		"… [capture; after release]", "… [capture]",
		`change_get with {"id":"test-long","part":"requirement","requirement":"<id>"}`,
		"## Tasks", "  requirements: R2, R15", "  evidence: 1 primary, 1 additional; change_get part task, task T1",
		"  writer: builder", "  writer_reason: The restart and cleanup share state.",
	)
}

func TestLargeEpicSteeringUsesTheRequirementAndDecisionTools(t *testing.T) {
	t.Parallel()
	epic := largeepictest.Grow(store.ChangeRow{ID: "long-steering"})
	epic.Requirements[0].Item.Capture = []string{strings.Repeat("raw-capture-", 30000)}
	lines, err := SteeringLines(epic)
	if err != nil {
		t.Fatal(err)
	}
	prompt := strings.Join(lines, "\n")
	largeepictest.CheckSize(t, "steering", prompt)
	largeepictest.CheckDecisions(t, prompt, largeepictest.Summary{ID: epic.ID})
	if strings.Contains(prompt, "raw-capture-") ||
		!strings.Contains(prompt, `change_get with {"id":"long-steering","part":"requirement","requirement":"<id>"}`) {
		t.Error("steering needs the requirement index and tool, without the capture")
	}
}
