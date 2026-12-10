package store

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"
)

// This file checks the failure ledger's store: how a failure an epic's gate reported is recorded under its repository,
// how a record joins an item, and what the reads and the state change return. An epic's repository is that of its
// contract's newest version, or its own when it has no contract. The records are invented, and their times are unix
// seconds the test
// gives the store, so no test reads a clock.

const (
	ledgerRepo      = "/work/ledger-repo"
	ledgerOtherRepo = "/work/other-ledger-repo"
	ledgerEpicA     = "orrery-6a7b8c9/ledger-a"
	ledgerEpicB     = "orrery-6a7b8c9/ledger-b"
	ledgerEpicC     = "orrery-6a7b8c9/ledger-c"
	ledgerCommit    = "commit-ledger"
	ledgerWriter    = "claude-ledger-writer"
)

// createLedgerEpic creates epic id as an accepted epic of repository, with no contract.
func createLedgerEpic(t *testing.T, s *Store, id, repository string) {
	t.Helper()
	created := time.Unix(1_700_000_000, 0)
	createEpic(t, s, EpicRow{
		ID: id, Repository: repository, Title: "synthetic epic", Phase: "accepted", Created: created, Changed: created,
	})
}

// ledgerIdentity returns the identity of a synthetic failure: a test in one package and file, with one sign and kind,
// described by description.
func ledgerIdentity(test, description string) FailureIdentity {
	return FailureIdentity{
		Package: "example.com/synthetic/pkg", Test: test, File: "pkg/synthetic_test.go", Sign: "sign-a",
		Kind: FailureKindAssertion, Description: description,
	}
}

// recordLedger records an occurrence of identity by epic, reported from source at unix second at, with no named item.
func recordLedger(t *testing.T, s *Store, epic, source string, identity FailureIdentity, at int64) {
	t.Helper()
	if err := s.RecordFailure(context.Background(), FailureRecord{
		Epic: epic, Source: source, Commit: ledgerCommit, Ruling: FailureRulingBase, KeyLines: "key lines of " + source,
		Identity: identity,
	}, time.Unix(at, 0)); err != nil {
		t.Fatalf("RecordFailure from %s: %v", source, err)
	}
}

// ledgerItems returns the items of repository, failing the test unless there are want of them.
func ledgerItems(t *testing.T, s *Store, repository string, want int) []FailureItem {
	t.Helper()
	items, err := s.FailureItems(context.Background(), FailureFilter{Repository: repository})
	if err != nil {
		t.Fatalf("FailureItems(%q): %v", repository, err)
	}
	if len(items) != want {
		t.Fatalf("FailureItems(%q) has %d items, want %d", repository, len(items), want)
	}
	return items
}

// ledgerProposal returns a proposal of a contract in repository at unix second at. Its one decision is answered, so the
// contract can be accepted.
func ledgerProposal(repository string, at int64) ContractVersion {
	return ContractVersion{
		Version: 1, Repository: repository, Title: "Synthetic ledger contract", Care: "serious",
		Body: `{"id":"synthetic-ledger-contract"}`,
		Decisions: []ContractDecision{{
			ID: "D1", Question: "Which store?", Options: []string{"sqlite", "postgres"}, Recommendation: "sqlite",
			Reason: "Already here", Row: "R1", Answer: "sqlite",
		}},
		Words: "Propose the synthetic ledger contract", Writer: ledgerWriter, At: at,
	}
}

