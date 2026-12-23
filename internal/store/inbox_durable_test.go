package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// queuedKindOf names the id and kind of an inbox item, for comparing what the store reads back.
type queuedKindOf struct {
	id   int64
	kind fleetv1.WorkKind
}

// TestFleetWorkDurableStoreKeepsKind checks that a queued item reads back its WorkKind, whether it is queued by QueueWork
// or by QueueWorkSettling.
func TestFleetWorkDurableStoreKeepsKind(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	queued := time.Unix(1700005000, 0)

	screen, err := s.QueueWork(ctx, "b", fleetv1.WorkKind_WORK_KIND_SCREEN, []byte("w1"), queued)
	if err != nil {
		t.Fatalf("QueueWork: %v", err)
	}
	settling, err := s.QueueWorkSettling(ctx, "b", fleetv1.WorkKind_WORK_KIND_WATCH_CONVERSATION,
		[]byte("w2"), queued, nil, nil)
	if err != nil {
		t.Fatalf("QueueWorkSettling: %v", err)
	}

	items, err := s.UnsettledWork(ctx, "b")
	if err != nil {
		t.Fatalf("UnsettledWork: %v", err)
	}
	got := make([]queuedKindOf, 0, len(items))
	for _, item := range items {
		got = append(got, queuedKindOf{id: item.ID, kind: item.Kind})
	}
	want := []queuedKindOf{
		{id: screen, kind: fleetv1.WorkKind_WORK_KIND_SCREEN},
		{id: settling, kind: fleetv1.WorkKind_WORK_KIND_WATCH_CONVERSATION},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("UnsettledWork kinds = %+v, want %+v", got, want)
	}
}

// TestFleetWorkDurableStoreSurvivesReopen checks that an unsettled item queued before the store is closed reads back,
// unsettled and with the same id and kind, when the store is opened again.
func TestFleetWorkDurableStoreSurvivesReopen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	seedMigrated(t, path)
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	queued := time.Unix(1700005100, 0)
	id, err := s.QueueWork(ctx, "b", fleetv1.WorkKind_WORK_KIND_SEND_KEYS, []byte("w1"), queued)
	if err != nil {
		t.Fatalf("QueueWork: %v", err)
	}
	if err = s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Errorf("Close reopened store: %v", err)
		}
	})
	items, err := reopened.UnsettledWorkAll(ctx)
	if err != nil {
		t.Fatalf("UnsettledWorkAll after reopen: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("UnsettledWorkAll after reopen = %+v, want the one unsettled item", items)
	}
	item := items[0]
	if item.ID != id || item.Kind != fleetv1.WorkKind_WORK_KIND_SEND_KEYS {
		t.Errorf("item after reopen = id %d kind %v, want id %d kind %v",
			item.ID, item.Kind, id, fleetv1.WorkKind_WORK_KIND_SEND_KEYS)
	}
	if !item.Settled.IsZero() || !item.Taken.IsZero() || string(item.Work) != "w1" {
		t.Errorf("item after reopen = %+v, want untaken, unsettled, with work w1", item)
	}
}

// TestFleetWorkDurableStorePrunesSettledByAge checks that the retention prune deletes a settled inbox item settled
// before EventRetention, and keeps a settled item settled after that cutoff and an unsettled item queued before it.
func TestFleetWorkDurableStorePrunesSettledByAge(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	now := time.Unix(1700900000, 0)
	old := now.Add(-EventRetention - time.Hour)
	recent := now.Add(-time.Hour)
	kind := fleetv1.WorkKind_WORK_KIND_SCREEN

	oldSettled, err := s.QueueWork(ctx, "b", kind, []byte("old"), old)
	if err != nil {
		t.Fatalf("QueueWork old settled: %v", err)
	}
	recentSettled, err := s.QueueWork(ctx, "b", kind, []byte("recent"), recent)
	if err != nil {
		t.Fatalf("QueueWork recent settled: %v", err)
	}
	oldUnsettled, err := s.QueueWork(ctx, "b", kind, []byte("open"), old)
	if err != nil {
		t.Fatalf("QueueWork old unsettled: %v", err)
	}
	if ok, err := s.SettleWork(ctx, "b", oldSettled, []byte("r1"), old); err != nil || !ok {
		t.Fatalf("SettleWork old = %v, %v, want settled", ok, err)
	}
	if ok, err := s.SettleWork(ctx, "b", recentSettled, []byte("r2"), recent); err != nil || !ok {
		t.Fatalf("SettleWork recent = %v, %v, want settled", ok, err)
	}

	if err := s.SyncServer(ctx, "", "-L orrery", nil, now); err != nil {
		t.Fatalf("SyncServer, which prunes: %v", err)
	}
	if err := s.Prune(ctx, now); err != nil {
		t.Fatalf("Prune: %v", err)
	}

	for _, gone := range []struct {
		name string
		id   int64
		want int
	}{
		{name: "the old settled item", id: oldSettled, want: 0},
		{name: "the recent settled item", id: recentSettled, want: 1},
	} {
		var rows int
		if err := s.db.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM host_inbox WHERE id = $1", gone.id).
			Scan(&rows); err != nil {
			t.Fatalf("count %s: %v", gone.name, err)
		}
		if rows != gone.want {
			t.Errorf("after the prune, %s has %d rows, want %d", gone.name, rows, gone.want)
		}
	}
	items, err := s.UnsettledWork(ctx, "b")
	if err != nil {
		t.Fatalf("UnsettledWork after the prune: %v", err)
	}
	if len(items) != 1 || items[0].ID != oldUnsettled {
		t.Fatalf("unsettled after the prune = %+v, want only the old unsettled item %d", items, oldUnsettled)
	}
}
