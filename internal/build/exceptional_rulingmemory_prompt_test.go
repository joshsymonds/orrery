package build

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// rulingMemoryPrompt returns the prompt of the ruling on run for the test's epic and its task 3, offering every choice.
func rulingMemoryPrompt(t *testing.T, run enginehost.ExceptionalRun) string {
	t.Helper()
	epic := excEpic()
	task := epic.Tasks[0]
	prompt, err := exceptionalPrompt(epic, &task, run, excAllChoices(), excNow())
	if err != nil {
		t.Fatalf("exceptionalPrompt = %v, want nil", err)
	}
	return prompt
}

// memoryLine returns the line of section that holds sub, and fails the test when no line does.
func memoryLine(t *testing.T, section, sub string) string {
	t.Helper()
	for _, line := range strings.Split(section, "\n") {
		if strings.Contains(line, sub) {
			return line
		}
	}
	t.Fatalf("section holds no line with %q:\n%s", sub, section)
	return ""
}

// TestRulingMemoryPromptListsBothRulingsNewestFirst: a run ruled twice has both rulings in its Earlier rulings section,
// the newest first, a let_run with its look's delay and each with its time, its choice and its reason.
func TestRulingMemoryPromptListsBothRulingsNewestFirst(t *testing.T) {
	t.Parallel()
	run := excRun(excAllChoices()...)
	run.Rulings = []store.RunRuling{
		{
			Grant: excGrant, Choice: "let_run", Reason: "its output still moves on",
			At:       time.Date(2026, 12, 6, 16, 40, 0, 0, time.UTC),
			NextLook: time.Date(2026, 12, 6, 16, 45, 0, 0, time.UTC),
		},
		{
			Grant: excGrant, Choice: "rerun", Reason: "the host was loaded by another run",
			At: time.Date(2026, 12, 6, 16, 10, 0, 0, time.UTC),
		},
	}
	section := planSection(t, rulingMemoryPrompt(t, run), "Earlier rulings on this run", "Known hangs")
	newest := memoryLine(t, section, `16:40 let_run for 300s, "its output still moves on"`)
	older := memoryLine(t, section, `16:10 rerun, "the host was loaded by another run"`)
	if strings.Index(section, newest) > strings.Index(section, older) {
		t.Errorf("rulings listed older first:\n%s", section)
	}
	if strings.Contains(section, "more ruling") {
		t.Errorf("section says more rulings exist, but the run was ruled twice:\n%s", section)
	}
}

// TestRulingMemoryPromptListsFiveAndSaysTwoMore: a run ruled seven times has five of its rulings listed, and the
// section says two more exist and that command_metrics with the run's grant reads them.
func TestRulingMemoryPromptListsFiveAndSaysTwoMore(t *testing.T) {
	t.Parallel()
	run := excRun(excAllChoices()...)
	for i := range 5 {
		run.Rulings = append(run.Rulings, store.RunRuling{
			Grant: excGrant, Choice: "rerun", Reason: fmt.Sprintf("reason %d", i),
			At: time.Date(2026, 12, 6, 16, 50-i, 0, 0, time.UTC),
		})
	}
	run.RulingsMore = 2
	section := planSection(t, rulingMemoryPrompt(t, run), "Earlier rulings on this run", "Known hangs")
	if got := strings.Count(section, "\n- "); got != 5 {
		t.Errorf("section lists %d rulings, want 5:\n%s", got, section)
	}
	remaining := section
	for i := range 5 {
		_, after, found := strings.Cut(remaining, fmt.Sprintf(`"reason %d"`, i))
		if !found {
			t.Fatalf("missing or out-of-order ruling %d:\n%s", i, section)
		}
		remaining = after
	}
	want := `2 more rulings on this run are not listed here; command_metrics with {"grant":"grant-7"} reads them.`
	if !strings.Contains(section, want) {
		t.Errorf("section does not hold %q:\n%s", want, section)
	}
}

