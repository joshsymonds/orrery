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
		if err := s.CreateEpic(ctx, store.ChangeRow{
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

// TestBriefKnownFailuresListsOnlyReported checks the block of a task whose files are in internal/beta, for an epic that
// reported TestReported in internal/alpha: the block lists the item the epic reported, and leaves out the item in the
// task's directory and the item in internal/gamma, which the epic did not report, counting both with the other open
// items. No item is listed for the directory it is in.
func TestBriefKnownFailuresListsOnlyReported(t *testing.T) {
	t.Parallel()
	s := knownBriefStore(t)
	known, err := s.KnownFailures(t.Context(), knownBriefEpic)
	if err != nil {
		t.Fatalf("KnownFailures: %v", err)
	}

	block := knownFailuresBlock(known, nil)
	line := fmt.Sprintf("- item %d: package internal/alpha, test TestReported, file internal/alpha/synthetic_test.go, "+
		"kind assertion: synthetic failure of TestReported", knownBriefID(t, s, "TestReported"))
	if !slices.Contains(strings.Split(block, "\n"), line) {
		t.Errorf("block has no line %q:\n%s", line, block)
	}
	for _, test := range []string{"TestDirectory", "TestElsewhere"} {
		if strings.Contains(block, test) {
			t.Errorf("block lists %s, which the epic did not report:\n%s", test, block)
		}
	}
	if want := "2 other open items of the failure ledger of " + knownBriefRepo + " are not listed here."; !strings.Contains(
		block,
		want,
	) {
		t.Errorf("block lacks the count %q:\n%s", want, block)
	}
}

// TestBriefKnownFailuresWording checks the block's wording for listed items: the heading, one line per item with its
// id, package, test, file, kind and description, each empty field as none and the description on one line, the count of
// the other open items with the search and show commands, and the rule on a listed failure, which names the item a
// search found.
func TestBriefKnownFailuresWording(t *testing.T) {
	t.Parallel()
	failures := []store.FailureItem{
		{ID: 7, Identity: store.FailureIdentity{
			Package: "internal/alpha", Test: "TestReported", File: "internal/alpha/a_test.go",
			Kind: store.FailureKindHang, Description: "waits\nfor a  lock",
		}},
		{ID: 8, Identity: store.FailureIdentity{
			Kind: store.FailureKindAssertion, Description: "no package, test or file",
		}},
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
		"This epic reported no open item of the failure ledger.",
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

// TestBriefKnownFailuresEmptyStore checks that a task whose epic reported nothing gets the empty block, with no error.
func TestBriefKnownFailuresEmptyStore(t *testing.T) {
	t.Parallel()
	s := knownBriefStore(t)
	const quiet = "orrery-0668c87/known-quiet"
	if err := s.CreateEpic(t.Context(), store.ChangeRow{
		ID: quiet, Repository: knownBriefRepo, Title: "synthetic epic", Phase: "accepted",
		Created: time.Unix(knownBriefClock, 0), Changed: time.Unix(knownBriefClock, 0),
	}); err != nil {
		t.Fatalf("CreateEpic %s: %v", quiet, err)
	}
	known, err := s.KnownFailures(t.Context(), quiet)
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
// only the item the epic reported, none of the 997 noise items nor the item in the task's directory, and ends with the
// count of the 999 it leaves out and the commands that search them and read one.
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
	known, err := s.KnownFailures(t.Context(), knownBriefEpic)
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
	if len(listed) != 1 || !strings.Contains(listed[0], "test TestReported") {
		t.Errorf("block lists %q, want only TestReported whole", listed)
	}
	for _, want := range []string{
		"999 other open items of the failure ledger of " + knownBriefRepo + " are not listed here.",
		"failure_list with {\"repository\":\"" + knownBriefRepo + "\",\"open\":true,\"search\":\"<word>\"}",
		"failure_get with {\"item\":<n>}",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("block lacks %q:\n%s", want, block)
		}
	}
	if strings.Contains(block, "TestNoise") {
		t.Errorf("block lists a noise item, want none whole")
	}
}
