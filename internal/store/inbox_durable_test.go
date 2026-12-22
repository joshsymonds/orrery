package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// kindOwnerOf names the id, kind and owner of an inbox item, for comparing what the store reads back.
type kindOwnerOf struct {
	id    int64
	kind  fleetv1.WorkKind
	owner WorkOwner
}

// TestFleetWorkDurableStoreKeepsKindAndOwner checks that a queued item reads back its WorkKind and its owner, whether
// it is queued by QueueWork or by QueueWorkSettling, and that an item queued with no owner reads back with none.
func TestFleetWorkDurableStoreKeepsKindAndOwner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	queued := time.Unix(1700005000, 0)
	owner := WorkOwner{Epic: "orrery-0668c87/fleet-durable-messages", Seq: 7}
	otherOwner := WorkOwner{Epic: "orrery-0668c87/fleet-durable-messages", Seq: 8}

	owned, err := s.QueueWork(ctx, "b", fleetv1.WorkKind_WORK_KIND_SCREEN, owner, []byte("w1"), queued)
	if err != nil {
		t.Fatalf("QueueWork owned: %v", err)
	}
	unowned, err := s.QueueWork(ctx, "b", fleetv1.WorkKind_WORK_KIND_CHECK_FOLDER, WorkOwner{}, []byte("w2"), queued)
	if err != nil {
		t.Fatalf("QueueWork unowned: %v", err)
	}
	settling, err := s.QueueWorkSettling(ctx, "b", fleetv1.WorkKind_WORK_KIND_WATCH_CONVERSATION, otherOwner,
		[]byte("w3"), queued, nil, nil)
	if err != nil {
		t.Fatalf("QueueWorkSettling: %v", err)
	}

	items, err := s.UnsettledWork(ctx, "b")
	if err != nil {
		t.Fatalf("UnsettledWork: %v", err)
	}
	got := make([]kindOwnerOf, 0, len(items))
	for _, item := range items {
		got = append(got, kindOwnerOf{id: item.ID, kind: item.Kind, owner: item.Owner})
	}
	want := []kindOwnerOf{
		{id: owned, kind: fleetv1.WorkKind_WORK_KIND_SCREEN, owner: owner},
		{id: unowned, kind: fleetv1.WorkKind_WORK_KIND_CHECK_FOLDER, owner: WorkOwner{}},
		{id: settling, kind: fleetv1.WorkKind_WORK_KIND_WATCH_CONVERSATION, owner: otherOwner},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("UnsettledWork kinds and owners = %+v, want %+v", got, want)
	}
}

// TestFleetWorkDurableStoreSurvivesReopen checks that an unsettled item queued before the store is closed reads back,
// unsettled and with the same id, its kind and its owner, when the store is opened again.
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
	owner := WorkOwner{Epic: "orrery-0668c87/fleet-durable-messages", Seq: 2}
	id, err := s.QueueWork(ctx, "b", fleetv1.WorkKind_WORK_KIND_SEND_KEYS, owner, []byte("w1"), queued)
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
	if item.ID != id || item.Kind != fleetv1.WorkKind_WORK_KIND_SEND_KEYS || item.Owner != owner {
		t.Errorf("item after reopen = id %d kind %v owner %+v, want id %d kind %v owner %+v",
			item.ID, item.Kind, item.Owner, id, fleetv1.WorkKind_WORK_KIND_SEND_KEYS, owner)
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

	oldSettled, err := s.QueueWork(ctx, "b", kind, WorkOwner{}, []byte("old"), old)
	if err != nil {
		t.Fatalf("QueueWork old settled: %v", err)
	}
	recentSettled, err := s.QueueWork(ctx, "b", kind, WorkOwner{}, []byte("recent"), recent)
	if err != nil {
		t.Fatalf("QueueWork recent settled: %v", err)
	}
	oldUnsettled, err := s.QueueWork(ctx, "b", kind, WorkOwner{}, []byte("open"), old)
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

// Older controllers gave session follows their launcher's call ID. On
// restart only a real outstanding operation can keep that call open. A late
// follow result must not settle the call on the operation's behalf either.
func TestRestartWithLegacyOwnedFollows(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	at := time.Unix(1700005100, 0)
	start := func(epic string) WorkOwner {
		t.Helper()
		seq, err := s.StartHostCall(ctx, HostCall{Epic: epic, Call: "run build"}, at)
		if err != nil {
			t.Fatal(err)
		}
		return WorkOwner{Epic: epic, Seq: seq}
	}
	queue := func(owner WorkOwner, kind fleetv1.WorkKind) int64 {
		t.Helper()
		id, err := s.QueueWork(ctx, "member", kind, owner, []byte(kind.String()), at)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	alone, mixed := start("alone"), start("mixed")
	follow := fleetv1.WorkKind_WORK_KIND_FOLLOW
	first, second := queue(alone, follow), queue(mixed, follow)
	launch := queue(mixed, fleetv1.WorkKind_WORK_KIND_GATE_LAUNCH)
	if err := s.EndOpenHostCalls(ctx, "controller stopped", at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	for owner, want := range map[WorkOwner]string{alone: HostCallFailed, mixed: ""} {
		call, ok, err := s.HostCall(ctx, owner.Epic, owner.Seq)
		if err != nil || !ok || call.Outcome != want {
			t.Errorf("%s: outcome %q, found=%t, err=%v, want %q", owner.Epic, call.Outcome, ok, err, want)
		}
	}
	for id, want := range map[int64]WorkOwner{first: {}, second: {}, launch: mixed} {
		item, ok, err := s.WorkItem(ctx, "member", id)
		if err != nil || !ok || !item.Settled.IsZero() || item.Owner != want {
			t.Errorf("inbox %d: want outstanding with owner %+v, got %+v, found=%t, err=%v", id, want, item, ok, err)
		}
	}
}
