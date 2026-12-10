package planner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// knownItem returns a known failure of the ledger item id, in package pkg and of test test in file, of kind, with
// occurrences occurrences, chosen for why, and described by description.
func knownItem(
	id int64, pkg, test, file, kind string, occurrences int, why, description string,
) store.KnownFailure {
	return store.KnownFailure{
		FailureItem: store.FailureItem{
			ID: id, Occurrences: occurrences,
			Identity: store.FailureIdentity{Package: pkg, Test: test, File: file, Kind: kind, Description: description},
		},
		Why: why,
	}
}

// knownPrompt returns the prompt of a planner turn of the synthetic epic that holds held, and fails the test when it
// cannot be rendered.
func knownPrompt(t *testing.T, held Held) string {
	t.Helper()
	prompt, err := Prompt(syntheticEpic(), 2, nil, nil, nil, held, store.ParkHistory{})
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	return prompt
}

// knownSectionLines returns the lines of the Known failures section of prompt, which must sit after the Unclaimed
// requirements section and before the Evidence amendments section.
func knownSectionLines(t *testing.T, prompt string) []string {
	t.Helper()
	inOrder(t, prompt, "## Unclaimed requirements", "\n## Known failures\n", "\n## Evidence amendments\n")
	_, after, _ := strings.Cut(prompt, "\n## Known failures\n")
	section, _, _ := strings.Cut(after, "\n## Evidence amendments\n")
	return strings.Split(strings.TrimSuffix(section, "\n"), "\n")
}

// checkKnownSection asserts that the Known failures section of the prompt of held is want, line for line.
func checkKnownSection(t *testing.T, held Held, want []string) {
	t.Helper()
	got := knownSectionLines(t, knownPrompt(t, held))
	if !slices.Equal(got, want) {
		t.Errorf("Known failures section = %q, want %q", got, want)
	}
}

// TestPlannerKnownFailuresSectionReportedByEpic checks that the reported selection renders each item on one line with
// its id, package, test, file, kind, occurrence count, reason and description, and that an item with no package
// renders with (none) for each empty field.
func TestPlannerKnownFailuresSectionReportedByEpic(t *testing.T) {
	t.Parallel()
	checkKnownSection(t, Held{Known: []store.KnownFailure{
		knownItem(12, "internal/planner", "TestPlannerAlpha", "internal/planner/alpha_test.go", "assertion", 3,
			store.KnownFailureReported, "expected 3, got 2"),
		knownItem(14, "", "", "", "build", 1, store.KnownFailureReported, "go vet failed:\n\tvet: x.go:1"),
	}}, []string{
		"- item 12: package internal/planner, test TestPlannerAlpha, file internal/planner/alpha_test.go, " +
			"kind assertion, 3 occurrences, reported by this epic: expected 3, got 2",
		"- item 14: package (none), test (none), file (none), kind build, 1 occurrence, reported by this epic: " +
			"go vet failed: vet: x.go:1",
	})
}

// TestPlannerKnownFailuresSectionInDirectory checks that the directory selection renders its items with the reason
// that they are in a directory of the plan's files, and that a description over several lines renders on one.
func TestPlannerKnownFailuresSectionInDirectory(t *testing.T) {
	t.Parallel()
	checkKnownSection(t, Held{Known: []store.KnownFailure{
		knownItem(20, "internal/planner/sub", "TestBeta", "internal/planner/sub/beta_test.go", "panic", 2,
			store.KnownFailureDirectory, "synthetic failure\n\twith a second line"),
	}}, []string{
		"- item 20: package internal/planner/sub, test TestBeta, file internal/planner/sub/beta_test.go, " +
			"kind panic, 2 occurrences, in a directory of the plan's files: synthetic failure with a second line",
	})
}

// TestPlannerKnownFailuresSectionRepository checks that the repository selection renders its items with the reason
// that they are open items of the repository.
func TestPlannerKnownFailuresSectionRepository(t *testing.T) {
	t.Parallel()
	checkKnownSection(t, Held{Known: []store.KnownFailure{
		knownItem(31, "internal/store", "TestGamma", "internal/store/gamma_test.go", "hang", 5,
			store.KnownFailureRepository, "timed out after 120s"),
	}}, []string{
		"- item 31: package internal/store, test TestGamma, file internal/store/gamma_test.go, kind hang, " +
			"5 occurrences, an open item of the repository: timed out after 120s",
	})
}

// TestPlannerKnownFailuresSectionNone checks that the section says None when no known failure is chosen.
func TestPlannerKnownFailuresSectionNone(t *testing.T) {
	t.Parallel()
	checkKnownSection(t, Held{}, []string{none})
}