// TestFailureLedgerRecordsAndJoins_KeyedByContractRepository checks that a failure is recorded under the repository of
// the epic's contract when the epic's own repository differs. The contract's repository is its newest version's, so a
// revision
// moves it. An epic with no contract is recorded under its own repository, and an epic that is not stored is ErrNoEpic.
func TestFailureLedgerRecordsAndJoins_KeyedByContractRepository(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const (
		contract     = "orrery-7b8c9d0/ledger-contract"
		revised      = "orrery-7b8c9d0/ledger-revised"
		contractRepo = "/work/contract-repo"
		revisedRepo  = "/work/revised-repo"
	)
	if err := s.ProposeContract(ctx, contract, ledgerProposal(contractRepo, 1_700_000_100)); err != nil {
		t.Fatalf("ProposeContract: %v", err)
	}
	if err := s.AcceptContract(ctx, contract, ContractChange{
		Words: "Accept the ledger contract", At: 1_700_000_110,
	}); err != nil {
		t.Fatalf("AcceptContract: %v", err)
	}
	if err := s.CreateContractEpic(ctx, EpicRow{
		ID: contract, Repository: ledgerRepo, Title: "synthetic epic", Phase: "accepted",
		Created: time.Unix(1_700_000_120, 0), Changed: time.Unix(1_700_000_120, 0),
	}, 1); err != nil {
		t.Fatalf("CreateContractEpic: %v", err)
	}
	recordLedger(t, s, contract, "gate:one", ledgerIdentity("TestContract", "boom"), 1_700_000_200)
	ledgerItems(t, s, ledgerRepo, 0)
	if items := ledgerItems(t, s, contractRepo, 1); items[0].Repository != contractRepo {
		t.Fatalf("item repository = %q, want %q", items[0].Repository, contractRepo)
	}
	if got, err := s.LedgerRepository(ctx, contract); err != nil || got != contractRepo {
		t.Fatalf("LedgerRepository(%s) = %q, %v, want %q", contract, got, err, contractRepo)
	}

	if err := s.ProposeContract(ctx, revised, ledgerProposal(contractRepo, 1_700_000_300)); err != nil {
		t.Fatalf("ProposeContract of the revised contract: %v", err)
	}
	revision := ledgerProposal(revisedRepo, 1_700_000_310)
	revision.Version = 2
	if err := s.ReviseContract(ctx, revised, revision); err != nil {
		t.Fatalf("ReviseContract: %v", err)
	}
	if got, err := s.LedgerRepository(ctx, revised); err != nil || got != revisedRepo {
		t.Fatalf("LedgerRepository of a revised contract = %q, %v, want %q", got, err, revisedRepo)
	}

	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	if got, err := s.LedgerRepository(ctx, ledgerEpicA); err != nil || got != ledgerRepo {
		t.Fatalf("LedgerRepository of an epic with no contract = %q, %v, want %q", got, err, ledgerRepo)
	}
	recordLedger(t, s, ledgerEpicA, "gate:two", ledgerIdentity("TestNoContract", "plain"), 1_700_000_400)
	ledgerItems(t, s, ledgerRepo, 1)

	const missing = "orrery-7b8c9d0/ledger-missing"
	if _, err := s.LedgerRepository(ctx, missing); !errors.Is(err, ErrNoEpic) {
		t.Fatalf("LedgerRepository of an unknown epic = %v, want ErrNoEpic", err)
	}
	if err := s.RecordFailure(ctx, FailureRecord{
		Epic: missing, Source: "gate:three", Identity: ledgerIdentity("TestMissing", "lost"),
	}, time.Unix(1_700_000_500, 0)); !errors.Is(err, ErrNoEpic) {
		t.Fatalf("RecordFailure of an unknown epic = %v, want ErrNoEpic", err)
	}
}

// TestFailureLedgerRecordsAndJoins_JoinsNamedOpenItem checks that an occurrence whose Item names an open item of the
// epic's
// repository joins that item whatever its identity, and is not made an item of its own.
func TestFailureLedgerRecordsAndJoins_JoinsNamedOpenItem(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	recordLedger(t, s, ledgerEpicA, "gate:one", ledgerIdentity("TestNamed", "first"), 1_700_000_100)
	item := ledgerItems(t, s, ledgerRepo, 1)[0]

	named := FailureRecord{
		Epic: ledgerEpicA, Source: "gate:two", Commit: ledgerCommit, Ruling: FailureRulingUpkeep, KeyLines: "named",
		Item: item.ID, Identity: ledgerIdentity("TestOther", "second"),
	}
	if err := s.RecordFailure(ctx, named, time.Unix(1_700_000_200, 0)); err != nil {
		t.Fatalf("RecordFailure naming the item: %v", err)
	}
	joined := ledgerItems(t, s, ledgerRepo, 1)[0]
	if joined.ID != item.ID || joined.Occurrences != 2 {
		t.Fatalf(
			"named record joined item %d with %d occurrences, want item %d with 2",
			joined.ID,
			joined.Occurrences,
			item.ID,
		)
	}
	if joined.Identity.Test != "TestNamed" {
		t.Errorf("item test after the named join = %q, want the item's own TestNamed", joined.Identity.Test)
	}
	_, occurrences, err := s.FailureItemOccurrences(ctx, item.ID)
	if err != nil {
		t.Fatalf("FailureItemOccurrences: %v", err)
	}
	if len(occurrences) != 2 || occurrences[1].Source != "gate:two" || occurrences[1].Ruling != FailureRulingUpkeep ||
		occurrences[1].KeyLines != "named" {
		t.Fatalf("occurrences after the named join = %+v, want the named occurrence second", occurrences)
	}
}

// TestFailureLedgerRecordsAndJoins_JoinsBySubjectAndKindAcrossEpics checks that records of the same package, test,
// file,
// sign and kind join one item across the epics of a repository, that another kind is another item, and that the same
// subject in another repository is that repository's own item.
func TestFailureLedgerRecordsAndJoins_JoinsBySubjectAndKindAcrossEpics(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	createLedgerEpic(t, s, ledgerEpicB, ledgerRepo)
	createLedgerEpic(t, s, ledgerEpicC, ledgerOtherRepo)
	identity := ledgerIdentity("TestShared", "shared failure")

	recordLedger(t, s, ledgerEpicA, "gate:a", identity, 1_700_000_100)
	recordLedger(t, s, ledgerEpicB, "gate:b", identity, 1_700_000_200)
	joined := ledgerItems(t, s, ledgerRepo, 1)[0]
	if joined.Occurrences != 2 || joined.Newest.Epic != ledgerEpicB {
		t.Fatalf("item joined across epics has %d occurrences, newest by %q; want 2, by %q",
			joined.Occurrences, joined.Newest.Epic, ledgerEpicB)
	}

	other := identity
	other.Kind = FailureKindPanic
	recordLedger(t, s, ledgerEpicA, "gate:c", other, 1_700_000_300)
	ledgerItems(t, s, ledgerRepo, 2)

	recordLedger(t, s, ledgerEpicC, "gate:d", identity, 1_700_000_400)
	ledgerItems(t, s, ledgerOtherRepo, 1)
	ledgerItems(t, s, "", 3)
}

