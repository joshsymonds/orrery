package enginehost

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// rulingMemoryNow is the time the ruling memory tests read their warden text at.
func rulingMemoryNow() time.Time {
	return time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
}

// rulingMemoryStore is the WardenStore of the ruling memory tests: the warden fake store, with the rulings and the hang
// items it returns, and the grant, repository and limit each read was asked for.
type rulingMemoryStore struct {
	*wardenFakeStore
	rulings      []store.RunRuling
	rulingsErr   error
	hangs        store.HangSlice
	hangsErr     error
	rulingsGrant string
	hangsRepo    string
	hangsLimit   int
}

// RunRulings returns the test's rulings, and records the grant asked for.
func (s *rulingMemoryStore) RunRulings(_ context.Context, grant string) ([]store.RunRuling, error) {
	s.rulingsGrant = grant
	return s.rulings, s.rulingsErr
}

// KnownHangs returns the test's hang items, and records the repository and limit asked for.
func (s *rulingMemoryStore) KnownHangs(_ context.Context, repository string, limit int) (store.HangSlice, error) {
	s.hangsRepo, s.hangsLimit = repository, limit
	return s.hangs, s.hangsErr
}

// rulingMemoryRun returns a command run of grant g-memory in /work/orrery, past its failure point, with no task.
func rulingMemoryRun() grants.BoardRun {
	return grants.BoardRun{
		Grant: "g-memory", Epic: "epic-a", Ref: "step-4", Kind: grants.KindCommand,
		Project: "/work/orrery", Workspace: "/work/orrery", Command: []string{"go", "test", "./..."},
		Since: rulingMemoryNow().Add(-40 * time.Minute),
		Point: 4 * time.Minute, Disaster: 25 * time.Minute, Mark: grants.MarkFailure,
	}
}

// rulingMemoryExceptional returns the exceptional run a warden reads of run from fake, as the warden reads it on host
// box.
func rulingMemoryExceptional(t *testing.T, fake WardenStore, run grants.BoardRun) ExceptionalRun {
	t.Helper()
	w := NewWarden(WardenConfig{Store: fake})
	return w.exceptionalRun(t.Context(), "box", WardenPromptInput{}, run, grants.WardenWake{})
}

// rulingMemorySection returns the part of text from its head, such as "  Known hangs:", up to the line of next, such as
// "  Newest output:". It fails the test when either is missing.
func rulingMemorySection(t *testing.T, text, head, next string) string {
	t.Helper()
	start := strings.Index(text, "\n"+head+":\n")
	if start < 0 {
		t.Fatalf("warden text has no %s section:\n%s", head, text)
	}
	rest := text[start+1:]
	end := strings.Index(rest, "\n  "+next+":")
	if end < 0 {
		t.Fatalf("warden text has no %s after %s:\n%s", next, head, text)
	}
	return rest[:end]
}

// rulingMemoryLine returns the line of text that holds sub, and fails the test when no line does.
func rulingMemoryLine(t *testing.T, text, sub string) string {
	t.Helper()
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, sub) {
			return line
		}
	}
	t.Fatalf("warden text holds no line with %q:\n%s", sub, text)
	return ""
}

