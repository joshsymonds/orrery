package store

import (
	"context"
	"testing"
	"time"
)

// This file checks that EpicListings marks an upkeep epic as upkeep. The records are invented and their times are unix
// seconds the test gives the store, so no test reads a clock.

// upkeepVisibleRepo is the repository the visibility test works in, apart from ledgerRepo that other tests use.
const upkeepVisibleRepo = "/work/upkeep-visible-repo"

// TestUpkeepEpicVisible_StoreListing checks that the upkeep epic, recorded over one open failure item, lists with Upkeep
// set, and that the ordinary epic of the same repository lists without it.
func TestUpkeepEpicVisible_StoreListing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	authorization := upkeepGrant(t, s, upkeepVisibleRepo)
	createLedgerEpic(t, s, ledgerEpicA, upkeepVisibleRepo)
	createLedgerEpic(t, s, upkeepEpicOne, upkeepVisibleRepo)
	recordLedger(t, s, ledgerEpicA, "gate:one", ledgerIdentity("TestOpenItem", "open failure"), 1_700_000_200)
	items := ledgerItems(t, s, upkeepVisibleRepo, 1)
	if err := s.RecordUpkeepEpic(
		ctx, upkeepEpicOne, upkeepVisibleRepo, authorization, []int64{items[0].ID}, time.Unix(1_700_000_800, 0),
	); err != nil {
		t.Fatalf("RecordUpkeepEpic: %v", err)
	}

	listed, err := s.EpicListings(ctx)
	if err != nil {
		t.Fatalf("EpicListings: %v", err)
	}
	upkeep := map[string]bool{}
	for _, row := range listed {
		upkeep[row.ID] = row.Upkeep
	}
	if len(upkeep) != 2 {
		t.Fatalf("EpicListings lists %d epics, want the upkeep epic and the ordinary one", len(upkeep))
	}
	if !upkeep[upkeepEpicOne] {
		t.Errorf("EpicListings marks %s as upkeep = false, want true", upkeepEpicOne)
	}
	if upkeep[ledgerEpicA] {
		t.Errorf("EpicListings marks %s as upkeep = true, want false", ledgerEpicA)
	}
}
