package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// This file checks the slice of the failure ledger a step's prompt lists whole: the known failures a planner turn, an
// implementer or a triage is shown on a large ledger (KnownFailures), the count of the open items it leaves out and the
// commands it names for them (OthersLine), and the listing's open and search filters (FailureItems). The records are invented, and their times are unix seconds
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

// sliceTests returns the test of each item of slice, in its order.
func sliceTests(slice LedgerSlice) []string {
	got := make([]string, 0, len(slice.Items))
	for _, item := range slice.Items {
		got = append(got, item.Identity.Test)
	}
	return got
}

// TestTriageLedgerSlice_OthersLine checks the line a ledger section ends with: the count of the open items it leaves
// out, in the singular for one, with the failure_list call that searches the repository and the failure_get call that
// reads one, and a line that says no other item is open when it leaves none out. A repository path with a quote in it
// is written as a JSON string.
func TestTriageLedgerSlice_OthersLine(t *testing.T) {
	t.Parallel()
	commands := " To search them, failure_list with {\"repository\":\"/work/ledger-repo\",\"open\":true," +
		"\"search\":\"<word>\"} prints each open item whose package, test, file, sign, kind or description holds " +
		"the word, with its description, and failure_get with {\"item\":<n>} prints one item whole, with its " +
		"occurrences. Both are reached as the MCP tool of their name or as `orrery tool NAME` with their JSON " +
		"arguments on stdin."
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
	quoted := LedgerSlice{Repository: `/work/it's "here"`, Others: 2}.OthersLine()
	if want := `{"repository":"/work/it's \"here\"","open":true`; !strings.Contains(quoted, want) {
		t.Errorf("OthersLine of a repository with a quote = %q, want it to hold %q", quoted, want)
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

// TestKnownFailuresSlice_LargeLedger checks the known failures on a ledger of 1,000 open items: an epic that reported
// one of them is shown that one whole, with its occurrence and description, and the 999 others counted; an epic that
// reported none is shown none and all 1,000 counted. Items in the same package as the reported one, or with the same
// sign, are not listed: no item is chosen by matching.
func TestKnownFailuresSlice_LargeLedger(t *testing.T) {
	t.Parallel()
	s := sliceLedger(t, []sliceRecord{{epic: sliceEpic, identity: FailureIdentity{
		Package: "internal/noise/p3", Test: "TestReported", Sign: "noise-sign-0003", Kind: FailureKindHang,
		Description: "the epic reported it",
	}}})
	reported, err := s.KnownFailures(context.Background(), sliceEpic)
	if err != nil {
		t.Fatalf("KnownFailures of the reporting epic: %v", err)
	}
	if got := sliceTests(reported); !slices.Equal(got, []string{"TestReported"}) ||
		reported.Others != sliceLedgerSize-1 || reported.Repository != ledgerRepo {
		t.Errorf("reporting epic's slice = %q with %d others in %q, want only the reported item and %d others in %q",
			got, reported.Others, reported.Repository, sliceLedgerSize-1, ledgerRepo)
	}
	for _, item := range reported.Items {
		if item.Occurrences != 1 || item.Identity.Description == "" {
			t.Errorf("known item %+v, want it whole, with its one occurrence and its description", item)
		}
	}

	fresh := "orrery-6a7b8c9/slice-fresh"
	createLedgerEpic(t, s, fresh, ledgerRepo)
	none, err := s.KnownFailures(context.Background(), fresh)
	if err != nil {
		t.Fatalf("KnownFailures of a fresh epic: %v", err)
	}
	if len(none.Items) != 0 || none.Others != sliceLedgerSize {
		t.Errorf("fresh epic's slice = %d items with %d others, want none listed and %d others",
			len(none.Items), none.Others, sliceLedgerSize)
	}
}

// TestKnownFailuresSlice_ManyReportedShowsTheMostReported checks the known failures of an epic that reported every
// one of the 1,000 open items: the slice lists only the KnownFailuresShown items with the most occurrences, each whole,
// and counts every other open item, the ones the epic reported among them, in Others, which OthersLine names the
// failure tools for.
func TestKnownFailuresSlice_ManyReportedShowsTheMostReported(t *testing.T) {
	t.Parallel()
	s := sliceLedger(t, nil)
	for n := range KnownFailuresShown {
		recordLedger(t, s, sliceEpicNoise, fmt.Sprintf("again:%d", n), sliceNoiseIdentity(n), 1_700_020_000+int64(n))
	}
	slice, err := s.KnownFailures(context.Background(), sliceEpicNoise)
	if err != nil {
		t.Fatalf("KnownFailures of the epic that reported every item: %v", err)
	}
	want := make([]string, 0, KnownFailuresShown)
	for n := range KnownFailuresShown {
		want = append(want, sliceNoiseIdentity(n).Test)
	}
	got := sliceTests(slice)
	slices.Sort(got)
	if !slices.Equal(got, want) || slice.Others != sliceLedgerSize-KnownFailuresShown {
		t.Errorf("slice = %q with %d others, want the %d items reported twice, %q, and %d others",
			got, slice.Others, KnownFailuresShown, want, sliceLedgerSize-KnownFailuresShown)
	}
	for _, item := range slice.Items {
		if item.Occurrences != 2 {
			t.Errorf("known item %+v, want it whole, with its two occurrences", item)
		}
	}
}