// TestRulingMemoryWardenListsBothRulingsNewestFirst: a run ruled twice has both rulings in its warden text, newest
// first, and the warden reads its grant's rulings from the store.
func TestRulingMemoryWardenListsBothRulingsNewestFirst(t *testing.T) {
	t.Parallel()
	now := rulingMemoryNow()
	fake := &rulingMemoryStore{wardenFakeStore: &wardenFakeStore{}, rulings: []store.RunRuling{
		{Grant: "g-memory", Choice: "let_run", Reason: "its output still moves on",
			At: now.Add(-20 * time.Minute), NextLook: now.Add(-15 * time.Minute)},
		{Grant: "g-memory", Choice: "rerun", Reason: "the host was loaded by another run",
			At: now.Add(-50 * time.Minute)},
	}}
	ex := rulingMemoryExceptional(t, fake, rulingMemoryRun())
	if fake.rulingsGrant != "g-memory" {
		t.Errorf("rulings read for grant %q, want g-memory", fake.rulingsGrant)
	}
	text := wardenExceptionalText(now, []ExceptionalRun{ex})
	newest := `  - 14:40 let_run for 300s, "its output still moves on"`
	older := `  - 14:10 rerun, "the host was loaded by another run"`
	if !strings.Contains(text, newest) || !strings.Contains(text, older) {
		t.Fatalf("warden text does not list both rulings:\n%s", text)
	}
	if strings.Index(text, newest) > strings.Index(text, older) {
		t.Errorf("warden text lists the older ruling first:\n%s", text)
	}
}

// TestRulingMemoryWardenListsFiveAndSaysTwoMore: a run ruled seven times has the newest five of its rulings in its
// warden text, and the text says two more exist and that command_metrics reads them.
func TestRulingMemoryWardenListsFiveAndSaysTwoMore(t *testing.T) {
	t.Parallel()
	now := rulingMemoryNow()
	rulings := make([]store.RunRuling, 0, 7)
	for i := range 7 {
		rulings = append(rulings, store.RunRuling{
			Grant: "g-memory", Choice: "rerun", Reason: fmt.Sprintf("reason %d", i),
			At: now.Add(-time.Duration(i+1) * time.Minute),
		})
	}
	fake := &rulingMemoryStore{wardenFakeStore: &wardenFakeStore{}, rulings: rulings}
	ex := rulingMemoryExceptional(t, fake, rulingMemoryRun())
	if len(ex.Rulings) != 5 || ex.RulingsMore != 2 {
		t.Fatalf("run has %d rulings and %d more, want 5 and 2", len(ex.Rulings), ex.RulingsMore)
	}
	text := wardenExceptionalText(now, []ExceptionalRun{ex})
	remaining := text
	for i := range 5 {
		_, after, found := strings.Cut(remaining, fmt.Sprintf(`"reason %d"`, i))
		if !found {
			t.Fatalf("missing or out-of-order ruling %d:\n%s", i, text)
		}
		remaining = after
	}
	for i := 5; i < 7; i++ {
		if strings.Contains(text, fmt.Sprintf(`"reason %d"`, i)) {
			t.Errorf("warden text lists ruling %d, which is beyond the five shown:\n%s", i, text)
		}
	}
	want := `2 more rulings on this run are not listed here; command_metrics with {"grant":"g-memory"} reads them.`
	if !strings.Contains(text, want) {
		t.Errorf("warden text does not hold %q:\n%s", want, text)
	}
}

// TestRulingMemoryWardenHistoryRowShowsStopAndNoneForRerun: a History row of a run a ruling stopped shows the ruling's
// choice, its time and its reason, and that no output was kept. The row of its rerun, with no ruling in its span, shows
// none.
func TestRulingMemoryWardenHistoryRowShowsStopAndNoneForRerun(t *testing.T) {
	t.Parallel()
	const reason = "the host was loaded by another run"
	run := rulingMemoryRun()
	exit := 0
	history := &wardenFakeStore{history: map[string][]store.ProcessRun{
		store.CommandKey(run.Command, run.Workspace): {
			{Host: "box", Started: time.Date(2026, 12, 6, 14, 15, 0, 0, time.UTC),
				RunUsec: (2 * time.Minute).Microseconds(), Exit: &exit},
			{
				Host: "box", Started: time.Date(2026, 12, 6, 14, 0, 0, 0, time.UTC),
				Ended:      time.Date(2026, 12, 6, 14, 10, 0, 0, time.UTC),
				RunUsec:    (10 * time.Minute).Microseconds(),
				StopChoice: "rerun", StopReason: reason, NoOutput: true,
				LastRuling: &store.RunRuling{Choice: "rerun", Reason: reason},
			},
		},
	}}
	ex := rulingMemoryExceptional(t, history, run)
	text := wardenHistoryText(ex)

	stopped := rulingMemoryLine(t, text, "started 2026-12-06T14:00:00Z")
	want := `stopped by a ruling (rerun) at 2026-12-06T14:10:00Z, "` + reason + `"; no output was kept`
	if !strings.Contains(stopped, want) {
		t.Errorf("stopped row = %q, want it to hold %q", stopped, want)
	}
	if got := strings.Count(stopped, "ruling"); got != 1 {
		t.Errorf("stopped row names a ruling %d times, want once", got)
	}
	rerun := rulingMemoryLine(t, text, "started 2026-12-06T14:15:00Z")
	if strings.Contains(rerun, "ruling") {
		t.Errorf("rerun row = %q, want no ruling in it", rerun)
	}
}