// TestFailureLedgerRecordsAndJoins_DescriptionNeverCompared checks that a record whose description differs still joins
// the
// item its identity names. The item keeps the description of its latest occurrence, and each occurrence keeps its own.
func TestFailureLedgerRecordsAndJoins_DescriptionNeverCompared(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	createLedgerEpic(t, s, ledgerEpicB, ledgerRepo)
	recordLedger(t, s, ledgerEpicA, "gate:a", ledgerIdentity("TestWording", "the first wording"), 1_700_000_100)
	recordLedger(t, s, ledgerEpicB, "gate:b", ledgerIdentity("TestWording", "the reworded failure"), 1_700_000_200)

	item := ledgerItems(t, s, ledgerRepo, 1)[0]
	if item.Occurrences != 2 {
		t.Fatalf("item has %d occurrences, want 2", item.Occurrences)
	}
	if item.Identity.Description != "the reworded failure" {
		t.Errorf("item description = %q, want the latest occurrence's", item.Identity.Description)
	}
	_, occurrences, err := s.FailureItemOccurrences(ctx, item.ID)
	if err != nil {
		t.Fatalf("FailureItemOccurrences: %v", err)
	}
	if occurrences[0].Description != "the first wording" || occurrences[1].Description != "the reworded failure" {
		t.Errorf("occurrence descriptions = %q and %q, want each as reported",
			occurrences[0].Description, occurrences[1].Description)
	}
}

// TestFailureLedgerRecordsAndJoins_ClosedItemReopens checks that a record of a closed item's identity reopens the item
// with
// the occurrence, clearing the words of the close, and that the item is open again.
func TestFailureLedgerRecordsAndJoins_ClosedItemReopens(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	createLedgerEpic(t, s, ledgerEpicB, ledgerRepo)
	identity := ledgerIdentity("TestClosed", "closed failure")
	recordLedger(t, s, ledgerEpicA, "gate:a", identity, 1_700_000_100)
	item := ledgerItems(t, s, ledgerRepo, 1)[0]
	if err := s.SetFailure(
		ctx,
		item.ID,
		FailureStateChange{State: FailureClosed, Words: "fixed in the tip"},
		time.Unix(1_700_000_150, 0),
	); err != nil {
		t.Fatalf("SetFailure to closed: %v", err)
	}

	recordLedger(t, s, ledgerEpicB, "gate:b", identity, 1_700_000_200)
	reopened := ledgerItems(t, s, ledgerRepo, 1)[0]
	if reopened.ID != item.ID || reopened.State != FailureOpen || reopened.Words != "" {
		t.Fatalf("item after the reopen = id %d, state %q, words %q; want id %d, open, no words",
			reopened.ID, reopened.State, reopened.Words, item.ID)
	}
	if !reopened.Changed.Equal(time.Unix(1_700_000_200, 0)) || reopened.Occurrences != 2 {
		t.Errorf("item after the reopen changed %v with %d occurrences, want 200 with 2",
			reopened.Changed, reopened.Occurrences)
	}
	open, err := s.FailureItems(ctx, FailureFilter{Repository: ledgerRepo, Open: true})
	if err != nil {
		t.Fatalf("open FailureItems: %v", err)
	}
	if len(open) != 1 || open[0].ID != item.ID {
		t.Fatalf("open FailureItems after the reopen = %+v, want the reopened item", open)
	}
}

// TestFailureLedgerRecordsAndJoins_SetAsideStaysSetAside checks that a record of a set aside or fixing item's identity
// gains the occurrence and keeps the item's state and words.
func TestFailureLedgerRecordsAndJoins_SetAsideStaysSetAside(t *testing.T) {
	t.Parallel()
	for _, state := range []string{FailureSetAside, FailureFixing} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := openEpicStore(t)
			createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
			createLedgerEpic(t, s, ledgerEpicB, ledgerRepo)
			identity := ledgerIdentity("TestHeld", "held failure")
			recordLedger(t, s, ledgerEpicA, "gate:a", identity, 1_700_000_100)
			item := ledgerItems(t, s, ledgerRepo, 1)[0]
			change := FailureStateChange{State: state, Words: "held for the owner"}
			if state == FailureFixing {
				change.Epic = ledgerEpicB
			}
			if err := s.SetFailure(ctx, item.ID, change, time.Unix(1_700_000_150, 0)); err != nil {
				t.Fatalf("SetFailure to %s: %v", state, err)
			}

			recordLedger(t, s, ledgerEpicB, "gate:b", identity, 1_700_000_200)
			held := ledgerItems(t, s, ledgerRepo, 1)[0]
			if held.State != state || held.Words != "held for the owner" || held.Occurrences != 2 {
				t.Fatalf("item after the record = state %q, words %q, %d occurrences; want %q, the owner's words, 2",
					held.State, held.Words, held.Occurrences, state)
			}
			open, err := s.FailureItems(ctx, FailureFilter{Repository: ledgerRepo, Open: true})
			if err != nil {
				t.Fatalf("open FailureItems: %v", err)
			}
			if len(open) != 0 {
				t.Fatalf("open FailureItems = %+v, want none while the item is %s", open, state)
			}
		})
	}
}

