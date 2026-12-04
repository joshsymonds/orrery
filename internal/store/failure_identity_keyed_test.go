package store

import (
	"context"
	"testing"
	"time"
)

// This file checks how a failure's identity keys its ledger item: a package is keyed by its directory under the Go
// module path of the repository the recorder ran in, so its import path and its relative directory are one item, and
// a package or file form that differs in any other way still splits. The records are invented, and their times are
// unix seconds the test gives the store, so no test reads a clock.

// keyedModule is the Go module path the records of this file are recorded under.
const keyedModule = "example.com/keyed"

// keyedIdentity returns the identity of a failure in package pkg and file file, of kind kind.
func keyedIdentity(pkg, file, kind string) FailureIdentity {
	return FailureIdentity{
		Package: pkg, Test: "TestKeyed", File: file, Sign: "sign-a", Kind: kind, Description: "keyed failure",
	}
}

// keyedRecord returns an occurrence of identity under ledgerEpicA, reported from source, by a recorder whose Go module
// path is module.
func keyedRecord(source, module string, identity FailureIdentity) FailureRecord {
	return FailureRecord{
		Epic: ledgerEpicA, Source: source, Commit: ledgerCommit, Ruling: FailureRulingBase,
		KeyLines: "key lines of " + source, Module: module, Identity: identity,
	}
}

// recordKeyed records rec at unix second at, failing the test unless the write succeeds.
func recordKeyed(t *testing.T, s *Store, rec FailureRecord, at int64) {
	t.Helper()
	if err := s.RecordFailure(context.Background(), rec, time.Unix(at, 0)); err != nil {
		t.Fatalf("RecordFailure from %s: %v", rec.Source, err)
	}
}

// TestFailureIdentityKeyed_ImportPathAndRelativeDirectoryJoin checks that a package given by its import path, by its
// repository-relative directory, or with a leading "./" and a trailing "/", is one item when the module path is set,
// and that the module's root package is the item keyed ".".
func TestFailureIdentityKeyed_ImportPathAndRelativeDirectoryJoin(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	const file = "internal/pkg/keyed_test.go"
	recordKeyed(t, s, keyedRecord("gate:import", keyedModule,
		keyedIdentity(keyedModule+"/internal/pkg", file, FailureKindAssertion)), 1_700_000_100)
	recordKeyed(t, s, keyedRecord("gate:relative", keyedModule,
		keyedIdentity("internal/pkg", file, FailureKindAssertion)), 1_700_000_200)
	recordKeyed(t, s, keyedRecord("gate:dot", keyedModule,
		keyedIdentity("./internal/pkg/", file, FailureKindAssertion)), 1_700_000_300)
	recordKeyed(t, s, keyedRecord("gate:root", keyedModule,
		keyedIdentity(keyedModule, "keyed_test.go", FailureKindAssertion)), 1_700_000_400)
	recordKeyed(t, s, keyedRecord("gate:root-dot", keyedModule,
		keyedIdentity("./", "keyed_test.go", FailureKindAssertion)), 1_700_000_500)

	items := ledgerItems(t, s, ledgerRepo, 2)
	byPackage := map[string]FailureItem{}
	for _, item := range items {
		byPackage[item.Identity.Package] = item
	}
	pkg, ok := byPackage["internal/pkg"]
	if !ok {
		t.Fatalf("items keyed %v, want one keyed internal/pkg", items)
	}
	if pkg.Occurrences != 3 {
		t.Errorf("internal/pkg item has %d occurrences, want the import, relative and dotted records", pkg.Occurrences)
	}
	root, ok := byPackage["."]
	if !ok {
		t.Fatalf("items keyed %v, want one keyed . for the module root", items)
	}
	if root.Occurrences != 2 {
		t.Errorf("root item has %d occurrences, want the import path and the dotted record", root.Occurrences)
	}
}

// TestFailureIdentityKeyed_ItemStoredUnderImportPathJoins checks that a failure whose package is the relative directory
// of an item recorded before packages were keyed by directory, stored under the import path, joins that item, rather
// than making a second one.
func TestFailureIdentityKeyed_ItemStoredUnderImportPathJoins(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	const file = "internal/pkg/keyed_test.go"
	recordKeyed(t, s, keyedRecord("gate:before", "",
		keyedIdentity(keyedModule+"/internal/pkg", file, FailureKindAssertion)), 1_700_000_100)

	recordKeyed(t, s, keyedRecord("gate:after", keyedModule,
		keyedIdentity("internal/pkg", file, FailureKindAssertion)), 1_700_000_200)

	items := ledgerItems(t, s, ledgerRepo, 1)
	if items[0].Occurrences != 2 {
		t.Errorf("item has %d occurrences, want the record stored before and the one after", items[0].Occurrences)
	}
}

// TestFailureIdentityKeyed_DifferentFileOrKindSplits checks that a failure whose file form or kind differs from an
// item's, with no item named, is another item, even when its package is the same.
func TestFailureIdentityKeyed_DifferentFileOrKindSplits(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	pkg := keyedModule + "/internal/pkg"
	recordKeyed(t, s, keyedRecord("gate:plain", keyedModule,
		keyedIdentity(pkg, "internal/pkg/keyed_test.go", FailureKindAssertion)), 1_700_000_100)
	recordKeyed(t, s, keyedRecord("gate:file-form", keyedModule,
		keyedIdentity(pkg, "./internal/pkg/keyed_test.go", FailureKindAssertion)), 1_700_000_200)
	recordKeyed(t, s, keyedRecord("gate:kind", keyedModule,
		keyedIdentity(pkg, "internal/pkg/keyed_test.go", FailureKindHang)), 1_700_000_300)

	items := ledgerItems(t, s, ledgerRepo, 3)
	for _, item := range items {
		if item.Occurrences != 1 {
			t.Errorf("item %d has %d occurrences, want each differing record its own item", item.ID, item.Occurrences)
		}
	}
}