// TestPlannerKnownFailuresSectionReadFailed checks that a failed read is stated in the section in place of the items,
// on one line, and that the turn is still rendered.
func TestPlannerKnownFailuresSectionReadFailed(t *testing.T) {
	t.Parallel()
	checkKnownSection(t, Held{KnownErr: errors.New("database is locked\nretry later")}, []string{
		"The known failures could not be read, so none is listed this turn: database is locked retry later",
	})
}

// TestPlannerKnownFailuresSectionQuery checks the query a turn is shown: the directories of its tasks' files that are
// not failed or split, each once in order, and a first turn only when the epic has no task.
func TestPlannerKnownFailuresSectionQuery(t *testing.T) {
	t.Parallel()
	epic := store.EpicRow{ID: "epic-1", Tasks: []store.EpicTask{
		{Seq: 1, Status: taskOpen, Files: []string{"internal/planner/prompt.go", "internal/planner/runner.go"}},
		{Seq: 2, Status: taskDone, Files: []string{"internal/store/failures.go"}},
		{Seq: 3, Status: taskFailed, Files: []string{"internal/build/build.go"}},
		{Seq: 4, Status: store.TaskSplit, Files: []string{"internal/enginehost/split.go"}},
		{Seq: 5, Status: taskGap, Files: []string{"go.mod", "docs/contract.md"}},
	}}
	got := knownFailureQuery(epic)
	want := store.KnownFailureQuery{Epic: "epic-1", Dirs: []string{".", "docs", "internal/planner", "internal/store"}}
	if got.Epic != want.Epic || got.FirstTurn || !slices.Equal(got.Dirs, want.Dirs) {
		t.Errorf("knownFailureQuery = %+v, want %+v", got, want)
	}

	first := knownFailureQuery(store.EpicRow{ID: "epic-2"})
	if !first.FirstTurn || len(first.Dirs) != 0 || first.Epic != "epic-2" {
		t.Errorf("knownFailureQuery of an epic with no task = %+v, want a first turn with no directory", first)
	}
}

// TestPlannerKnownFailuresSectionFromTheLedger starts a planner turn of an epic with no task over a ledger holding one
// open item of the repository, and checks that the step's prompt lists the item in the Known failures section.
func TestPlannerKnownFailuresSectionFromTheLedger(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	if err := s.RecordFailure(ctx, store.FailureRecord{
		Repository: runnerRepo, Source: "upkeep: go test", Commit: "c0ffee", Ruling: store.FailureRulingUpkeep,
		Identity: store.FailureIdentity{
			Package: "internal/planner", Test: "TestPlannerLedger", File: "ledger_test.go",
			Kind: store.FailureKindAssertion, Description: "synthetic ledger failure",
		},
	}, claimedAt().Add(-time.Second)); err != nil {
		t.Fatalf("RecordFailure: %v", err)
	}
	items, err := s.FailureItems(ctx, runnerRepo)
	if err != nil || len(items) != 1 {
		t.Fatalf("FailureItems = %d items, %v, want one", len(items), err)
	}
	turn, err := s.ClaimTurn(ctx, runnerEpicID, claimedAt())
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	steps := newFakeSteps()
	var reads atomic.Int64
	runner := New(runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))
	if _, err := runner.startStep(ctx, runnerEpicID, turn, runnerAgent, originRead{}); err != nil {
		t.Fatalf("startStep: %v", err)
	}
	if len(steps.starts) != 1 {
		t.Fatalf("started %d steps, want 1", len(steps.starts))
	}
	want := fmt.Sprintf("- item %d: package internal/planner, test TestPlannerLedger, file ledger_test.go, "+
		"kind assertion, 1 occurrence, an open item of the repository: synthetic ledger failure", items[0].ID)
	if got := knownSectionLines(t, steps.starts[0].Prompt); !slices.Contains(got, want) {
		t.Errorf("Known failures section = %q, want it to list %q", got, want)
	}
}

// TestPlannerKnownFailuresRoleNamesTheSectionAndItsTask asserts that the role text names the Known failures section,
// says a listed failure the tasks run through is a task of its own planned first with no depends_on, says its evidence
// shows the fix, and says other tasks name its id when they report it.
func TestPlannerKnownFailuresRoleNamesTheSectionAndItsTask(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"The Known failures section lists the failures the ledger already holds, each by its item id.",
		"A listed failure that the tasks' gates or captures will run through is a task of its own, " +
			"planned first with no depends_on, so it starts before the other tasks meet it",
		"Its evidence shows the fix, not a lucky pass",
		"Other tasks name its id, item <n>, when they report it.",
	} {
		if !strings.Contains(role, want) {
			t.Errorf("role text lacks %q", want)
		}
	}
}
