package planner

import (
	"context"
	"testing"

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
}