// TestFailureLedgerRecordsAndJoins_OncePerSource checks that a source reporting an item again writes nothing, not its
// occurrence, its description nor the item's change time, and that another source's report is recorded.
func TestFailureLedgerRecordsAndJoins_OncePerSource(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	identity := ledgerIdentity("TestOnce", "first wording")
	recordLedger(t, s, ledgerEpicA, "gate:step", identity, 1_700_000_100)
	item := ledgerItems(t, s, ledgerRepo, 1)[0]

	recordLedger(t, s, ledgerEpicA, "gate:step", ledgerIdentity("TestOnce", "later wording"), 1_700_000_200)
	again, occurrences, err := s.FailureItemOccurrences(ctx, item.ID)
	if err != nil {
		t.Fatalf("FailureItemOccurrences: %v", err)
	}
	if len(occurrences) != 1 || !occurrences[0].Created.Equal(time.Unix(1_700_000_100, 0)) ||
		occurrences[0].Description != "first wording" {
		t.Fatalf("occurrences after the repeat = %+v, want the first only", occurrences)
	}
	if again.Identity.Description != "first wording" || !again.Changed.Equal(time.Unix(1_700_000_100, 0)) {
		t.Errorf("item after the repeat has description %q, changed %v; want the first wording and 100",
			again.Identity.Description, again.Changed)
	}

	recordLedger(t, s, ledgerEpicA, "gate:other", identity, 1_700_000_300)
	if _, occurrences, err = s.FailureItemOccurrences(ctx, item.ID); err != nil {
		t.Fatalf("FailureItemOccurrences: %v", err)
	}
	if len(occurrences) != 2 {
		t.Fatalf("occurrences after another source = %d, want 2", len(occurrences))
	}
}

// TestFailureLedgerRecordsAndJoins_WritesMoveNoEpicRevision checks that the ledger's writes, a record that creates an
// item,
// a state change and a record that reopens the item, move no epic's revision.
func TestFailureLedgerRecordsAndJoins_WritesMoveNoEpicRevision(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	before := epicRevision(t, s, ledgerEpicA)
	if before != createdRevision {
		t.Fatalf("revision of %s after its create = %d, want %d", ledgerEpicA, before, createdRevision)
	}

	identity := ledgerIdentity("TestRevision", "revision failure")
	recordLedger(t, s, ledgerEpicA, "gate:one", identity, 1_700_000_100)
	item := ledgerItems(t, s, ledgerRepo, 1)[0]
	change := FailureStateChange{State: FailureClosed, Words: "fixed"}
	if err := s.SetFailure(ctx, item.ID, change, time.Unix(1_700_000_150, 0)); err != nil {
		t.Fatalf("SetFailure: %v", err)
	}
	recordLedger(t, s, ledgerEpicA, "gate:two", identity, 1_700_000_200)
	if got := epicRevision(t, s, ledgerEpicA); got != before {
		t.Fatalf("revision of %s after the ledger writes = %d, want %d unmoved", ledgerEpicA, got, before)
	}
}

