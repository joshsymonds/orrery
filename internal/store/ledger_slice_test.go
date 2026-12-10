package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// This file checks the slices of the failure ledger a step's prompt lists whole: the open items related to a failed
// gate a triage is shown (RelatedFailures), the known failures a planner turn or an implementer is shown on a large
// ledger (KnownFailures), the count of the open items each leaves out and the commands it names for them (OthersLine),
// and the listing's open and search filters (FailureItems). The records are invented, and their times are unix seconds
// the test gives the store, so no test reads a clock.

// sliceLedgerSize is the number of open items the large ledger holds.
const sliceLedgerSize = 1000

// The epics of the large ledger: sliceEpicNoise reported every item of it but the ones a test records itself, and
// sliceEpic is the epic under test.
const (
	sliceEpic      = "orrery-6a7b8c9/slice-epic"
	sliceEpicNoise = "orrery-6a7b8c9/slice-noise"
)

// sliceNoiseIdentity returns the identity of the nth unrelated item of the large ledger: a test of its own in one of
// ten packages under internal/noise, with a sign of its own.
func sliceNoiseIdentity(n int) FailureIdentity {
	return FailureIdentity{
		Package: fmt.Sprintf("internal/noise/p%d", n%10), Test: fmt.Sprintf("TestNoise%04d", n),
		Sign: fmt.Sprintf("noise-sign-%04d", n), Kind: FailureKindAssertion,
		Description: fmt.Sprintf("noise failure %04d", n),
	}
}

// sliceRecord is an item of the large ledger a test records itself: the epic that reports it, and its identity.
type sliceRecord struct {
	epic     string
	identity FailureIdentity
}

// sliceLedger returns a store whose repository ledgerRepo holds sliceLedgerSize open items: related, each reported by
// its own epic, and before them noise sliceEpicNoise reported (sliceNoiseIdentity) to make up the count. It also
// creates sliceEpic.
func sliceLedger(t *testing.T, related []sliceRecord) *Store {
	t.Helper()
	s := openEpicStore(t)
	createLedgerEpic(t, s, sliceEpic, ledgerRepo)
	createLedgerEpic(t, s, sliceEpicNoise, ledgerRepo)
	for n := range sliceLedgerSize - len(related) {
		recordLedger(t, s, sliceEpicNoise, fmt.Sprintf("noise:%d", n), sliceNoiseIdentity(n), 1_700_000_000+int64(n))
	}
	for i, record := range related {
		recordLedger(t, s, record.epic, fmt.Sprintf("related:%d", i), record.identity, 1_700_010_000+int64(i))
	}
	return s
}

// sliceTests returns the test and reason of each item of slice, as "test reason", in its order.
func sliceTests(slice LedgerSlice) []string {
	got := make([]string, 0, len(slice.Items))
	for _, item := range slice.Items {
		got = append(got, item.Identity.Test+" "+item.Why)
	}
	return got
}

// sliceOutput is the output of the failed gate the RelatedFailures tests triage: a failing test in a package of the
// module, whose import path holds the package internal/hot as the ledger keys it.
const sliceOutput = "--- FAIL: TestOther (0.01s)\nFAIL github.com/x/orrery/internal/hot 0.2s\n"

// sliceNames reports whether sliceOutput names text, as kinds.OutputNames holds a triage's identity to its output.
func sliceNames(text string) bool {
	text = strings.Join(strings.Fields(text), " ")
	return text != "" && strings.Contains(strings.Join(strings.Fields(sliceOutput), " "), text)
}

// TestTriageLedgerSlice_RelatedFailures checks the slice a triage is shown on a ledger of 1,000 open items of which
// three relate to the failure: one the epic reported, one whose package the gate's output names and one whose sign is
// the failure's sign. The slice lists exactly those three, in that order of reasons, and counts the 997 others.
func TestTriageLedgerSlice_RelatedFailures(t *testing.T) {
	t.Parallel()
	s := sliceLedger(t, []sliceRecord{
		{epic: sliceEpic, identity: FailureIdentity{
			Package: "internal/cold", Test: "TestReported", Kind: FailureKindHang, Description: "the epic reported it",
		}},
		{epic: sliceEpicNoise, identity: FailureIdentity{
			Package: "internal/hot", Test: "TestInPackage", Kind: FailureKindAssertion, Description: "its package",
		}},
		{epic: sliceEpicNoise, identity: FailureIdentity{
			Sign: "check exit 1", Kind: FailureKindOther, Description: "check exit 1",
		}},
	})
	slice, err := s.RelatedFailures(context.Background(), RelatedFailureQuery{
		Epic: sliceEpic, Names: sliceNames, Sign: "check exit 1",
	})
	if err != nil {
		t.Fatalf("RelatedFailures: %v", err)
	}
	want := []string{"TestReported reported", "TestInPackage output", " sign"}
	if got := sliceTests(slice); !slices.Equal(got, want) {
		t.Errorf("related items = %q, want %q", got, want)
	}
	if slice.Repository != ledgerRepo || slice.Others != sliceLedgerSize-3 {
		t.Errorf("slice = repository %q with %d others, want %q with %d", slice.Repository, slice.Others, ledgerRepo,
			sliceLedgerSize-3)
	}
	for _, item := range slice.Items {
		if item.Occurrences != 1 || item.Identity.Description == "" {
			t.Errorf("related item %+v, want it whole, with its one occurrence and its description", item)
		}
	}
}