// TestRulingMemoryPromptHistoryRowShowsStopAndNoneForRerun: a History row of a run a ruling stopped shows the ruling's
// choice, its time and its reason, and that no output was kept. The row of its rerun, with no ruling in its span, shows
// none. A run with a last ruling that stopped nothing shows that ruling once.
func TestRulingMemoryPromptHistoryRowShowsStopAndNoneForRerun(t *testing.T) {
	t.Parallel()
	exit := 0
	const reason = "the host was loaded by another run"
	run := excRun(excAllChoices()...)
	run.History = []store.ProcessRun{
		{Host: "orrery-a", Started: time.Date(2026, 12, 6, 14, 15, 0, 0, time.UTC),
			RunUsec: (2 * time.Minute).Microseconds(), Exit: &exit},
		{
			Host: "orrery-a", Started: time.Date(2026, 12, 6, 14, 0, 0, 0, time.UTC),
			Ended: time.Date(2026, 12, 6, 14, 10, 0, 0, time.UTC), RunUsec: (10 * time.Minute).Microseconds(),
			StopChoice: "rerun", StopReason: reason, NoOutput: true,
			LastRuling: &store.RunRuling{Choice: "rerun", Reason: reason},
		},
		{Host: "orrery-a", Started: time.Date(2026, 12, 6, 13, 0, 0, 0, time.UTC),
			RunUsec: (3 * time.Minute).Microseconds(), Exit: &exit,
			LastRuling: &store.RunRuling{Choice: "let_run", Reason: "its output still moves on"}},
	}
	section := planSection(t, rulingMemoryPrompt(t, run), "History", "Earlier rulings on this run")

	stopped := memoryLine(t, section, "started 2026-12-06T14:00:00Z")
	want := `stopped by a ruling (rerun) at 2026-12-06T14:10:00Z, "` + reason + `"; no output was kept`
	if !strings.Contains(stopped, want) {
		t.Errorf("stopped row = %q, want it to hold %q", stopped, want)
	}
	if got := strings.Count(stopped, "ruling"); got != 1 {
		t.Errorf("stopped row names a ruling %d times, want once: the ruling that stopped it is not repeated", got)
	}

	rerun := memoryLine(t, section, "started 2026-12-06T14:15:00Z")
	if strings.Contains(rerun, "ruling") {
		t.Errorf("rerun row = %q, want no ruling in it", rerun)
	}

	last := memoryLine(t, section, "started 2026-12-06T13:00:00Z")
	if want := `last ruling let_run, "its output still moves on"`; !strings.Contains(last, want) {
		t.Errorf("last-ruling row = %q, want it to hold %q", last, want)
	}
}

// memoryHangs returns n open hang items of the test's repository, the newest first, each with a test, one occurrence
// more than the last, and the description "waits on the socket".
func memoryHangs(n int) []store.FailureItem {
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

// TestKnownHangsPromptListsTenOfThirteenUnderItsHead: a run whose repository has 13 open hang items lists the 10 it is
// given under a head that says 10 of 13 are shown, one line each, and ends the section with the ledger's others line.
func TestKnownHangsPromptListsTenOfThirteenUnderItsHead(t *testing.T) {
	t.Parallel()
	run := excRun(excAllChoices()...)
	ledger := store.LedgerSlice{Repository: excRepo, Others: 3}
	run.Hangs = store.HangSlice{Open: 13, Items: memoryHangs(10), Ledger: ledger}
	section := planSection(t, rulingMemoryPrompt(t, run), "Known hangs", "Newest output")
	if !strings.Contains(section, "(10 of 13 open, newest first)") {
		t.Errorf("section does not head its list as 10 of 13:\n%s", section)
	}
	newest := `- #13 internal/steps, TestSteps0, 2 occurrences, last 12-06 15:00 UTC, "waits on the socket"`
	if !strings.Contains(section, newest) {
		t.Errorf("section does not hold the newest item %q:\n%s", newest, section)
	}
	lines := strings.Split(strings.TrimSpace(section), "\n")
	if last := lines[len(lines)-1]; last != ledger.OthersLine() {
		t.Errorf("section ends with %q, want the ledger's others line %q", last, ledger.OthersLine())
	}
}

// TestKnownHangsPromptCutsDescriptionWhenThereIsNoTest: an item with no test leaves the test out of its line and keeps
// its description, cut to 200 characters.
func TestKnownHangsPromptCutsDescriptionWhenThereIsNoTest(t *testing.T) {
	t.Parallel()
	run := excRun(excAllChoices()...)
	long := strings.Repeat("x", 200) + strings.Repeat("y", 50)
	run.Hangs = store.HangSlice{Open: 1, Items: []store.FailureItem{{
		ID: 7, Occurrences: 1,
		Identity: store.FailureIdentity{Package: "internal/pkg", Kind: store.FailureKindHang, Description: long},
		Newest:   store.FailureOccurrence{Created: time.Date(2026, 12, 5, 9, 30, 0, 0, time.UTC)},
	}}, Ledger: store.LedgerSlice{Repository: excRepo}}
	section := planSection(t, rulingMemoryPrompt(t, run), "Known hangs", "Newest output")
	want := `- #7 internal/pkg, 1 occurrences, last 12-05 09:30 UTC, "` + strings.Repeat("x", 200) + `"`
	if line := memoryLine(t, section, "#7 internal/pkg"); line != want {
		t.Errorf("item line = %q, want %q", line, want)
	}
}

// TestKnownHangsPromptSaysNoHangIsOpenAndEndsWithTheLedgerLine: a repository with no open hang item says so, and still
// ends the section with the ledger's others line.
func TestKnownHangsPromptSaysNoHangIsOpenAndEndsWithTheLedgerLine(t *testing.T) {
	t.Parallel()
	run := excRun(excAllChoices()...)
	ledger := store.LedgerSlice{Repository: excRepo, Others: 2}
	run.Hangs = store.HangSlice{Ledger: ledger}
	section := planSection(t, rulingMemoryPrompt(t, run), "Known hangs", "Newest output")
	if !strings.Contains(section, "No hang item is open.") {
		t.Errorf("section does not say no hang item is open:\n%s", section)
	}
	lines := strings.Split(strings.TrimSpace(section), "\n")
	if last := lines[len(lines)-1]; last != ledger.OthersLine() {
		t.Errorf("section ends with %q, want the ledger's others line %q", last, ledger.OthersLine())
	}
}