// TestFailureLedgerRecordsAndJoins_RepositoryWithNoEpic checks that a record naming no epic is recorded under its
// Repository with no epic, and joins the open item of its identity whichever epic's record made it. A record that names
// an epic is recorded under the epic's repository whatever its Repository says, and a record that names neither is
// refused with ErrFailureRecordUnnamed and writes nothing.
func TestFailureLedgerRecordsAndJoins_RepositoryWithNoEpic(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	identity := ledgerIdentity("TestNoEpic", "upkeep of a read-only step")
	if err := s.RecordFailure(ctx, FailureRecord{
		Repository: ledgerRepo, Source: "step:read", Commit: ledgerCommit, Ruling: FailureRulingUpkeep,
		KeyLines: "no-epic key lines", Identity: identity,
	}, time.Unix(1_700_000_100, 0)); err != nil {
		t.Fatalf("RecordFailure with no epic: %v", err)
	}
	item := ledgerItems(t, s, ledgerRepo, 1)[0]
	_, occurrences, err := s.FailureItemOccurrences(ctx, item.ID)
	if err != nil {
		t.Fatalf("FailureItemOccurrences: %v", err)
	}
	if len(occurrences) != 1 || occurrences[0].Epic != "" || occurrences[0].Source != "step:read" {
		t.Fatalf("occurrences of a record with no epic = %+v, want one with no epic from step:read", occurrences)
	}

	recordLedger(t, s, ledgerEpicA, "gate:epic", identity, 1_700_000_200)
	joined := ledgerItems(t, s, ledgerRepo, 1)[0]
	if joined.ID != item.ID || joined.Occurrences != 2 {
		t.Fatalf("record of an epic joined item %d with %d occurrences, want item %d with 2",
			joined.ID, joined.Occurrences, item.ID)
	}

	if err = s.RecordFailure(ctx, FailureRecord{
		Epic: ledgerEpicA, Repository: ledgerOtherRepo, Source: "gate:named", Commit: ledgerCommit,
		Ruling: FailureRulingBase, KeyLines: "named", Identity: ledgerIdentity("TestEpicWins", "epic wins"),
	}, time.Unix(1_700_000_300, 0)); err != nil {
		t.Fatalf("RecordFailure naming an epic and a repository: %v", err)
	}
	ledgerItems(t, s, ledgerRepo, 2)
	ledgerItems(t, s, ledgerOtherRepo, 0)

	if err = s.RecordFailure(ctx, FailureRecord{
		Source: "nobody", Identity: ledgerIdentity("TestNeither", "lost"),
	}, time.Unix(1_700_000_400, 0)); !errors.Is(err, ErrFailureRecordUnnamed) {
		t.Fatalf("RecordFailure naming neither = %v, want ErrFailureRecordUnnamed", err)
	}
	ledgerItems(t, s, "", 2)
}

// TestFailureLedgerReads_ItemsAndOccurrences checks the ledger's reads: the items of a repository and of every
// repository in most recently changed order, with their occurrence counts and newest occurrences, the open items, an
// item's occurrences
// oldest first, and the refusals of an unknown item and an unknown state.
func TestFailureLedgerReads_ItemsAndOccurrences(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	createLedgerEpic(t, s, ledgerEpicB, ledgerRepo)
	createLedgerEpic(t, s, ledgerEpicC, ledgerOtherRepo)

	identityX := ledgerIdentity("TestReadX", "x first")
	recordLedger(t, s, ledgerEpicA, "gate:x-one", identityX, 100)
	identityX.Description = "x second"
	recordLedger(t, s, ledgerEpicB, "gate:x-two", identityX, 200)
	recordLedger(t, s, ledgerEpicA, "gate:y", ledgerIdentity("TestReadY", "y"), 150)
	recordLedger(t, s, ledgerEpicC, "gate:z", ledgerIdentity("TestReadZ", "z"), 300)

	every := ledgerItems(t, s, "", 3)
	for i, want := range []string{"TestReadZ", "TestReadX", "TestReadY"} {
		if got := every[i].Identity.Test; got != want {
			t.Fatalf("FailureItems(\"\")[%d] is %s, want %s", i, got, want)
		}
	}

	items := ledgerItems(t, s, ledgerRepo, 2)
	x, y := items[0], items[1]
	if x.Identity.Test != "TestReadX" || x.Occurrences != 2 || x.Newest.Source != "gate:x-two" ||
		!x.Newest.Created.Equal(time.Unix(200, 0)) || !x.Created.Equal(time.Unix(100, 0)) ||
		!x.Changed.Equal(time.Unix(200, 0)) {
		t.Fatalf("item X = %+v, want two occurrences, newest gate:x-two at 200, created 100, changed 200", x)
	}
	if y.Identity.Test != "TestReadY" || y.Occurrences != 1 || y.Newest.Source != "gate:y" {
		t.Fatalf("item Y = %+v, want one occurrence from gate:y", y)
	}

	change := FailureStateChange{State: FailureClosed, Words: "fixed"}
	if err := s.SetFailure(ctx, y.ID, change, time.Unix(400, 0)); err != nil {
		t.Fatalf("SetFailure: %v", err)
	}
	open, err := s.FailureItems(ctx, FailureFilter{Repository: ledgerRepo, Open: true})
	if err != nil {
		t.Fatalf("open FailureItems: %v", err)
	}
	if len(open) != 1 || open[0].ID != x.ID {
		t.Fatalf("open FailureItems = %+v, want only item X", open)
	}

	item, occurrences, err := s.FailureItemOccurrences(ctx, x.ID)
	if err != nil {
		t.Fatalf("FailureItemOccurrences: %v", err)
	}
	if item.Occurrences != 2 || item.Identity.Description != "x second" {
		t.Errorf("FailureItemOccurrences item = %d occurrences, description %q; want 2, x second",
			item.Occurrences, item.Identity.Description)
	}
	want := []FailureOccurrence{
		{
			Item: x.ID, Epic: ledgerEpicA, Source: "gate:x-one", Commit: ledgerCommit, Ruling: FailureRulingBase,
			KeyLines: "key lines of gate:x-one", Description: "x first", Created: time.Unix(100, 0),
		},
		{
			Item: x.ID, Epic: ledgerEpicB, Source: "gate:x-two", Commit: ledgerCommit, Ruling: FailureRulingBase,
			KeyLines: "key lines of gate:x-two", Description: "x second", Created: time.Unix(200, 0),
		},
	}
	for i := range occurrences {
		if occurrences[i].ID == 0 {
			t.Fatalf("occurrence %d has no id", i)
		}
		occurrences[i].ID = 0
	}
	if !reflect.DeepEqual(occurrences, want) {
		t.Fatalf("occurrences of item X = %+v, want %+v", occurrences, want)
	}

	if _, _, err = s.FailureItemOccurrences(ctx, 999_999); !errors.Is(err, ErrFailureItemNotFound) {
		t.Fatalf("FailureItemOccurrences of an unknown item = %v, want ErrFailureItemNotFound", err)
	}
	if err = s.SetFailure(ctx, 999_999, FailureStateChange{State: FailureOpen}, time.Unix(500, 0)); !errors.Is(
		err, ErrFailureItemNotFound,
	) {
		t.Fatalf("SetFailure of an unknown item = %v, want ErrFailureItemNotFound", err)
	}
	bogus := FailureStateChange{State: "bogus"}
	if err = s.SetFailure(ctx, x.ID, bogus, time.Unix(500, 0)); !errors.Is(err, ErrFailureStateUnknown) {
		t.Fatalf("SetFailure to an unknown state = %v, want ErrFailureStateUnknown", err)
	}
	if got, _, err := s.FailureItemOccurrences(ctx, y.ID); err != nil || got.State != FailureClosed {
		t.Fatalf("item Y after the refusals = %+v, %v, want still closed", got, err)
	}
	if got, _, err := s.FailureItemOccurrences(ctx, x.ID); err != nil || got.State != FailureOpen {
		t.Fatalf("item X after the refused state = %+v, %v, want still open", got, err)
	}
}

