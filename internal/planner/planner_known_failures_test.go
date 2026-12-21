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
// occurrences occurrences, and described by description.
func knownItem(id int64, pkg, test, file, kind string, occurrences int, description string) store.FailureItem {
	return store.FailureItem{
		ID: id, Occurrences: occurrences,
		Identity: store.FailureIdentity{Package: pkg, Test: test, File: file, Kind: kind, Description: description},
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

// TestPlannerKnownFailuresSectionReportedByEpic checks that each item the epic reported renders on one line with its
// id, package, test, file, kind, occurrence count and description, that an item with no package renders with (none)
// for each empty field, that a description over several lines renders on one, and that the section ends with the
// count of the other open items.
func TestPlannerKnownFailuresSectionReportedByEpic(t *testing.T) {
	t.Parallel()
	checkKnownSection(t, Held{Known: store.LedgerSlice{Repository: knownRepo, Others: 5, Items: []store.FailureItem{
		knownItem(12, "internal/planner", "TestPlannerAlpha", "internal/planner/alpha_test.go", "assertion", 3,
			"expected 3, got 2"),
		knownItem(14, "", "", "", "build", 1, "go vet failed:\n\tvet: x.go:1"),
	}}}, []string{
		"- item 12: package internal/planner, test TestPlannerAlpha, file internal/planner/alpha_test.go, " +
			"kind assertion, 3 occurrences: expected 3, got 2",
		"- item 14: package (none), test (none), file (none), kind build, 1 occurrence: go vet failed: vet: x.go:1",
		knownOthers(5),
	})
}

// TestKnownFailuresSlice_NoneListedCountsOthers checks that a section that lists no item whole still states how many
// open items the repository holds and the commands that search them and read one.
func TestKnownFailuresSlice_NoneListedCountsOthers(t *testing.T) {
	t.Parallel()
	checkKnownSection(t, Held{Known: store.LedgerSlice{Repository: knownRepo, Others: 1000}}, []string{
		"1000 other open items of the failure ledger of " + knownRepo + " are not listed here. To search them, " +
			"failure_list with {\"repository\":\"" + knownRepo + "\",\"open\":true,\"search\":\"<word>\"} prints " +
			"each open item whose package, test, file, sign, kind or description holds the word, with its description, " +
			"and failure_get with {\"item\":<n>} prints one item whole, with its occurrences. Both are reached as the " +
			"MCP tool of their name or as `orrery tool NAME` with their JSON arguments on stdin.",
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
	if _, err := runner.startStep(ctx, runnerEpicID, turn, runnerAgent, originRead{}); err != nil {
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

// TestKnownFailuresSlice_LaterTurnListsOnlyReported checks a later turn over the same ledger, of an epic that
// reported one item and whose task works in internal/noise/p3, where 100 open items sit: its Known failures section
// lists only the reported item whole and counts the other 1,000. No item is listed for the directory it is in.
func TestKnownFailuresSlice_LaterTurnListsOnlyReported(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	recordKnownLedger(t, s)
	if err := s.RecordFailure(ctx, store.FailureRecord{
		Epic: runnerEpicID, Source: "gate:reported", Commit: "c0ffee", Ruling: store.FailureRulingBase,
		Identity: store.FailureIdentity{
			Package: "internal/noise/p3", Test: "TestReported", Kind: store.FailureKindHang,
			Description: "reported here",
		},
	}, claimedAt().Add(-time.Minute)); err != nil {
		t.Fatalf("RecordFailure of the reported item: %v", err)
	}
	known, err := s.KnownFailures(ctx, runnerEpicID)
	if err != nil {
		t.Fatalf("KnownFailures: %v", err)
	}
	lines := knownSectionLines(t, knownPrompt(t, Held{Known: known}))
	want := []string{
		"- item 1001: package internal/noise/p3, test TestReported, file (none), kind hang, 1 occurrence: reported here",
		(store.LedgerSlice{Repository: runnerRepo, Others: knownLedgerSize}).OthersLine(),
	}
	if !slices.Equal(lines, want) {
		t.Errorf("Known failures section = %q, want %q", lines, want)
	}
}

// TestPlannerKnownFailuresRoleNamesTheSectionAndItsTask asserts that the role text names the Known failures section,
// says a listed failure the tasks run through is a task of its own planned first with no depends_on, says its evidence
// shows the fix, and says other tasks name its id when they report it.
func TestPlannerKnownFailuresRoleNamesTheSectionAndItsTask(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	for _, want := range []string{
		"The Known failures section lists whole the open items of the ledger this Change reported, each by its item id,",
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
// open items, and to search them with failure_list's open and search arguments, and read one with failure_get, when a
// task's gate or capture runs code the section does not cover.
func TestKnownFailuresSlice_RoleNamesTheSearch(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	for _, want := range []string{
		"and ends with how many other items of the repository are open",
		"When a task's gate or capture runs code the section does not cover, search those others first:",
		"failure_list with {\"repository\":\"<path>\",\"open\":true,\"search\":\"<word>\"}",
		"failure_get with {\"item\":<n>}",
	} {
		if !strings.Contains(role, want) {
			t.Errorf("role text lacks %q", want)
		}
	}
}