// TestRulingMemoryWardenSaysWhyRulingsCouldNotBeRead: when the store cannot read a grant's rulings, the warden text says
// why in place of them.
func TestRulingMemoryWardenSaysWhyRulingsCouldNotBeRead(t *testing.T) {
	t.Parallel()
	fake := &rulingMemoryStore{
		wardenFakeStore: &wardenFakeStore{},
		rulingsErr:      errors.New("list rulings of grant g-memory: gone"),
	}
	ex := rulingMemoryExceptional(t, fake, rulingMemoryRun())
	text := wardenExceptionalText(rulingMemoryNow(), []ExceptionalRun{ex})
	want := "The earlier rulings on this run could not be read: list rulings of grant g-memory: gone."
	if !strings.Contains(text, want) {
		t.Errorf("warden text does not say why the rulings were not read, want %q:\n%s", want, text)
	}
}

// rulingMemoryHangs returns n open hang items of the test's repository, newest first, each with a test, and the
// description "waits on the socket".
func rulingMemoryHangs(n int) []store.FailureItem {
	items := make([]store.FailureItem, 0, n)
	for i := range n {
		items = append(items, store.FailureItem{
			ID: int64(13 - i), Occurrences: 2,
			Identity: store.FailureIdentity{
				Package: "internal/steps", Test: fmt.Sprintf("TestSteps%d", i),
				Kind: store.FailureKindHang, Description: "waits on the socket",
			},
			Newest: store.FailureOccurrence{Created: time.Date(2026, 12, 6, 15-i, 0, 0, 0, time.UTC)},
		})
	}
	return items
}

// TestKnownHangsWardenAsksTheTenNewestAndSaysTenOfThirteen: a run's warden text lists the 10 hang items the store
// gives under a head that says 10 of 13 are open, and ends the list with the ledger's others line. The warden asks the
// store for the run's repository and 10 items.
func TestKnownHangsWardenAsksTheTenNewestAndSaysTenOfThirteen(t *testing.T) {
	t.Parallel()
	ledger := store.LedgerSlice{Repository: "/work/orrery", Others: 3}
	fake := &rulingMemoryStore{wardenFakeStore: &wardenFakeStore{}, hangs: store.HangSlice{
		Open: 13, Items: rulingMemoryHangs(10), Ledger: ledger,
	}}
	ex := rulingMemoryExceptional(t, fake, rulingMemoryRun())
	if fake.hangsRepo != "/work/orrery" || fake.hangsLimit != 10 {
		t.Errorf("hangs read of %q limit %d, want /work/orrery limit 10", fake.hangsRepo, fake.hangsLimit)
	}
	text := wardenExceptionalText(rulingMemoryNow(), []ExceptionalRun{ex})
	if !strings.Contains(text, "  Known hangs:\n  (10 of 13 open, newest first)\n") {
		t.Errorf("warden text does not head its hang list as 10 of 13:\n%s", text)
	}
	newest := `  - #13 internal/steps, TestSteps0, 2 occurrences, last 12-06 15:00 UTC, "waits on the socket"`
	if !strings.Contains(text, newest) {
		t.Errorf("warden text does not hold %q:\n%s", newest, text)
	}
	section := rulingMemorySection(t, text, "  Known hangs", "Newest output")
	lines := strings.Split(strings.TrimRight(section, "\n"), "\n")
	if last := lines[len(lines)-1]; last != "  "+ledger.OthersLine() {
		t.Errorf("hang list ends with %q, want the ledger's others line", last)
	}
}