// TestFailureLedgerReads_MigrationCreatesAndDropsTables checks that migration 00188_failure_ledger.sql creates the
// ledger's
// two tables and that its Down drops them, and that a second Up creates them again.
func TestFailureLedgerReads_MigrationCreatesAndDropsTables(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, provider := storeAtVersion(t, 187)
	tables := func() []string {
		return schemaNames(t, s, `SELECT name FROM sqlite_master WHERE type = 'table'
			AND name IN ('failure_items', 'failure_occurrences') ORDER BY name`)
	}
	want := []string{"failure_items", "failure_occurrences"}
	if got := tables(); len(got) != 0 {
		t.Fatalf("ledger tables at version 187 = %v, want none", got)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("Up from version 187: %v", err)
	}
	if got := tables(); !slices.Equal(got, want) {
		t.Fatalf("ledger tables after Up = %v, want %v", got, want)
	}
	if _, err := provider.DownTo(ctx, 187); err != nil {
		t.Fatalf("Down of 00188: %v", err)
	}
	if got := tables(); len(got) != 0 {
		t.Fatalf("ledger tables after Down = %v, want none", got)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("Up of 00188 again: %v", err)
	}
	if got := tables(); !slices.Equal(got, want) {
		t.Fatalf("ledger tables after the second Up = %v, want %v", got, want)
	}
}

// ledgerDesign is the design the store tests delegate failure decisions under, and ledgerMissingEpic an epic no test
// creates.
const (
	ledgerDesign      = "orrery-8c9d0e1/ledger-design"
	ledgerMissingEpic = "orrery-8c9d0e1/ledger-missing"
)

