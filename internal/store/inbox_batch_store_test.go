package store_test

import (
	"path/filepath"
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// batchKind is the kind of the work the batch tests queue.
const batchKind = fleetv1.WorkKind_WORK_KIND_UPDATE_ORRERY

// openBatchStore opens a migrated store whose calls are counted, and returns it with its Counter.
func openBatchStore(t *testing.T) (*store.Store, *storetest.Counter) {
	t.Helper()
	option, counter := storetest.Counting()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync(), option)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := st.Close(); closeErr != nil {
			t.Errorf("close store: %v", closeErr)
		}
	})
	return st, counter
}

// queueBatch queues n items of batchKind for host, all queued at queued, and returns their ids in the order they were
// queued.
func queueBatch(t *testing.T, st *store.Store, host string, n int, queued time.Time) []int64 {
	t.Helper()
	ids := make([]int64, 0, n)
	for i := range n {
		id, err := st.QueueWork(t.Context(), host, batchKind, store.WorkOwner{}, []byte("work"), queued)
		if err != nil {
			t.Fatalf("QueueWork %d of %s: %v", i, host, err)
		}
		ids = append(ids, id)
	}
	return ids
}

// runsOf returns how many statements of call are query.
func runsOf(call store.Call, query string) int {
	n := 0
	for _, name := range call.Queries {
		if name == query {
			n++
		}
	}
	return n
}

// TestInboxBatchStoreClaimsInOneWrite claims three queued items in one ClaimWork. The store runs one write for the
// claim, that write claims each item, and the claim returns the three items taken at the claim's time.
func TestInboxBatchStoreClaimsInOneWrite(t *testing.T) {
	t.Parallel()
	queued := time.Unix(1_700_000_000, 0)
	claimedAt := time.Unix(1_700_000_100, 0)
	st, counter := openBatchStore(t)
	ids := queueBatch(t, st, "host-a", 3, queued)

	before := len(counter.Writes())
	claimed, err := st.ClaimWork(t.Context(), "host-a", ids, claimedAt)
	if err != nil {
		t.Fatalf("ClaimWork: %v", err)
	}
	writes := counter.Writes()
	if got := len(writes) - before; got != 1 {
		t.Fatalf("writes of ClaimWork over %d items = %d, want 1", len(ids), got)
	}
	if got := runsOf(writes[before], "ClaimInboxItem"); got != len(ids) {
		t.Fatalf("the claim write ran ClaimInboxItem %d times, want %d", got, len(ids))
	}
	if len(claimed) != len(ids) {
		t.Fatalf("ClaimWork returned %d items, want %d", len(claimed), len(ids))
	}
	for i, item := range claimed {
		if item.ID != ids[i] || !item.Taken.Equal(claimedAt) || !item.Settled.IsZero() {
			t.Fatalf("claimed item %d = id %d taken %v settled %v, want id %d taken %v unsettled",
				i, item.ID, item.Taken, item.Settled, ids[i], claimedAt)
		}
	}
}

// TestInboxBatchStoreSettlesInOneWrite settles three queued items and one id host does not hold in one SettleWorks.
// The store runs one write for the settles and reads no unsettled list. Each held item is settled by its call, and the
// absent id reports nothing. A settle of an item already settled reports false.
func TestInboxBatchStoreSettlesInOneWrite(t *testing.T) {
	t.Parallel()
	queued := time.Unix(1_700_000_000, 0)
	settledAt := time.Unix(1_700_000_100, 0)
	const absent = 9999
	st, counter := openBatchStore(t)
	ids := queueBatch(t, st, "host-a", 3, queued)
	settles := make([]store.Settle, 0, len(ids)+1)
	for _, id := range ids {
		settles = append(settles, store.Settle{Host: "host-a", ID: id, Result: []byte("result"), At: settledAt})
	}
	settles = append(settles, store.Settle{Host: "host-a", ID: absent, Result: []byte("result"), At: settledAt})

	before := len(counter.Writes())
	results, err := st.SettleWorks(t.Context(), settles)
	if err != nil {
		t.Fatalf("SettleWorks: %v", err)
	}
	if got := len(counter.Writes()) - before; got != 1 {
		t.Fatalf("writes of SettleWorks over %d settles = %d, want 1", len(settles), got)
	}
	if got := counter.Reads("ListUnsettledInbox"); got != 0 {
		t.Fatalf("reads of ListUnsettledInbox = %d, want none", got)
	}
	if len(results) != len(settles) {
		t.Fatalf("SettleWorks returned %d results, want %d", len(results), len(settles))
	}
	for i, id := range ids {
		if !results[i].Settled || results[i].Item.ID != id || !results[i].Item.Settled.IsZero() {
			t.Fatalf("settle of %d = %+v, want settled by this call with the item unsettled before", id, results[i])
		}
		item, held, err := st.WorkItem(t.Context(), "host-a", id)
		if err != nil {
			t.Fatalf("WorkItem %d: %v", id, err)
		}
		if !held || !item.Settled.Equal(settledAt) || string(item.Result) != "result" {
			t.Fatalf("item %d after its settle = %+v held %t, want settled at %v with its result",
				id, item, held, settledAt)
		}
	}
	if got := results[len(ids)]; got.Settled || got.Item.ID != 0 || got.Item.Host != "" {
		t.Fatalf("settle of absent id = %+v, want the zero result", got)
	}

	again, err := st.SettleWorks(t.Context(), settles[:1])
	if err != nil {
		t.Fatalf("SettleWorks again: %v", err)
	}
	if again[0].Settled || !again[0].Item.Settled.Equal(settledAt) {
		t.Fatalf("settle of already settled %d = %+v, want not settled, the item settled at %v",
			ids[0], again[0], settledAt)
	}
}
