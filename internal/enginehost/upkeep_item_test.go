package enginehost

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// These tests check how a step's upkeep finding keys its ledger item: a finding that names an open item joins it
// whatever its wording, file and kind say, and a finding's package is keyed by the Go module path of the step's
// directory. Each test's step is newUpkeepFixture's, under upkeepEpic, whose repository is upkeepRepo.

// upkeepNamedFinding returns the upkeep of one finding that names the item with id item, and whose wording, file and
// kind all differ from the flake upkeepFlakyFindings names.
func upkeepNamedFinding(item int64) string {
	return fmt.Sprintf(
		`[{"item":%d,"package":%q,"test":"TestFlaky","file":"other/renamed_test.go","kind":"assertion",`+
			`"description":"a reworded description","evidence":"a reworded line"}]`,
		item, upkeepPackage,
	)
}

// TestFailureIdentityKeyed_NamedItemJoinsWhateverItSays: a finding that names an open item's id joins that item, with
// the finding's own wording, file and kind not splitting it, and its occurrence keeps the finding's description.
func TestFailureIdentityKeyed_NamedItemJoinsWhateverItSays(t *testing.T) {
	t.Parallel()
	f := newUpkeepFixture(t, nil)
	if err := f.store.RecordFailure(t.Context(), store.FailureRecord{
		Epic: upkeepEpic, Source: "gate:known", Commit: upkeepRevision, Ruling: store.FailureRulingBase,
		KeyLines: "the known failure", Identity: upkeepFlakyIdentity(),
	}, upkeepClock()); err != nil {
		t.Fatalf("RecordFailure of the known failure: %v", err)
	}
	known := upkeepItems(t, f.store, 1)[0]

	upkeepDeliver(t, f, upkeepAppend(json.RawMessage(upkeepPlain), upkeepNamedFinding(known.ID)))

	items := upkeepItems(t, f.store, 1)
	if items[0].ID != known.ID {
		t.Fatalf("the finding joined item %d, want the named item %d", items[0].ID, known.ID)
	}
	if items[0].Identity.File != upkeepFlakyIdentity().File || items[0].Identity.Kind != store.FailureKindHang {
		t.Errorf("item identity file %q kind %q, want the item's own file and kind kept",
			items[0].Identity.File, items[0].Identity.Kind)
	}
	_, occurrences, err := f.store.FailureItemOccurrences(t.Context(), known.ID)
	if err != nil {
		t.Fatalf("FailureItemOccurrences: %v", err)
	}
	if len(occurrences) != 2 {
		t.Fatalf("item has %d occurrences, want the known failure's and the finding's", len(occurrences))
	}
	if newest := occurrences[1]; newest.Ruling != store.FailureRulingUpkeep || newest.Source != stepLoopID ||
		newest.Description != "a reworded description" {
		t.Errorf("newest occurrence = %+v, want the upkeep finding of %s with its own description", newest, stepLoopID)
	}
}

// TestFailureIdentityKeyed_UpkeepKeysPackageByModuleOfItsDirectory: a finding whose package is the import path under
// the module path of the step's directory's go.mod is keyed by its directory relative to the module root.
func TestFailureIdentityKeyed_UpkeepKeysPackageByModuleOfItsDirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gomod := []byte("module example.com/upkeep\n\ngo 1.24\n")
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), gomod, 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	f := newUpkeepFixture(t, func(cfg *stepRunConfig) { cfg.dir = dir })

	upkeepDeliver(t, f, upkeepAppend(json.RawMessage(upkeepPlain), upkeepFlakyFindings()))

	items := upkeepItems(t, f.store, 1)
	if got := items[0].Identity.Package; got != "pkg" {
		t.Errorf("item package = %q, want the directory %q relative to the module root", got, "pkg")
	}
}
