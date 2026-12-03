package store

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// This file checks the upkeep notices' store: the notices not yet told, oldest first, and the told mark each takes. The
// notices are invented and their times are unix seconds the test gives the store, so no test reads a clock.

// storeUpkeepNotice stores notice as the drafting pass's writes store one.
func storeUpkeepNotice(t *testing.T, s *Store, notice UpkeepNotice) {
	t.Helper()
	ctx := context.Background()
	if err := s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		return insertUpkeepNotice(ctx, db, notice)
	}); err != nil {
		t.Fatalf("store upkeep notice of %s: %v", notice.Kind, err)
	}
}

// TestUpkeepNoticeStore_UntoldAndTold checks that UpkeepNotices returns each notice not yet told, oldest first by its
// time and not by when it was stored, and that MarkUpkeepNoticeTold takes a notice out of that list and keeps the first
// time it was told at. A notice that is not untold cannot be marked.
func TestUpkeepNoticeStore_UntoldAndTold(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	// The newest notice is stored first, so the order the reads give is the order of the times, not of the writes.
	storeUpkeepNotice(t, s, UpkeepNotice{
		Repository: ledgerRepo, Kind: UpkeepNoticeEpicCreated, Epic: upkeepEpicOne, Items: []int64{1, 2},
		Text: "Upkeep epic made.", At: time.Unix(1_700_000_300, 0),
	})
	storeUpkeepNotice(t, s, UpkeepNotice{
		Repository: ledgerRepo, Kind: UpkeepNoticeSetAside, Items: []int64{2},
		Text: "Set aside failure item 2.", At: time.Unix(1_700_000_200, 0),
	})
	storeUpkeepNotice(t, s, UpkeepNotice{
		Repository: ledgerRepo, Kind: UpkeepNoticeDraftFailed, Text: "Draft failed.", At: time.Unix(1_700_000_100, 0),
	})

	untold, err := s.UpkeepNotices(ctx)
	if err != nil {
		t.Fatalf("UpkeepNotices: %v", err)
	}
	want := []UpkeepNotice{
		{Repository: ledgerRepo, Kind: UpkeepNoticeDraftFailed, Items: []int64{}, Text: "Draft failed.",
			At: time.Unix(1_700_000_100, 0)},
		{Repository: ledgerRepo, Kind: UpkeepNoticeSetAside, Items: []int64{2}, Text: "Set aside failure item 2.",
			At: time.Unix(1_700_000_200, 0)},
		{Repository: ledgerRepo, Kind: UpkeepNoticeEpicCreated, Epic: upkeepEpicOne, Items: []int64{1, 2},
			Text: "Upkeep epic made.", At: time.Unix(1_700_000_300, 0)},
	}
	if len(untold) != len(want) {
		t.Fatalf("untold upkeep notices = %d, want %d: %+v", len(untold), len(want), untold)
	}
	for i := range want {
		want[i].ID = untold[i].ID
		if !reflect.DeepEqual(untold[i], want[i]) {
			t.Fatalf("untold upkeep notice %d = %+v, want %+v", i, untold[i], want[i])
		}
	}

	setAside := untold[1].ID
	toldAt := time.Unix(1_700_000_400, 0)
	if err = s.MarkUpkeepNoticeTold(ctx, setAside, toldAt); err != nil {
		t.Fatalf("MarkUpkeepNoticeTold(%d): %v", setAside, err)
	}
	if got := upkeepCount(t, s, `SELECT told FROM upkeep_notices WHERE id = ?`, setAside); got != int(toldAt.Unix()) {
		t.Fatalf("told of notice %d = %d, want %d", setAside, got, toldAt.Unix())
	}
	untold, err = s.UpkeepNotices(ctx)
	if err != nil {
		t.Fatalf("UpkeepNotices after the mark: %v", err)
	}
	if len(untold) != 2 || untold[0].Kind != UpkeepNoticeDraftFailed || untold[1].Kind != UpkeepNoticeEpicCreated {
		t.Fatalf("untold upkeep notices after the mark = %+v, want the draft_failed and epic_created notices", untold)
	}

	if err = s.MarkUpkeepNoticeTold(ctx, setAside, time.Unix(1_700_000_500, 0)); err == nil {
		t.Fatal("MarkUpkeepNoticeTold of a notice already told returned no error")
	}
	if got := upkeepCount(t, s, `SELECT told FROM upkeep_notices WHERE id = ?`, setAside); got != int(toldAt.Unix()) {
		t.Fatalf("told of notice %d after a second mark = %d, want %d", setAside, got, toldAt.Unix())
	}
	if err = s.MarkUpkeepNoticeTold(ctx, 999, toldAt); err == nil {
		t.Fatal("MarkUpkeepNoticeTold of a notice that does not exist returned no error")
	}
}
