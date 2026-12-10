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

// knownRepo is the repository the Known failures section's slices are cut from.
const knownRepo = "/work/known-repo"

// knownOthers returns the line the Known failures section ends with for a slice of knownRepo that leaves others open
// items out (store.LedgerSlice.OthersLine).
func knownOthers(others int) string {
	return store.LedgerSlice{Repository: knownRepo, Others: others}.OthersLine()
}

// TestPlannerKnownFailuresSectionReportedByEpic checks that the reported selection renders each item on one line with
// its id, package, test, file, kind, occurrence count, reason and description, that an item with no package renders
// with (none) for each empty field, and that the section ends with the count of the other open items.
func TestPlannerKnownFailuresSectionReportedByEpic(t *testing.T) {
	t.Parallel()
	checkKnownSection(t, Held{Known: store.LedgerSlice{Repository: knownRepo, Others: 5, Items: []store.KnownFailure{
		knownItem(12, "internal/planner", "TestPlannerAlpha", "internal/planner/alpha_test.go", "assertion", 3,
			store.KnownFailureReported, "expected 3, got 2"),
		knownItem(14, "", "", "", "build", 1, store.KnownFailureReported, "go vet failed:\n\tvet: x.go:1"),
	}}}, []string{
		"- item 12: package internal/planner, test TestPlannerAlpha, file internal/planner/alpha_test.go, " +
			"kind assertion, 3 occurrences, reported by this epic: expected 3, got 2",
		"- item 14: package (none), test (none), file (none), kind build, 1 occurrence, reported by this epic: " +
			"go vet failed: vet: x.go:1",
		knownOthers(5),
	})
}

// TestPlannerKnownFailuresSectionInDirectory checks that the directory selection renders its items with the reason
// that they are in a directory of the plan's files, and that a description over several lines renders on one.
func TestPlannerKnownFailuresSectionInDirectory(t *testing.T) {
	t.Parallel()
	checkKnownSection(t, Held{Known: store.LedgerSlice{Repository: knownRepo, Items: []store.KnownFailure{
		knownItem(20, "internal/planner/sub", "TestBeta", "internal/planner/sub/beta_test.go", "panic", 2,
			store.KnownFailureDirectory, "synthetic failure\n\twith a second line"),
	}}}, []string{
		"- item 20: package internal/planner/sub, test TestBeta, file internal/planner/sub/beta_test.go, " +
			"kind panic, 2 occurrences, in a directory of the plan's files: synthetic failure with a second line",
		knownOthers(0),
	})
}

// TestKnownFailuresSlice_NoneListedCountsOthers checks that a section that lists no item whole still states how many
// open items the repository holds and the commands that search them and read one.
func TestKnownFailuresSlice_NoneListedCountsOthers(t *testing.T) {
	t.Parallel()
	checkKnownSection(t, Held{Known: store.LedgerSlice{Repository: knownRepo, Others: 1000}}, []string{
		"1000 other open items of the failure ledger of " + knownRepo + " are not listed here. To search them, " +
			"`orrery failures --repository " + knownRepo + " --open --search <word>` prints each open item whose " +
			"package, test, file, sign, kind or description holds the word, with its description, and " +
			"`orrery failures show <item>` prints one item whole, with its occurrences.",
	})
}

// TestPlannerKnownFailuresSectionNone checks that the section says None when the repository holds no open item.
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
// not failed or split, each once in order, and no directory for an epic with no task.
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
	if got.Epic != want.Epic || !slices.Equal(got.Dirs, want.Dirs) {
		t.Errorf("knownFailureQuery = %+v, want %+v", got, want)
	}

	first := knownFailureQuery(store.EpicRow{ID: "epic-2"})
	if len(first.Dirs) != 0 || first.Epic != "epic-2" {
		t.Errorf("knownFailureQuery of an epic with no task = %+v, want no directory", first)
	}
}

// knownLedgerSize is the number of open items the large ledger of the KnownFailuresSlice tests holds.
const knownLedgerSize = 1000

// recordKnownLedger records knownLedgerSize open items under runnerRepo, as upkeep with no epic: one test each, in ten
// packages internal/noise/p0 to p9.
func recordKnownLedger(t *testing.T, s *store.Store) {
	t.Helper()
	for n := range knownLedgerSize {
		if err := s.RecordFailure(context.Background(), store.FailureRecord{
			Repository: runnerRepo, Source: fmt.Sprintf("upkeep:%d", n), Commit: "c0ffee",
			Ruling: store.FailureRulingUpkeep,
			Identity: store.FailureIdentity{
				Package: fmt.Sprintf("internal/noise/p%d", n%10), Test: fmt.Sprintf("TestNoise%04d", n),
				Kind: store.FailureKindAssertion, Description: fmt.Sprintf("noise failure %04d", n),
			},
		}, claimedAt().Add(-time.Hour)); err != nil {
			t.Fatalf("RecordFailure %d: %v", n, err)
		}
	}
}