// TestTriageLedgerSlice_RelatedByTestAndRootPackage checks that an item whose test the output names is related, that
// an item of the module's root package, keyed ".", is related only by its test, since the dot is in nearly every line,
// and that an item the output names twice is listed once, under its first reason.
func TestTriageLedgerSlice_RelatedByTestAndRootPackage(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createLedgerEpic(t, s, sliceEpic, ledgerRepo)
	createLedgerEpic(t, s, sliceEpicNoise, ledgerRepo)
	recordLedger(t, s, sliceEpicNoise, "test", FailureIdentity{
		Package: "internal/elsewhere", Test: "TestOther", Kind: FailureKindAssertion, Description: "named by test",
	}, 1_700_000_100)
	recordLedger(t, s, sliceEpicNoise, "root", FailureIdentity{
		Package: ".", Test: "TestRootOnly", Kind: FailureKindAssertion, Description: "a root test the output lacks",
	}, 1_700_000_200)
	recordLedger(t, s, sliceEpic, "both", FailureIdentity{
		Package: "internal/hot", Test: "TestBoth", Sign: "check exit 1", Kind: FailureKindOther, Description: "both",
	}, 1_700_000_300)
	slice, err := s.RelatedFailures(context.Background(), RelatedFailureQuery{
		Epic: sliceEpic, Names: sliceNames, Sign: "check exit 1",
	})
	if err != nil {
		t.Fatalf("RelatedFailures: %v", err)
	}
	if got, want := sliceTests(slice), []string{"TestBoth reported", "TestOther output"}; !slices.Equal(got, want) {
		t.Errorf("related items = %q, want %q", got, want)
	}
	if slice.Others != 1 {
		t.Errorf("others = %d, want the root item counted", slice.Others)
	}
}

// TestTriageLedgerSlice_OthersLine checks the line a ledger section ends with: the count of the open items it leaves
// out, in the singular for one, with the search command of the repository and the show command, and a line that says
// no other item is open when it leaves none out. A repository path that is not one shell word is quoted.
func TestTriageLedgerSlice_OthersLine(t *testing.T) {
	t.Parallel()
	commands := " To search them, `orrery failures --repository /work/ledger-repo --open --search <word>` prints " +
		"each open item whose package, test, file, sign, kind or description holds the word, with its description, " +
		"and `orrery failures show <item>` prints one item whole, with its occurrences."
	for _, tc := range []struct {
		slice LedgerSlice
		want  string
	}{
		{
			slice: LedgerSlice{Repository: ledgerRepo, Others: 997},
			want:  "997 other open items of the failure ledger of /work/ledger-repo are not listed here." + commands,
		},
		{
			slice: LedgerSlice{Repository: ledgerRepo, Others: 1},
			want:  "1 other open item of the failure ledger of /work/ledger-repo is not listed here." + commands,
		},
		{
			slice: LedgerSlice{Repository: ledgerRepo},
			want:  "No other item of the failure ledger of /work/ledger-repo is open.",
		},
	} {
		if got := tc.slice.OthersLine(); got != tc.want {
			t.Errorf("OthersLine of %+v = %q, want %q", tc.slice, got, tc.want)
		}
	}
	quoted := LedgerSlice{Repository: "/work/it's here", Others: 2}.OthersLine()
	if want := `--repository '/work/it'\''s here' --open`; !strings.Contains(quoted, want) {
		t.Errorf("OthersLine of a repository with a space and a quote = %q, want it to hold %q", quoted, want)
	}
}