// delegateLedger stores a delegation of ledgerDesign with message, and returns its seq.
func delegateLedger(t *testing.T, s *Store, message string) int64 {
	t.Helper()
	delegation, err := s.Delegate(context.Background(), DesignDelegation{
		Design: ledgerDesign, Kinds: []string{DecisionDisposition}, Message: message, Session: ledgerWriter,
		At: 1_700_000_100,
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	return delegation.Seq
}

// setLedgerState moves item to change at unix second at, and fails the test unless the store stores the move.
func setLedgerState(t *testing.T, s *Store, item int64, change FailureStateChange, at int64) {
	t.Helper()
	if err := s.SetFailure(context.Background(), item, change, time.Unix(at, 0)); err != nil {
		t.Fatalf("SetFailure to %s: %v", change.State, err)
	}
}

// TestSetFailureState_OpenWithMaker checks that a move to open with words and an owner_serve maker stores the words,
// the maker and the change time, and that FailureItems reads them back.
func TestSetFailureState_OpenWithMaker(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	recordLedger(t, s, ledgerEpicA, "gate:one", ledgerIdentity("TestOpen", "open failure"), 1_700_000_100)
	item := ledgerItems(t, s, ledgerRepo, 1)[0]
	setLedgerState(t, s, item.ID, FailureStateChange{State: FailureClosed, Words: "fixed in the tip"}, 1_700_000_150)

	setLedgerState(t, s, item.ID, FailureStateChange{
		State: FailureOpen, Words: "reopened by serve", Maker: FailureMaker{Kind: StageMakerOwnerServe},
	}, 1_700_000_200)
	got := ledgerItems(t, s, ledgerRepo, 1)[0]
	if got.State != FailureOpen || got.Words != "reopened by serve" || !got.Changed.Equal(time.Unix(1_700_000_200, 0)) {
		t.Fatalf("item after the move to open is %q with words %q changed %v, want open, the words and 200",
			got.State, got.Words, got.Changed)
	}
	if want := (FailureMaker{Kind: StageMakerOwnerServe}); got.Maker != want {
		t.Errorf("maker after the move to open = %+v, want %+v", got.Maker, want)
	}
}

// TestSetFailureState_FixingNamesEpic checks that a move to fixing with a conversation maker stores the epic that fixes
// the item as its fixing epic, and the maker's reason and session.
func TestSetFailureState_FixingNamesEpic(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	createLedgerEpic(t, s, ledgerEpicB, ledgerRepo)
	recordLedger(t, s, ledgerEpicA, "gate:one", ledgerIdentity("TestFixing", "fixing failure"), 1_700_000_100)
	item := ledgerItems(t, s, ledgerRepo, 1)[0]

	maker := FailureMaker{Kind: StageMakerConversation, Reason: "The owner asked for the fix.", Session: ledgerWriter}
	setLedgerState(t, s, item.ID, FailureStateChange{
		State: FailureFixing, Words: "fixing in the tip", Epic: ledgerEpicB, Maker: maker,
	}, 1_700_000_200)
	got := ledgerItems(t, s, ledgerRepo, 1)[0]
	if got.State != FailureFixing || got.Words != "fixing in the tip" || got.FixingEpic != ledgerEpicB {
		t.Fatalf("item after the move to fixing is %q with words %q fixing %q, want fixing, the words and %s",
			got.State, got.Words, got.FixingEpic, ledgerEpicB)
	}
	if got.Maker != maker {
		t.Errorf("maker after the move to fixing = %+v, want %+v", got.Maker, maker)
	}
}

// TestSetFailureState_ClosedWithMaker checks that a move to closed with an owner_conversation maker stores the owner's
// quoted words as the maker's quote, and names no fixing epic.
func TestSetFailureState_ClosedWithMaker(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	recordLedger(t, s, ledgerEpicA, "gate:one", ledgerIdentity("TestClosed", "closed failure"), 1_700_000_100)
	item := ledgerItems(t, s, ledgerRepo, 1)[0]

	maker := FailureMaker{Kind: StageMakerOwnerConversation, Quote: "close it, it is fixed", Session: ledgerWriter}
	setLedgerState(t, s, item.ID, FailureStateChange{
		State: FailureClosed, Words: "closed by the owner", Maker: maker,
	}, 1_700_000_200)
	got := ledgerItems(t, s, ledgerRepo, 1)[0]
	if got.State != FailureClosed || got.Words != "closed by the owner" || got.FixingEpic != "" {
		t.Fatalf("item after the move to closed is %q with words %q fixing %q, want closed, the words and no epic",
			got.State, got.Words, got.FixingEpic)
	}
	if got.Maker != maker {
		t.Errorf("maker after the move to closed = %+v, want %+v", got.Maker, maker)
	}
}

// TestSetFailureState_SetAsideWithDelegation checks that a conversation naming a design and a delegation sets an item
// aside, and that the item reads back with the maker's design and delegation and the delegation's words, from
// FailureItems and FailureItemOccurrences alike.
func TestSetFailureState_SetAsideWithDelegation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	recordLedger(t, s, ledgerEpicA, "gate:one", ledgerIdentity("TestSetAside", "set aside failure"), 1_700_000_100)
	item := ledgerItems(t, s, ledgerRepo, 1)[0]

	const message = "Set aside the failures the gate keeps reporting."
	seq := delegateLedger(t, s, message)
	maker := FailureMaker{
		Kind: StageMakerConversation, Reason: "The gate reports it on every run.", Session: ledgerWriter,
		Design: ledgerDesign, Delegation: seq,
	}
	setLedgerState(t, s, item.ID, FailureStateChange{
		State: FailureSetAside, Words: "set aside for the owner", Maker: maker,
	}, 1_700_000_200)

	want := maker
	want.DelegationWords = message
	got := ledgerItems(t, s, ledgerRepo, 1)[0]
	if got.State != FailureSetAside || got.Words != "set aside for the owner" {
		t.Fatalf(
			"item after the move to set_aside is %q with words %q, want set_aside and the words",
			got.State,
			got.Words,
		)
	}
	if got.Maker != want {
		t.Errorf("maker after the move to set_aside = %+v, want %+v", got.Maker, want)
	}
	read, _, err := s.FailureItemOccurrences(ctx, item.ID)
	if err != nil {
		t.Fatalf("FailureItemOccurrences: %v", err)
	}
	if read.Maker != want {
		t.Errorf("maker read by FailureItemOccurrences = %+v, want %+v", read.Maker, want)
	}
}

// TestSetFailureState_KeepsFixingEpic checks that a move to a state other than fixing names no epic and keeps the
// fixing epic the item had, while the words and the maker are the move's own.
func TestSetFailureState_KeepsFixingEpic(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	createLedgerEpic(t, s, ledgerEpicB, ledgerRepo)
	recordLedger(t, s, ledgerEpicA, "gate:one", ledgerIdentity("TestKept", "kept failure"), 1_700_000_100)
	item := ledgerItems(t, s, ledgerRepo, 1)[0]
	setLedgerState(t, s, item.ID, FailureStateChange{
		State: FailureFixing, Words: "fixing", Epic: ledgerEpicB,
	}, 1_700_000_150)

	maker := FailureMaker{Kind: StageMakerOwnerServe}
	setLedgerState(t, s, item.ID, FailureStateChange{
		State: FailureClosed, Words: "fixed by the epic", Maker: maker,
	}, 1_700_000_200)
	got := ledgerItems(t, s, ledgerRepo, 1)[0]
	if got.State != FailureClosed || got.Words != "fixed by the epic" || got.FixingEpic != ledgerEpicB {
		t.Fatalf("item after the move to closed is %q with words %q fixing %q, want closed, its words and %s",
			got.State, got.Words, got.FixingEpic, ledgerEpicB)
	}
	if got.Maker != maker {
		t.Errorf("maker after the move to closed = %+v, want %+v", got.Maker, maker)
	}
}

// TestSetFailureState_RefusesEpicThatDoesNotFit checks that a fixing move that names no epic, a move to another state
// that names one, and a fixing move to an epic no one holds are refused, and that each leaves the item as it was.
func TestSetFailureState_RefusesEpicThatDoesNotFit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	recordLedger(t, s, ledgerEpicA, "gate:one", ledgerIdentity("TestEpic", "epic failure"), 1_700_000_100)
	item := ledgerItems(t, s, ledgerRepo, 1)[0]

	refusals := []struct {
		name   string
		change FailureStateChange
		want   error
	}{
		{"fixing with no epic", FailureStateChange{State: FailureFixing, Words: "fixing"}, ErrFailureEpicState},
		{
			"closed with an epic", FailureStateChange{State: FailureClosed, Words: "fixed", Epic: ledgerEpicA},
			ErrFailureEpicState,
		},
		{
			"fixing an epic no one holds",
			FailureStateChange{State: FailureFixing, Words: "fixing", Epic: ledgerMissingEpic},
			ErrNoEpic,
		},
	}
	for _, refusal := range refusals {
		if err := s.SetFailure(
			ctx,
			item.ID,
			refusal.change,
			time.Unix(1_700_000_150, 0),
		); !errors.Is(
			err,
			refusal.want,
		) {
			t.Errorf("SetFailure of %s = %v, want %v", refusal.name, err, refusal.want)
		}
	}
	got := ledgerItems(t, s, ledgerRepo, 1)[0]
	if got.State != FailureOpen || got.Words != "" || got.FixingEpic != "" || got.Maker != (FailureMaker{}) ||
		!got.Changed.Equal(time.Unix(1_700_000_100, 0)) {
		t.Fatalf("item after the refusals is %+v, want open and as recorded", got)
	}
}

