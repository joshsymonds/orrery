package store

import (
	"context"
	"fmt"
	"slices"
	"testing"
)

// This file checks KnownHangs, the open hang items a run's rulings are shown: the newest of a large repository's open
// hangs by occurrence, the count of the open hangs and of the other open items the slice leaves out, and the items a
// hang slice never holds. The records are invented, and their times are unix seconds the test gives the store, so no
// test reads a clock.

// hangBase is the unix second of the first synthetic occurrence of the hang fixtures.
const hangBase = 1_700_000_000

// hangIdentity returns the identity of the nth synthetic hang: a test of its own, with a sign of its own, of kind hang.
func hangIdentity(n int) FailureIdentity {
	return FailureIdentity{
		Package: "internal/hangs/pkg", Test: fmt.Sprintf("TestHang%02d", n), File: "pkg/hang_test.go",
		Sign: fmt.Sprintf("hang-sign-%02d", n), Kind: FailureKindHang,
		Description: fmt.Sprintf("hang %02d waits forever", n),
	}
}

// hangTests returns the test of each item, in order.
func hangTests(items []FailureItem) []string {
	got := make([]string, 0, len(items))
	for _, item := range items {
		got = append(got, item.Identity.Test)
	}
	return got
}

// hangThirteenLedger returns a store whose ledgerRepo holds 13 open hang items, TestHang01 to TestHang13, and three
// open assertion items reported later than any hang. TestHang12 and TestHang13 share their newest occurrence's time,
// and TestHang01 is reported again after all the others, so it is the newest by occurrence though the oldest recorded.
func hangThirteenLedger(t *testing.T) *Store {
	t.Helper()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	for n := 1; n <= 13; n++ {
		recordLedger(t, s, ledgerEpicA, fmt.Sprintf("hang:%02d", n), hangIdentity(n), hangBase+10*int64(min(n, 12)))
	}
	recordLedger(t, s, ledgerEpicA, "hang:01-again", hangIdentity(1), hangBase+1000)
	for n := 1; n <= 3; n++ {
		recordLedger(t, s, ledgerEpicA, fmt.Sprintf("assertion:%d", n),
			ledgerIdentity(fmt.Sprintf("TestLateAssertion%d", n), "a late assertion"), hangBase+2000+int64(n))
	}
	return s
}

// TestKnownHangsStoreNewestTenOfThirteen checks that KnownHangs of 13 open hang items and three open assertions returns
// the 10 hangs with the newest occurrences, newest first, each with its occurrence count and newest occurrence, that
// Open counts the 13 hangs, and that Ledger counts the 6 open items the slice leaves out: 3 hangs and the 3 assertions.
func TestKnownHangsStoreNewestTenOfThirteen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := hangThirteenLedger(t)
	slice, err := s.KnownHangs(ctx, ledgerRepo, 10)
	if err != nil {
		t.Fatalf("KnownHangs: %v", err)
	}
	want := []string{
		"TestHang01", "TestHang13", "TestHang12", "TestHang11", "TestHang10",
		"TestHang09", "TestHang08", "TestHang07", "TestHang06", "TestHang05",
	}
	if got := hangTests(slice.Items); !slices.Equal(got, want) {
		t.Fatalf("KnownHangs items = %v, want %v", got, want)
	}
	if slice.Open != 13 {
		t.Errorf("KnownHangs Open = %d, want 13", slice.Open)
	}
	if slice.Ledger.Repository != ledgerRepo || slice.Ledger.Others != 6 {
		t.Errorf("KnownHangs Ledger = repository %q with %d others, want %q with 6",
			slice.Ledger.Repository, slice.Ledger.Others, ledgerRepo)
	}
	if got := hangTests(slice.Ledger.Items); !slices.Equal(got, want) {
		t.Errorf("KnownHangs Ledger items = %v, want %v", got, want)
	}
	newest := slice.Items[0]
	if newest.Occurrences != 2 || newest.Newest.Source != "hang:01-again" ||
		newest.Newest.Created.Unix() != hangBase+1000 {
		t.Errorf("KnownHangs first item has %d occurrences and newest %q at %d, want 2 at hang:01-again at %d",
			newest.Occurrences, newest.Newest.Source, newest.Newest.Created.Unix(), hangBase+1000)
	}
}