// TestKnownFailuresSlice_FirstTurnListsNone starts the first planner turn of an epic with no task over a ledger of
// 1,000 open items of its repository, none of which it reported, and checks that the step's prompt lists none of them
// whole and ends its Known failures section with their count and the commands that search them and read one.
func TestKnownFailuresSlice_FirstTurnListsNone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	recordKnownLedger(t, s)
	turn, err := s.ClaimTurn(ctx, runnerEpicID, claimedAt())
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	steps := newFakeSteps()
	var reads atomic.Int64
	runner := New(runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))
	if _, err := runner.startStep(ctx, runnerEpicID, turn, runnerAgent); err != nil {
		t.Fatalf("startStep: %v", err)
	}
	if len(steps.starts) != 1 {
		t.Fatalf("started %d steps, want 1", len(steps.starts))
	}
	want := []string{store.LedgerSlice{Repository: runnerRepo, Others: knownLedgerSize}.OthersLine()}
	if got := knownSectionLines(t, steps.starts[0].Prompt); !slices.Equal(got, want) {
		t.Errorf("Known failures section = %q, want only %q", got, want)
	}
	if strings.Contains(steps.starts[0].Prompt, "TestNoise") {
		t.Errorf("prompt names an item of the ledger, want none listed whole")
	}
}

// TestKnownFailuresSlice_LaterTurnListsReportedAndDirectories checks a later turn over the same ledger, of an epic
// that reported one item and whose live task has a file in internal/noise/p3: its Known failures section lists the
// reported item and the 100 items of internal/noise/p3 whole, each on its line, and counts the other 899. A failed
// task's directory is not one the section lists.
func TestKnownFailuresSlice_LaterTurnListsReportedAndDirectories(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	recordKnownLedger(t, s)
	if err := s.RecordFailure(ctx, store.FailureRecord{
		Epic: runnerEpicID, Source: "gate:reported", Commit: "c0ffee", Ruling: store.FailureRulingBase,
		Identity: store.FailureIdentity{
			Package: "internal/cold", Test: "TestReported", Kind: store.FailureKindHang, Description: "reported here",
		},
	}, claimedAt().Add(-time.Minute)); err != nil {
		t.Fatalf("RecordFailure of the reported item: %v", err)
	}
	row := store.EpicRow{ID: runnerEpicID, Tasks: []store.EpicTask{
		{Seq: 1, Status: taskOpen, Files: []string{"internal/noise/p3/fix.go"}},
		{Seq: 2, Status: taskFailed, Files: []string{"internal/noise/p4/gone.go"}},
	}}
	known, err := s.KnownFailures(ctx, knownFailureQuery(row))
	if err != nil {
		t.Fatalf("KnownFailures: %v", err)
	}
	lines := knownSectionLines(t, knownPrompt(t, Held{Known: known}))
	inDir := knownLedgerSize / 10
	if len(lines) != 1+inDir+1 {
		t.Fatalf("Known failures section has %d lines, want the reported item, %d in its directory and the count:\n%q",
			len(lines), inDir, lines)
	}
	if !strings.Contains(lines[0], "test TestReported") ||
		!strings.HasSuffix(lines[0], "reported by this epic: reported here") {
		t.Errorf("first line = %q, want the reported item whole", lines[0])
	}
	for _, line := range lines[1 : 1+inDir] {
		if !strings.Contains(line, "package internal/noise/p3,") ||
			!strings.Contains(line, "in a directory of the plan's files: noise failure") {
			t.Errorf("line %q, want an item of internal/noise/p3 listed whole for its directory", line)
		}
	}
	if want := (store.LedgerSlice{Repository: runnerRepo, Others: knownLedgerSize - inDir}).OthersLine(); lines[len(lines)-1] != want {
		t.Errorf("last line = %q, want %q", lines[len(lines)-1], want)
	}
}

// TestPlannerKnownFailuresRoleNamesTheSectionAndItsTask asserts that the role text names the Known failures section,
// says a listed failure the tasks run through is a task of its own planned first with no depends_on, says its evidence
// shows the fix, and says other tasks name its id when they report it.
func TestPlannerKnownFailuresRoleNamesTheSectionAndItsTask(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"The Known failures section lists whole the open items of the ledger this epic reported and those in a " +
			"directory of a live task's files, each by its item id,",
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

// TestKnownFailuresSlice_RoleNamesTheSearch asserts that the role text tells the planner the section counts the other
// open items, and to search them with the listing's --open and --search flags, and read one with show, when a task's
// gate or capture runs code the section does not cover.
func TestKnownFailuresSlice_RoleNamesTheSearch(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"and ends with how many other items of the repository are open",
		"When a task's gate or capture runs code the section does not cover, search those others first:",
		"`orrery failures --repository <path> --open --search <word>`",
		"`orrery failures show <item>`",
	} {
		if !strings.Contains(role, want) {
			t.Errorf("role text lacks %q", want)
		}
	}
}
