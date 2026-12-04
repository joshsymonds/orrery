package store

import (
	"context"
	"slices"
	"testing"
)

// This file checks the known failures an epic's turn is shown: the open items of its repository an occurrence of the
// epic reported, the open items in its directories, and on a first turn with no directory every open item of the
// repository. The records are invented, and their times are unix seconds the test gives the store, so no test reads a
// clock.

const (
	knownEpicFresh = "orrery-6a7b8c9/known-fresh"
	knownEpicOther = "orrery-6a7b8c9/known-other"
)

// knownIdentity returns the identity of a synthetic failure named test in package pkg, which is empty for a failure
// with no package.
func knownIdentity(pkg, test string) FailureIdentity {
	return FailureIdentity{
		Package: pkg, Test: test, File: "synthetic_test.go", Sign: "sign-a", Kind: FailureKindAssertion,
		Description: "synthetic failure of " + test,
	}
}

// knownItemID returns the id of the item of repository that tests test, failing the test when there is none.
func knownItemID(t *testing.T, s *Store, repository, test string) int64 {
	t.Helper()
	items, err := s.FailureItems(context.Background(), repository)
	if err != nil {
		t.Fatalf("FailureItems(%q): %v", repository, err)
	}
	for _, item := range items {
		if item.Identity.Test == test {
			return item.ID
		}
	}
	t.Fatalf("no item of %q tests %s", repository, test)
	return 0
}

// knownChosen returns the known failures q chooses as "test reason" strings, in the order KnownFailures returns them.
func knownChosen(t *testing.T, s *Store, q KnownFailureQuery) []string {
	t.Helper()
	failures, err := s.KnownFailures(context.Background(), q)
	if err != nil {
		t.Fatalf("KnownFailures(%+v): %v", q, err)
	}
	chosen := make([]string, 0, len(failures))
	for _, failure := range failures {
		chosen = append(chosen, failure.Identity.Test+" "+failure.Why)
	}
	return chosen
}

// checkKnownChosen fails the test unless q chooses want.
func checkKnownChosen(t *testing.T, s *Store, q KnownFailureQuery, want []string) {
	t.Helper()
	if got := knownChosen(t, s, q); !slices.Equal(got, want) {
		t.Fatalf("KnownFailures(%+v) = %q, want %q", q, got, want)
	}
}

// TestPlannerKnownFailuresSelection_ReportedByEpic checks that the reported selection is the open items an occurrence
// of the epic reported, ordered by occurrence count, and that it includes an item with no package the epic reported.
// An item another epic reported alone is left out, since no directory is named.
func TestPlannerKnownFailuresSelection_ReportedByEpic(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	createLedgerEpic(t, s, ledgerEpicB, ledgerRepo)
	recordLedger(t, s, ledgerEpicA, "gate:a1", knownIdentity("internal/alpha", "TestAlpha"), 1_700_000_100)
	recordLedger(t, s, ledgerEpicB, "gate:b1", knownIdentity("internal/alpha", "TestAlpha"), 1_700_000_150)
	recordLedger(t, s, ledgerEpicA, "gate:a2", knownIdentity("", "TestNoPackage"), 1_700_000_200)
	recordLedger(t, s, ledgerEpicB, "gate:b2", knownIdentity("internal/alpha", "TestOnlyB"), 1_700_000_300)

	checkKnownChosen(t, s, KnownFailureQuery{Epic: ledgerEpicA}, []string{
		"TestAlpha reported", "TestNoPackage reported",
	})
}

// TestPlannerKnownFailuresSelection_Directory checks that the directory selection is the open items whose package is
// one of the query's directories, with a leading "./" and a trailing "/" trimmed. An item both reported and in a
// directory appears once, under reported. Items in other directories, and items with no package that the epic did not
// report, are left out, and a first turn that names a directory does not choose the whole repository.
func TestPlannerKnownFailuresSelection_Directory(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	createLedgerEpic(t, s, ledgerEpicB, ledgerRepo)
	recordLedger(t, s, ledgerEpicB, "gate:b1", knownIdentity("internal/alpha", "TestDirAlpha"), 1_700_000_100)
	recordLedger(t, s, ledgerEpicB, "gate:b2", knownIdentity("internal/beta", "TestDirBeta"), 1_700_000_200)
	recordLedger(t, s, ledgerEpicB, "gate:b3", knownIdentity("internal/beta", "TestDirBeta"), 1_700_000_250)
	recordLedger(t, s, ledgerEpicA, "gate:a1", knownIdentity("internal/alpha", "TestDirReported"), 1_700_000_300)
	recordLedger(t, s, ledgerEpicB, "gate:b4", knownIdentity("internal/gamma", "TestDirGamma"), 1_700_000_400)
	recordLedger(t, s, ledgerEpicB, "gate:b5", knownIdentity("", "TestDirNoPackage"), 1_700_000_500)

	want := []string{"TestDirReported reported", "TestDirBeta directory", "TestDirAlpha directory"}
	dirs := []string{"./internal/alpha/", "internal/beta"}
	checkKnownChosen(t, s, KnownFailureQuery{Epic: ledgerEpicA, Dirs: dirs}, want)
	checkKnownChosen(t, s, KnownFailureQuery{Epic: ledgerEpicA, Dirs: dirs, FirstTurn: true}, want)
}