// TestTriageLedgerSlice_OpenAndSearchFilter checks the listing's filters: Open keeps only open items, and Search keeps
// only the items whose package, test, file, sign, kind or description holds the word, compared without case, each
// listed with its description.
func TestTriageLedgerSlice_OpenAndSearchFilter(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	recordLedger(t, s, ledgerEpicA, "a", FailureIdentity{
		Package: "internal/alpha", Test: "TestAlpha", Kind: FailureKindHang, Description: "waits on the Socket forever",
	}, 1_700_000_100)
	recordLedger(t, s, ledgerEpicA, "b", FailureIdentity{
		Package: "internal/socketd", Test: "TestBeta", Kind: FailureKindAssertion, Description: "wrong count",
	}, 1_700_000_200)
	recordLedger(t, s, ledgerEpicA, "c", FailureIdentity{
		Package: "internal/gamma", Test: "TestGamma", Kind: FailureKindAssertion, Description: "socket closed early",
	}, 1_700_000_300)
	recordLedger(t, s, ledgerEpicA, "d", FailureIdentity{
		Package: "internal/delta", Test: "TestDelta", Kind: FailureKindBuild, Description: "does not build",
	}, 1_700_000_400)
	gamma := knownItemID(t, s, "TestGamma")
	setLedgerState(t, s, gamma, FailureStateChange{State: FailureClosed, Words: "fixed"}, 1_700_000_500)

	listed := func(filter FailureFilter) []string {
		t.Helper()
		items, err := s.FailureItems(ctx, filter)
		if err != nil {
			t.Fatalf("FailureItems(%+v): %v", filter, err)
		}
		got := make([]string, 0, len(items))
		for _, item := range items {
			got = append(got, item.Identity.Test+": "+item.Identity.Description)
		}
		return got
	}
	for _, tc := range []struct {
		filter FailureFilter
		want   []string
	}{
		{
			filter: FailureFilter{Repository: ledgerRepo, Open: true},
			want:   []string{"TestDelta: does not build", "TestBeta: wrong count", "TestAlpha: waits on the Socket forever"},
		},
		{
			filter: FailureFilter{Repository: ledgerRepo, Open: true, Search: "SOCKET"},
			want:   []string{"TestBeta: wrong count", "TestAlpha: waits on the Socket forever"},
		},
		{
			filter: FailureFilter{Repository: ledgerRepo, Search: "socket"},
			want: []string{
				"TestGamma: socket closed early", "TestBeta: wrong count", "TestAlpha: waits on the Socket forever",
			},
		},
		{filter: FailureFilter{Repository: ledgerOtherRepo, Open: true, Search: "socket"}, want: []string{}},
	} {
		if got := listed(tc.filter); !slices.Equal(got, tc.want) {
			t.Errorf("FailureItems(%+v) = %q, want %q", tc.filter, got, tc.want)
		}
	}
}

// TestKnownFailuresSlice_LargeLedger checks the known failures on a ledger of 1,000 open items: a turn with no task,
// whose query names no directory, lists none of them whole and counts all 1,000; a later turn lists whole the items the
// epic reported and those in its tasks' directories, and counts the rest.
func TestKnownFailuresSlice_LargeLedger(t *testing.T) {
	t.Parallel()
	s := sliceLedger(t, []sliceRecord{{epic: sliceEpic, identity: FailureIdentity{
		Package: "internal/cold", Test: "TestReported", Kind: FailureKindHang, Description: "the epic reported it",
	}}})
	first, err := s.KnownFailures(context.Background(), KnownFailureQuery{Epic: sliceEpic})
	if err != nil {
		t.Fatalf("KnownFailures of a first turn: %v", err)
	}
	if got := sliceTests(first); !slices.Equal(got, []string{"TestReported reported"}) ||
		first.Others != sliceLedgerSize-1 || first.Repository != ledgerRepo {
		t.Errorf("first turn slice = %q with %d others in %q, want only the reported item and %d others in %q",
			got, first.Others, first.Repository, sliceLedgerSize-1, ledgerRepo)
	}

	fresh := "orrery-6a7b8c9/slice-fresh"
	createLedgerEpic(t, s, fresh, ledgerRepo)
	none, err := s.KnownFailures(context.Background(), KnownFailureQuery{Epic: fresh})
	if err != nil {
		t.Fatalf("KnownFailures of a fresh epic's first turn: %v", err)
	}
	if len(none.Items) != 0 || none.Others != sliceLedgerSize {
		t.Errorf("fresh first turn slice = %d items with %d others, want none listed and %d others",
			len(none.Items), none.Others, sliceLedgerSize)
	}

	later, err := s.KnownFailures(context.Background(), KnownFailureQuery{
		Epic: sliceEpic, Dirs: []string{"internal/noise/p3"},
	})
	if err != nil {
		t.Fatalf("KnownFailures of a later turn: %v", err)
	}
	inDir := sliceLedgerSize / 10
	if len(later.Items) != 1+inDir || later.Items[0].Why != KnownFailureReported ||
		later.Others != sliceLedgerSize-1-inDir {
		t.Fatalf("later slice = %d items with %d others, want the reported item, the %d in internal/noise/p3, and %d "+
			"others", len(later.Items), later.Others, inDir, sliceLedgerSize-1-inDir)
	}
	for _, item := range later.Items[1:] {
		if item.Why != KnownFailureDirectory || item.Identity.Package != "internal/noise/p3" {
			t.Errorf("later slice item %+v, want an item of internal/noise/p3 chosen by its directory", item)
		}
	}
}
