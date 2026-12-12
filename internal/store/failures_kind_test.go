package store

import (
	"context"
	"slices"
	"testing"
)

// This file checks the Kind of a FailureFilter: FailureItems lists only the items of that kind, compared without case,
// and combines it with Open and Search. The fixture is three synthetic items of ledgerRepo: an open hang, a closed hang
// and an open assertion whose description holds the word change, which the search hang also finds.

// kindFixture returns a store holding the three items the kind tests list.
func kindFixture(t *testing.T) *Store {
	t.Helper()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	recordLedger(t, s, ledgerEpicA, "gate:open-hang",
		kindIdentity("TestHangOpen", FailureKindHang, "the socket stalled"), 1_700_000_100)
	recordLedger(t, s, ledgerEpicA, "gate:closed-hang",
		kindIdentity("TestHangClosed", FailureKindHang, "the socket stalled too"), 1_700_000_200)
	recordLedger(t, s, ledgerEpicA, "gate:assertion",
		kindIdentity("TestAssertChange", FailureKindAssertion, "a change broke a count"), 1_700_000_300)
	closed := ledgerFilterItems(t, s, FailureFilter{Repository: ledgerRepo, Search: "TestHangClosed"})
	setLedgerState(t, s, closed[0].ID, FailureStateChange{State: FailureClosed, Words: "fixed"}, 1_700_000_400)
	return s
}

// kindIdentity returns the identity of a synthetic failure in test, of kind, described by description.
func kindIdentity(test, kind, description string) FailureIdentity {
	identity := ledgerIdentity(test, description)
	identity.Kind = kind
	return identity
}

// ledgerFilterItems returns the items filter names, failing the test unless the filter names exactly one.
func ledgerFilterItems(t *testing.T, s *Store, filter FailureFilter) []FailureItem {
	t.Helper()
	items, err := s.FailureItems(context.Background(), filter)
	if err != nil || len(items) != 1 {
		t.Fatalf("FailureItems(%+v) = %+v, %v; want one item", filter, items, err)
	}
	return items
}

// kindTests returns the sorted tests of the items filter names, which must be in ledgerRepo.
func kindTests(t *testing.T, s *Store, filter FailureFilter) []string {
	t.Helper()
	filter.Repository = ledgerRepo
	items, err := s.FailureItems(context.Background(), filter)
	if err != nil {
		t.Fatalf("FailureItems(%+v): %v", filter, err)
	}
	tests := make([]string, 0, len(items))
	for _, item := range items {
		tests = append(tests, item.Identity.Test)
	}
	slices.Sort(tests)
	return tests
}

// wantKindTests fails the test unless filter names exactly the tests want, in any order.
func wantKindTests(t *testing.T, s *Store, filter FailureFilter, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := kindTests(t, s, filter); !slices.Equal(got, want) {
		t.Errorf("FailureItems(%+v) lists %v, want %v", filter, got, want)
	}
}

// TestFailureKind_ListsOnlyItsKind checks that a kind lists only the items of that kind, and that an empty kind lists
// every kind.
func TestFailureKind_ListsOnlyItsKind(t *testing.T) {
	t.Parallel()
	s := kindFixture(t)
	wantKindTests(t, s, FailureFilter{Kind: FailureKindHang}, "TestHangOpen", "TestHangClosed")
	wantKindTests(t, s, FailureFilter{Kind: FailureKindAssertion}, "TestAssertChange")
	wantKindTests(t, s, FailureFilter{}, "TestHangOpen", "TestHangClosed", "TestAssertChange")
}

// TestFailureKind_ComparedWithoutCase checks that a kind matches items of its kind whatever the case it is given in.
func TestFailureKind_ComparedWithoutCase(t *testing.T) {
	t.Parallel()
	s := kindFixture(t)
	wantKindTests(t, s, FailureFilter{Kind: "HANG"}, "TestHangOpen", "TestHangClosed")
}

// TestFailureKind_CombinesWithOpenAndSearch checks that a kind combines with Open and with Search: the open hang item
// only under Open, the assertion item under the search hang when its kind is assertion, and nothing when a kind and a
// search name different items.
func TestFailureKind_CombinesWithOpenAndSearch(t *testing.T) {
	t.Parallel()
	s := kindFixture(t)
	wantKindTests(t, s, FailureFilter{Kind: FailureKindHang, Open: true}, "TestHangOpen")
	wantKindTests(t, s, FailureFilter{Kind: FailureKindAssertion, Search: "hang"}, "TestAssertChange")
	wantKindTests(t, s, FailureFilter{Kind: FailureKindHang, Search: "change"})
}