// TestKnownHangsWardenCutsDescriptionWhenThereIsNoTest: an item with no test leaves the test out of its line, and its
// description is cut to 200 characters.
func TestKnownHangsWardenCutsDescriptionWhenThereIsNoTest(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 200) + strings.Repeat("y", 50)
	fake := &rulingMemoryStore{wardenFakeStore: &wardenFakeStore{}, hangs: store.HangSlice{
		Open: 1, Ledger: store.LedgerSlice{Repository: "/work/orrery"},
		Items: []store.FailureItem{{
			ID: 7, Occurrences: 1,
			Identity: store.FailureIdentity{Package: "internal/pkg", Kind: store.FailureKindHang, Description: long},
			Newest:   store.FailureOccurrence{Created: time.Date(2026, 12, 5, 9, 30, 0, 0, time.UTC)},
		}},
	}}
	ex := rulingMemoryExceptional(t, fake, rulingMemoryRun())
	text := wardenExceptionalText(rulingMemoryNow(), []ExceptionalRun{ex})
	want := `  - #7 internal/pkg, 1 occurrences, last 12-05 09:30 UTC, "` + strings.Repeat("x", 200) + `"`
	if line := rulingMemoryLine(t, text, "#7 internal/pkg"); line != want {
		t.Errorf("hang line = %q, want %q", line, want)
	}
}

// TestKnownHangsWardenSaysNoneOpenAndEndsWithTheLedgerLine: a repository with no open hang item says so in the warden
// text, and still ends the hang list with the ledger's others line.
func TestKnownHangsWardenSaysNoneOpenAndEndsWithTheLedgerLine(t *testing.T) {
	t.Parallel()
	ledger := store.LedgerSlice{Repository: "/work/orrery", Others: 2}
	fake := &rulingMemoryStore{wardenFakeStore: &wardenFakeStore{}, hangs: store.HangSlice{Ledger: ledger}}
	ex := rulingMemoryExceptional(t, fake, rulingMemoryRun())
	text := wardenExceptionalText(rulingMemoryNow(), []ExceptionalRun{ex})
	if !strings.Contains(text, "  Known hangs:\n  No hang item is open.\n") {
		t.Errorf("warden text does not say no hang item is open:\n%s", text)
	}
	section := rulingMemorySection(t, text, "  Known hangs", "Newest output")
	lines := strings.Split(strings.TrimRight(section, "\n"), "\n")
	if last := lines[len(lines)-1]; last != "  "+ledger.OthersLine() {
		t.Errorf("hang list ends with %q, want the ledger's others line", last)
	}
}

// TestKnownHangsWardenSaysWhyItCouldNotBeRead: when the store cannot read a repository's hang items, the warden text
// says why in place of them.
func TestKnownHangsWardenSaysWhyItCouldNotBeRead(t *testing.T) {
	t.Parallel()
	fake := &rulingMemoryStore{
		wardenFakeStore: &wardenFakeStore{},
		hangsErr:        errors.New("known hangs of /work/orrery: unsupported"),
	}
	ex := rulingMemoryExceptional(t, fake, rulingMemoryRun())
	text := wardenExceptionalText(rulingMemoryNow(), []ExceptionalRun{ex})
	want := "  Known hangs:\n  The known hangs could not be read: known hangs of /work/orrery: unsupported.\n"
	if !strings.Contains(text, want) {
		t.Errorf("warden text does not say why the hangs were not read, want %q:\n%s", want, text)
	}
}
