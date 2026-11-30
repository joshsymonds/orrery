package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"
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
	const kind = "update_orrery"

	first, err := s.QueueWork(ctx, "b", kind, []byte("w1"), queued)
	if err != nil {
		t.Fatalf("QueueWork first: %v", err)
	}
	second, err := s.QueueWork(ctx, "b", kind, []byte("w2"), queued.Add(time.Second))
	if err != nil {
		t.Fatalf("QueueWork second: %v", err)
	}
	other, err := s.QueueWork(ctx, "c", kind, []byte("w3"), queued.Add(2*time.Second))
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
		"b": {Untaken: 1, OldestUntaken: queued},
		"c": {Untaken: 1, OldestUntaken: queued.Add(2 * time.Second)},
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
	if err := s.db.DB.QueryRowContext(ctx, "SELECT result, settled FROM host_inbox WHERE id = ?", first).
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
	wantStats = map[string]InboxStat{"c": {Untaken: 1, OldestUntaken: queued.Add(2 * time.Second)}}
	if !reflect.DeepEqual(stats, wantStats) {
		t.Fatalf("InboxStats after settle = %+v, want %+v", stats, wantStats)
	}
}