// TestPlannerKnownFailuresSelection_FirstTurnOrdering checks that on a first turn with no directory the repository
// selection is every open item of the repository, ordered by occurrence count, most first, then most recently changed,
// and that an item of another repository is left out. A later turn with no directory and no report chooses nothing.
// An epic that reported items on its first turn sees those first, under reported, each item once.
func TestPlannerKnownFailuresSelection_FirstTurnOrdering(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	createLedgerEpic(t, s, ledgerEpicB, ledgerRepo)
	createLedgerEpic(t, s, knownEpicFresh, ledgerRepo)
	createLedgerEpic(t, s, knownEpicOther, ledgerOtherRepo)
	recordLedger(t, s, ledgerEpicB, "gate:one", knownIdentity("internal/alpha", "TestFirstOne"), 1_700_000_100)
	recordLedger(t, s, ledgerEpicB, "gate:two-a", knownIdentity("", "TestFirstTwo"), 1_700_000_110)
	recordLedger(t, s, ledgerEpicB, "gate:two-b", knownIdentity("", "TestFirstTwo"), 1_700_000_120)
	recordLedger(t, s, ledgerEpicA, "gate:two-c", knownIdentity("", "TestFirstTwo"), 1_700_000_130)
	recordLedger(t, s, ledgerEpicB, "gate:four-a", knownIdentity("internal/beta", "TestFirstFour"), 1_700_000_140)
	recordLedger(t, s, ledgerEpicA, "gate:four-b", knownIdentity("internal/beta", "TestFirstFour"), 1_700_000_150)
	recordLedger(t, s, ledgerEpicB, "gate:three", knownIdentity("internal/beta", "TestFirstThree"), 1_700_000_300)
	recordLedger(t, s, knownEpicOther, "gate:other", knownIdentity("internal/other", "TestOtherRepo"), 1_700_000_500)

	checkKnownChosen(t, s, KnownFailureQuery{Epic: knownEpicFresh, FirstTurn: true}, []string{
		"TestFirstTwo repository", "TestFirstFour repository", "TestFirstThree repository", "TestFirstOne repository",
	})
	checkKnownChosen(t, s, KnownFailureQuery{Epic: ledgerEpicA, FirstTurn: true}, []string{
		"TestFirstTwo reported", "TestFirstFour reported", "TestFirstThree repository", "TestFirstOne repository",
	})
	checkKnownChosen(t, s, KnownFailureQuery{Epic: knownEpicFresh}, nil)
}

// TestPlannerKnownFailuresSelection_OpenOnly checks that closed, fixing and set aside items are left out of every
// selection: the reported one, the directory one and the first-turn repository one. Only the open item is chosen.
func TestPlannerKnownFailuresSelection_OpenOnly(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	createLedgerEpic(t, s, ledgerEpicB, ledgerRepo)
	createLedgerEpic(t, s, knownEpicFresh, ledgerRepo)
	recordLedger(t, s, ledgerEpicA, "gate:closed", knownIdentity("internal/alpha", "TestClosed"), 1_700_000_100)
	recordLedger(t, s, ledgerEpicA, "gate:fixing", knownIdentity("", "TestFixing"), 1_700_000_120)
	recordLedger(t, s, ledgerEpicB, "gate:set-aside", knownIdentity("internal/beta", "TestSetAside"), 1_700_000_140)
	recordLedger(t, s, ledgerEpicA, "gate:open", knownIdentity("internal/alpha", "TestOpen"), 1_700_000_160)

	setLedgerState(t, s, knownItemID(t, s, ledgerRepo, "TestClosed"),
		FailureStateChange{State: FailureClosed, Words: "fixed in the tip"}, 1_700_000_200)
	setLedgerState(t, s, knownItemID(t, s, ledgerRepo, "TestFixing"),
		FailureStateChange{State: FailureFixing, Words: "being fixed", Epic: ledgerEpicB}, 1_700_000_210)
	setLedgerState(t, s, knownItemID(t, s, ledgerRepo, "TestSetAside"),
		FailureStateChange{State: FailureSetAside, Words: "held for the owner"}, 1_700_000_220)

	dirs := []string{"internal/alpha", "internal/beta"}
	checkKnownChosen(t, s, KnownFailureQuery{Epic: ledgerEpicA, Dirs: dirs}, []string{"TestOpen reported"})
	checkKnownChosen(t, s, KnownFailureQuery{Epic: knownEpicFresh, FirstTurn: true}, []string{"TestOpen repository"})
}
