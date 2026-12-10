package build

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// These tests check the known failures block an implementer's prompt ends with: the items an epic reported and the
// items in the directories of the task's files, the count of the other open items with the commands that search them,
// the wording of the block, the empty case, a read that failed, and the orchestrator's rule for a request about a
// known failure. The records are invented, and their times are fixed unix
// seconds the test gives the store, so no test reads a clock.

const (
	knownBriefRepo   = "/repo/known-brief"
	knownBriefEpic   = "orrery-0668c87/known-brief"
	knownBriefOther  = "orrery-0668c87/known-other"
	knownBriefCommit = "0123456789abcdef0123456789abcdef01234567"
	knownBriefClock  = 1_700_000_000
)

// knownBriefStore returns a store holding epic knownBriefEpic, which reported TestReported in internal/alpha, and
// knownBriefOther, which reported TestDirectory in internal/beta and TestElsewhere in internal/gamma.
func knownBriefStore(t *testing.T) *store.Store {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	s, err := store.Open(ctx, path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	for _, id := range []string{knownBriefEpic, knownBriefOther} {
		if err := s.CreateEpic(ctx, store.EpicRow{
			ID: id, Repository: knownBriefRepo, Title: "synthetic epic", Phase: "accepted",
			Created: time.Unix(knownBriefClock, 0), Changed: time.Unix(knownBriefClock, 0),
		}); err != nil {
			t.Fatalf("CreateEpic %s: %v", id, err)
		}
	}
	knownBriefRecord(t, s, knownBriefEpic, "internal/alpha", "TestReported", 1_700_000_100)
	knownBriefRecord(t, s, knownBriefOther, "internal/beta", "TestDirectory", 1_700_000_200)
	knownBriefRecord(t, s, knownBriefOther, "internal/gamma", "TestElsewhere", 1_700_000_300)
	return s
}

// knownBriefRecord records a failure named test in package pkg under epic, at the unix second at.
func knownBriefRecord(t *testing.T, s *store.Store, epic, pkg, test string, at int64) {
	t.Helper()
	if err := s.RecordFailure(t.Context(), store.FailureRecord{
		Epic: epic, Source: "gate:" + test, Commit: knownBriefCommit, Ruling: store.FailureRulingBase,
		KeyLines: "key lines of " + test,
		Identity: store.FailureIdentity{
			Package: pkg, Test: test, File: pkg + "/synthetic_test.go", Sign: "sign-" + test,
			Kind: store.FailureKindAssertion, Description: "synthetic failure of " + test,
		},
	}, time.Unix(at, 0)); err != nil {
		t.Fatalf("RecordFailure of %s: %v", test, err)
	}
}

// knownBriefID returns the id of the item of the store's repository that tests test, failing the test when there is
// none.
func knownBriefID(t *testing.T, s *store.Store, test string) int64 {
	t.Helper()
	items, err := s.FailureItems(t.Context(), store.FailureFilter{Repository: knownBriefRepo})
	if err != nil {
		t.Fatalf("FailureItems: %v", err)
	}
	for _, item := range items {
		if item.Identity.Test == test {
			return item.ID
		}
	}
	t.Fatalf("no item tests %s", test)
	return 0
}

// TestBriefKnownFailuresListsReportedAndDirectory checks the block of a task whose files are in internal/beta, for an
// epic that reported TestReported in internal/alpha: the block lists the item the epic reported and the item in the
// task's directory, each on its own line, and leaves out the item in internal/gamma, which the epic did not report and
// the task's directory does not hold, but counts it with the other open items.
func TestBriefKnownFailuresListsReportedAndDirectory(t *testing.T) {
	t.Parallel()
	s := knownBriefStore(t)
	query := knownFailureQuery(store.EpicRow{ID: knownBriefEpic}, store.EpicTask{
		Files: []string{"internal/beta/b.go"},
	})
	known, err := s.KnownFailures(t.Context(), query)
	if err != nil {
		t.Fatalf("KnownFailures: %v", err)
	}

	block := knownFailuresBlock(known, nil)
	want := []string{
		fmt.Sprintf("- item %d: package internal/alpha, test TestReported, file internal/alpha/synthetic_test.go, "+
			"kind assertion: synthetic failure of TestReported", knownBriefID(t, s, "TestReported")),
		fmt.Sprintf("- item %d: package internal/beta, test TestDirectory, file internal/beta/synthetic_test.go, "+
			"kind assertion: synthetic failure of TestDirectory", knownBriefID(t, s, "TestDirectory")),
	}
	for _, line := range want {
		if !slices.Contains(strings.Split(block, "\n"), line) {
			t.Errorf("block has no line %q:\n%s", line, block)
		}
	}
	if strings.Contains(block, "TestElsewhere") {
		t.Errorf("block lists TestElsewhere, which is in no directory of the task and no one of the epic reported:\n%s",
			block)
	}
	if want := "1 other open item of the failure ledger of " + knownBriefRepo + " is not listed here."; !strings.Contains(
		block,
		want,
	) {
		t.Errorf("block lacks the count %q:\n%s", want, block)
	}
}

// TestBriefKnownFailuresQueryNamesEpicAndDirs checks the query the block is read with: the epic, and the directories of
// the task's files, each once and without the file names.
func TestBriefKnownFailuresQueryNamesEpicAndDirs(t *testing.T) {
	t.Parallel()
	query := knownFailureQuery(store.EpicRow{ID: knownBriefEpic}, store.EpicTask{
		Files: []string{"internal/beta/b.go", "internal/beta/b_test.go", "internal/alpha/a.go"},
	})
	if query.Epic != knownBriefEpic {
		t.Errorf("query epic = %q, want %q", query.Epic, knownBriefEpic)
	}
	if want := []string{"internal/alpha", "internal/beta"}; !slices.Equal(query.Dirs, want) {
		t.Errorf("query dirs = %q, want %q", query.Dirs, want)
	}
}

// TestBriefKnownFailuresWording checks the block's wording for listed items: the heading, one line per item with its
// id, package, test, file, kind and description, each empty field as none and the description on one line, the count of
// the other open items with the search and show commands, and the rule on a listed failure, which names the item a
// search found.
func TestBriefKnownFailuresWording(t *testing.T) {
	t.Parallel()
	failures := []store.KnownFailure{
		{
			FailureItem: store.FailureItem{ID: 7, Identity: store.FailureIdentity{
				Package: "internal/alpha", Test: "TestReported", File: "internal/alpha/a_test.go",
				Kind: store.FailureKindHang, Description: "waits\nfor a  lock",
			}},
			Why: store.KnownFailureReported,
		},
		{
			FailureItem: store.FailureItem{ID: 8, Identity: store.FailureIdentity{
				Kind: store.FailureKindAssertion, Description: "no package, test or file",
			}},
			Why: store.KnownFailureDirectory,
		},
	}
	known := store.LedgerSlice{Repository: knownBriefRepo, Items: failures, Others: 12}
	block := knownFailuresBlock(known, nil)
	lines := strings.Split(block, "\n")
	if lines[0] != "Known failures:" {
		t.Errorf("block starts %q, want the heading %q", lines[0], "Known failures:")
	}
	for _, line := range []string{
		"- item 7: package internal/alpha, test TestReported, file internal/alpha/a_test.go, kind hang: waits for a lock",
		"- item 8: package none, test none, file none, kind assertion: no package, test or file",
		known.OthersLine(),
	} {
		if !slices.Contains(lines, line) {
			t.Errorf("block has no line %q:\n%s", line, block)
		}
	}
	for _, phrase := range []string{
		"A listed failure, or one that fails alike at the commit the task started from, is not the task's to diagnose " +
			"or fix.",
		"Run it once at the base to confirm, then report it in upkeep with item set to its id, listed above or found " +
			"by the search above,",
		"or with no item when no open item is it, and go on with the task.",
	} {
		if !strings.Contains(block, phrase) {
			t.Errorf("block lacks the rule text %q:\n%s", phrase, block)
		}
	}
}

// TestBriefKnownFailuresEmpty checks the block when no known failure is listed: it says so, counts the repository's
// open items with the commands that search them, keeps the rule on a failure that fails alike at the start commit,
// reported with the item a search found or with no item, and lists no item.
func TestBriefKnownFailuresEmpty(t *testing.T) {
	t.Parallel()
	known := store.LedgerSlice{Repository: knownBriefRepo, Others: 1000}
	block := knownFailuresBlock(known, nil)
	for _, phrase := range []string{
		"Known failures:",
		"No known failure is listed for this task.",
		known.OthersLine(),
		"A failure that fails alike at the commit the task started from is not the task's to diagnose or fix.",
		"Run it once at the base to confirm, then report it in upkeep with item set to its id when the search above " +
			"finds it open, or with no item, and go on with the task.",
	} {
		if !strings.Contains(block, phrase) {
			t.Errorf("empty block lacks %q:\n%s", phrase, block)
		}
	}
	if strings.Contains(block, "- item ") {
		t.Errorf("empty block lists an item:\n%s", block)
	}
}

// TestBriefKnownFailuresEmptyStore checks that a task whose epic reported nothing and whose directory holds no open
// item gets the empty block, with no error.
func TestBriefKnownFailuresEmptyStore(t *testing.T) {
	t.Parallel()
	s := knownBriefStore(t)
	const quiet = "orrery-0668c87/known-quiet"
	if err := s.CreateEpic(t.Context(), store.EpicRow{
		ID: quiet, Repository: knownBriefRepo, Title: "synthetic epic", Phase: "accepted",
		Created: time.Unix(knownBriefClock, 0), Changed: time.Unix(knownBriefClock, 0),
	}); err != nil {
		t.Fatalf("CreateEpic %s: %v", quiet, err)
	}
	known, err := s.KnownFailures(t.Context(), knownFailureQuery(store.EpicRow{ID: quiet},
		store.EpicTask{Files: []string{"internal/omega/o.go"}}))
	if err != nil {
		t.Fatalf("KnownFailures: %v", err)
	}
	if len(known.Items) != 0 || known.Others != 3 {
		t.Fatalf("KnownFailures = %d items with %d others, want none listed and the three counted", len(known.Items),
			known.Others)
	}
	empty := store.LedgerSlice{Repository: knownBriefRepo, Others: 3}
	if got, want := knownFailuresBlock(known, nil), knownFailuresBlock(empty, nil); got != want {
		t.Errorf("block of a store with no item for the task:\n%s\nwant the empty block:\n%s", got, want)
	}
}

// TestBriefKnownFailuresReadFailed checks the block when the read of the known failures fails: the failure is stated in
// the block, with the rule on a failure that fails alike at the start commit, so the step starts with it.
func TestBriefKnownFailuresReadFailed(t *testing.T) {
	t.Parallel()
	block := knownFailuresBlock(store.LedgerSlice{}, errors.New("store is closed"))
	for _, phrase := range []string{
		"orreryd could not read the known failures, so none is listed here: store is closed.",
		"Run it once at the base to confirm, then report it in upkeep with no item, and go on with the task.",
	} {
		if !strings.Contains(block, phrase) {
			t.Errorf("block of a failed read lacks %q:\n%s", phrase, block)
		}
	}
}

// TestBriefKnownFailuresOrchestratorRole checks the orchestrator's role text on an implementer's request about a known
// failure: the request is answered as known, no try is spent diagnosing it, the rerun keeps the version, and the
// implementer reports the failure in upkeep naming the item.
func TestBriefKnownFailuresOrchestratorRole(t *testing.T) {
	t.Parallel()
	for _, phrase := range []string{
		"A request about a failure the implementer's brief lists as known",
		"is answered as known",
		"do not spend a try diagnosing it",
		"decide rerun with the version unchanged",
		"report it in upkeep naming the item",
	} {
		if !strings.Contains(OrchestratorRole, phrase) {
			t.Errorf("orchestrator role text lacks %q", phrase)
		}
	}
}

// knownSliceSize is the number of open items the large ledger of TestKnownFailuresSlice_BriefLargeLedger holds besides
// the store's three.
const knownSliceSize = 997

// TestKnownFailuresSlice_BriefLargeLedger checks the block of a task over a ledger of 1,000 open items: it lists whole
// the item the epic reported and the item in the task's directory, none of the 997 noise items in other directories,
// and ends with the count of the 998 it leaves out and the commands that search them and read one.
func TestKnownFailuresSlice_BriefLargeLedger(t *testing.T) {
	t.Parallel()
	s := knownBriefStore(t)
	for n := range knownSliceSize {
		knownBriefRecord(
			t,
			s,
			knownBriefOther,
			fmt.Sprintf("internal/noise/p%d", n%10),
			fmt.Sprintf("TestNoise%04d", n),
			1_700_001_000+int64(n),
		)
	}
	known, err := s.KnownFailures(t.Context(), knownFailureQuery(store.EpicRow{ID: knownBriefEpic}, store.EpicTask{
		Files: []string{"internal/beta/b.go"},
	}))
	if err != nil {
		t.Fatalf("KnownFailures: %v", err)
	}
	block := knownFailuresBlock(known, nil)
	var listed []string
	for line := range strings.Lines(block) {
		if strings.HasPrefix(line, "- item ") {
			listed = append(listed, line)
		}
	}
	if len(listed) != 2 || !strings.Contains(listed[0], "test TestReported") ||
		!strings.Contains(listed[1], "test TestDirectory") {
		t.Errorf("block lists %q, want TestReported and TestDirectory whole", listed)
	}
	for _, want := range []string{
		"998 other open items of the failure ledger of " + knownBriefRepo + " are not listed here.",
		"`orrery failures --repository " + knownBriefRepo + " --open --search <word>`",
		"`orrery failures show <item>`",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("block lacks %q:\n%s", want, block)
		}
	}
	if strings.Contains(block, "TestNoise") {
		t.Errorf("block lists a noise item, want none whole")
	}
}