// TestKnownHangsStoreLimitZero checks that a limit of zero or less returns no items and still counts the open hangs and
// every other open item of the repository.
func TestKnownHangsStoreLimitZero(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := hangThirteenLedger(t)
	for _, limit := range []int{0, -1} {
		slice, err := s.KnownHangs(ctx, ledgerRepo, limit)
		if err != nil {
			t.Fatalf("KnownHangs with limit %d: %v", limit, err)
		}
		if len(slice.Items) != 0 || slice.Open != 13 || slice.Ledger.Others != 16 {
			t.Errorf("KnownHangs with limit %d = %d items, Open %d, Others %d; want 0 items, Open 13, Others 16",
				limit, len(slice.Items), slice.Open, slice.Ledger.Others)
		}
	}
}

// TestKnownHangsStoreLeavesOutClosedAndOtherKinds checks that KnownHangs holds only the open hangs: a closed hang, a
// set aside hang, an open assertion and an open build are left out of Items, while the open assertion and build are
// counted among the others and the closed and set aside hangs are not counted at all.
func TestKnownHangsStoreLeavesOutClosedAndOtherKinds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	recordLedger(t, s, ledgerEpicA, "hang:open", hangIdentity(1), hangBase+100)
	recordLedger(t, s, ledgerEpicA, "hang:closed", hangIdentity(2), hangBase+500)
	setLedgerState(t, s, knownItemID(t, s, "TestHang02"),
		FailureStateChange{State: FailureClosed, Words: "fixed"}, hangBase+510)
	recordLedger(t, s, ledgerEpicA, "hang:set-aside", hangIdentity(3), hangBase+600)
	setLedgerState(t, s, knownItemID(t, s, "TestHang03"),
		FailureStateChange{State: FailureSetAside, Words: "not now"}, hangBase+610)
	recordLedger(t, s, ledgerEpicA, "assertion", ledgerIdentity("TestAssertion", "wrong count"), hangBase+400)
	recordLedger(t, s, ledgerEpicA, "build", FailureIdentity{
		Package: "internal/build", Test: "TestBuild", Kind: FailureKindBuild, Description: "does not build",
	}, hangBase+700)

	slice, err := s.KnownHangs(ctx, ledgerRepo, 10)
	if err != nil {
		t.Fatalf("KnownHangs: %v", err)
	}
	if got := hangTests(slice.Items); !slices.Equal(got, []string{"TestHang01"}) {
		t.Errorf("KnownHangs items = %v, want [TestHang01]", got)
	}
	if slice.Open != 1 {
		t.Errorf("KnownHangs Open = %d, want 1", slice.Open)
	}
	if slice.Ledger.Others != 2 {
		t.Errorf("KnownHangs Ledger.Others = %d, want 2: the open assertion and the open build", slice.Ledger.Others)
	}
}

// TestKnownHangsStoreNoOpenHang checks that a repository with no open hang returns no items and Open 0 while its other
// open items are counted, and that the hang of another repository is not counted for it.
func TestKnownHangsStoreNoOpenHang(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	createLedgerEpic(t, s, ledgerEpicB, ledgerOtherRepo)
	recordLedger(t, s, ledgerEpicA, "assertion:first", ledgerIdentity("TestFirst", "first"), hangBase+100)
	recordLedger(t, s, ledgerEpicA, "assertion:second", ledgerIdentity("TestSecond", "second"), hangBase+200)
	recordLedger(t, s, ledgerEpicA, "hang:closed", hangIdentity(1), hangBase+300)
	setLedgerState(t, s, knownItemID(t, s, "TestHang01"),
		FailureStateChange{State: FailureClosed, Words: "fixed"}, hangBase+310)
	recordLedger(t, s, ledgerEpicB, "hang:other", hangIdentity(2), hangBase+400)

	slice, err := s.KnownHangs(ctx, ledgerRepo, 10)
	if err != nil {
		t.Fatalf("KnownHangs: %v", err)
	}
	if len(slice.Items) != 0 || slice.Open != 0 || slice.Ledger.Others != 2 {
		t.Errorf("KnownHangs of a repository with no open hang = %d items, Open %d, Others %d; "+
			"want 0 items, Open 0, Others 2", len(slice.Items), slice.Open, slice.Ledger.Others)
	}

	other, err := s.KnownHangs(ctx, ledgerOtherRepo, 10)
	if err != nil {
		t.Fatalf("KnownHangs of %s: %v", ledgerOtherRepo, err)
	}
	if got := hangTests(other.Items); !slices.Equal(got, []string{"TestHang02"}) || other.Open != 1 {
		t.Errorf("KnownHangs of %s = items %v, Open %d; want [TestHang02], Open 1", ledgerOtherRepo, got, other.Open)
	}
}
