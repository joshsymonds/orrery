package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// inboxIDs returns the ids of items, in order.
func inboxIDs(items []InboxItem) []int64 {
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return ids
}

// TestHostTakesStoreInboxOrder checks the store's inbox: unsettled items come back in id order whatever order they were
// taken in, MarkTaken leaves a host with no such item alone, a Result settles its host's item once and stores its bytes,
// and InboxStats counts only the untaken items of each host.
func TestHostTakesStoreInboxOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openWriterAt(t, path)
	queued := time.Unix(1700004000, 0)
	taken := time.Unix(1700004100, 0)
	settled := time.Unix(1700004200, 0)
	const kind = fleetv1.WorkKind_WORK_KIND_UPDATE_ORRERY

	first, err := s.QueueWork(ctx, "b", kind, WorkOwner{}, []byte("w1"), queued)
	if err != nil {
		t.Fatalf("QueueWork first: %v", err)
	}
	second, err := s.QueueWork(ctx, "b", kind, WorkOwner{}, []byte("w2"), queued.Add(time.Second))
	if err != nil {
		t.Fatalf("QueueWork second: %v", err)
	}
	other, err := s.QueueWork(ctx, "c", kind, WorkOwner{}, []byte("w3"), queued.Add(2*time.Second))
	if err != nil {
		t.Fatalf("QueueWork other host: %v", err)
	}
	if first >= second || second >= other {
		t.Fatalf("ids = %d, %d, %d, want increasing", first, second, other)
	}

	if err := s.MarkTaken(ctx, "b", second, taken); err != nil {
		t.Fatalf("MarkTaken second: %v", err)
	}
	if err := s.MarkTaken(ctx, "c", first, taken); err != nil {
		t.Fatalf("MarkTaken of an item c does not hold: %v", err)
	}
	gotB, err := s.UnsettledWork(ctx, "b")
	if err != nil {
		t.Fatalf("UnsettledWork b: %v", err)
	}
	if want := []int64{first, second}; !reflect.DeepEqual(inboxIDs(gotB), want) {
		t.Fatalf("UnsettledWork b ids = %v, want %v", inboxIDs(gotB), want)
	}
	if !gotB[0].Taken.IsZero() {
		t.Errorf("item %d taken = %v, want untaken", first, gotB[0].Taken)
	}
	if !gotB[1].Taken.Equal(taken) || gotB[1].Kind != kind || string(gotB[1].Work) != "w2" || gotB[1].Host != "b" {
		t.Errorf("item %d = %+v, want taken at %v with kind %s and work w2", second, gotB[1], taken, kind)
	}
	gotC, err := s.UnsettledWork(ctx, "c")
	if err != nil {
		t.Fatalf("UnsettledWork c: %v", err)
	}
	if want := []int64{other}; !reflect.DeepEqual(inboxIDs(gotC), want) || !gotC[0].Taken.IsZero() {
		t.Fatalf("UnsettledWork c = %+v, want only untaken item %d", gotC, other)
	}

	r := NewReader(path)
	stats, err := r.InboxStats(ctx)
	if err != nil {
		t.Fatalf("InboxStats: %v", err)
	}
	wantStats := map[string]InboxStat{
		"b": {Untaken: 1, FirstQueued: queued},
		"c": {Untaken: 1, FirstQueued: queued.Add(2 * time.Second)},
	}
	if !reflect.DeepEqual(stats, wantStats) {
		t.Fatalf("InboxStats = %+v, want %+v", stats, wantStats)
	}

	// A host reports a Result only for work it took, so the item is marked taken before it settles.
	if err := s.MarkTaken(ctx, "b", first, taken); err != nil {
		t.Fatalf("MarkTaken first: %v", err)
	}
	if ok, err := s.SettleWork(ctx, "b", first, []byte("r1"), settled); err != nil || !ok {
		t.Fatalf("SettleWork first = %v, %v, want settled", ok, err)
	}
	if ok, err := s.SettleWork(ctx, "b", first, []byte("r1 again"), settled); err != nil || ok {
		t.Fatalf("SettleWork of a settled item = %v, %v, want not settled", ok, err)
	}
	if ok, err := s.SettleWork(ctx, "c", first, []byte("r4"), settled); err != nil || ok {
		t.Fatalf("SettleWork of an item c does not hold = %v, %v, want not settled", ok, err)
	}
	gotB, err = s.UnsettledWork(ctx, "b")
	if err != nil {
		t.Fatalf("UnsettledWork b after settle: %v", err)
	}
	if want := []int64{second}; !reflect.DeepEqual(inboxIDs(gotB), want) {
		t.Fatalf("UnsettledWork b after settle ids = %v, want %v", inboxIDs(gotB), want)
	}

	var result []byte
	var settledAt int64
	if err := s.db.DB.QueryRowContext(ctx, "SELECT result, settled FROM host_inbox WHERE id = $1", first).
		Scan(&result, &settledAt); err != nil {
		t.Fatalf("read settled row: %v", err)
	}
	if string(result) != "r1" || settledAt != settled.Unix() {
		t.Errorf("settled row = result %q settled %d, want r1 settled %d", result, settledAt, settled.Unix())
	}

	stats, err = r.InboxStats(ctx)
	if err != nil {
		t.Fatalf("InboxStats after settle: %v", err)
	}
	wantStats = map[string]InboxStat{"c": {Untaken: 1, FirstQueued: queued.Add(2 * time.Second)}}
	if !reflect.DeepEqual(stats, wantStats) {
		t.Fatalf("InboxStats after settle = %+v, want %+v", stats, wantStats)
	}
}