// TestSetFailureState_RefusesUnheldDelegation checks that a maker naming a design and delegation that
// design_delegations does not hold is refused with ErrFailureDelegationNotFound, as is a delegation named with no
// design and a design named with no delegation, and that each refusal moves nothing.
func TestSetFailureState_RefusesUnheldDelegation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	recordLedger(t, s, ledgerEpicA, "gate:one", ledgerIdentity("TestUnheld", "unheld failure"), 1_700_000_100)
	item := ledgerItems(t, s, ledgerRepo, 1)[0]
	seq := delegateLedger(t, s, "Decide what the conversation sees fit.")

	const other = "orrery-8c9d0e1/other-design"
	makers := []FailureMaker{
		{Kind: StageMakerConversation, Reason: "r", Session: ledgerWriter, Design: ledgerDesign, Delegation: seq + 1},
		{Kind: StageMakerConversation, Reason: "r", Session: ledgerWriter, Design: ledgerDesign},
		{Kind: StageMakerConversation, Reason: "r", Session: ledgerWriter, Delegation: seq},
		{Kind: StageMakerConversation, Reason: "r", Session: ledgerWriter, Design: other, Delegation: seq},
	}
	for i, maker := range makers {
		change := FailureStateChange{State: FailureSetAside, Words: "set aside", Maker: maker}
		err := s.SetFailure(ctx, item.ID, change, time.Unix(1_700_000_150, 0))
		if !errors.Is(err, ErrFailureDelegationNotFound) {
			t.Errorf("SetFailure with maker %d (%+v) = %v, want ErrFailureDelegationNotFound", i, maker, err)
		}
	}
	got := ledgerItems(t, s, ledgerRepo, 1)[0]
	if got.State != FailureOpen || got.Maker != (FailureMaker{}) {
		t.Fatalf("item after the refused makers is %q with maker %+v, want open with none", got.State, got.Maker)
	}
}