// TestQueueWorkSettlingLandsInOneWrite checks that QueueWorkSettling queues its item and settles the items it names in
// one write: when the result of a later superseded item cannot be built, neither the queued item nor the settle before
// it lands, and when it can, the item is queued and each named item is settled with its result.
func TestQueueWorkSettlingLandsInOneWrite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openWriterAt(t, path)
	queued := time.Unix(1700004000, 0)
	const kind = fleetv1.WorkKind_WORK_KIND_UPDATE_ORRERY

	first, err := s.QueueWork(ctx, "b", kind, WorkOwner{}, []byte("w1"), queued)
	if err != nil {
		t.Fatalf("QueueWork first: %v", err)
	}
	second, err := s.QueueWork(ctx, "b", kind, WorkOwner{}, []byte("w2"), queued)
	if err != nil {
		t.Fatalf("QueueWork second: %v", err)
	}

	errBuild := errors.New("cannot build result")
	_, err = s.QueueWorkSettling(ctx, "b", kind, WorkOwner{}, []byte("w3"), queued, []int64{first, second},
		func(_, superseded int64) ([]byte, error) {
			if superseded == second {
				return nil, errBuild
			}
			return []byte("r1"), nil
		})
	if !errors.Is(err, errBuild) {
		t.Fatalf("QueueWorkSettling with a failing result = %v, want the result's error", err)
	}
	items, err := s.UnsettledWork(ctx, "b")
	if err != nil {
		t.Fatalf("UnsettledWork after failed write: %v", err)
	}
	if want := []int64{first, second}; !reflect.DeepEqual(inboxIDs(items), want) {
		t.Fatalf("after failed write, unsettled = %v, want %v: nothing should land", inboxIDs(items), want)
	}

	third, err := s.QueueWorkSettling(ctx, "b", kind, WorkOwner{}, []byte("w3"), queued, []int64{first, second},
		func(queuedID, superseded int64) ([]byte, error) {
			return []byte(fmt.Sprintf("superseded %d by %d", superseded, queuedID)), nil
		})
	if err != nil {
		t.Fatalf("QueueWorkSettling: %v", err)
	}
	items, err = s.UnsettledWork(ctx, "b")
	if err != nil {
		t.Fatalf("UnsettledWork after write: %v", err)
	}
	if want := []int64{third}; !reflect.DeepEqual(inboxIDs(items), want) {
		t.Fatalf("after write, unsettled = %v, want only the queued item %v", inboxIDs(items), want)
	}
	if !items[0].Queued.Equal(queued) || string(items[0].Work) != "w3" {
		t.Errorf("queued item = %+v, want queued at %v with work w3", items[0], queued)
	}
	for _, id := range []int64{first, second} {
		var result []byte
		var settledAt int64
		if err := s.db.DB.QueryRowContext(ctx, "SELECT result, settled FROM host_inbox WHERE id = $1", id).
			Scan(&result, &settledAt); err != nil {
			t.Fatalf("read settled row %d: %v", id, err)
		}
		want := fmt.Sprintf("superseded %d by %d", id, third)
		if string(result) != want || settledAt != queued.Unix() {
			t.Errorf("row %d = result %q settled %d, want %q settled %d", id, result, settledAt, want, queued.Unix())
		}
	}
}
