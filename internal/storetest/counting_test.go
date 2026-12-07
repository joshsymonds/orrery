package storetest_test

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// countedKind is the kind of the work the counting tests queue, and countedQueued the time they queue it at.
const countedKind = fleetv1.WorkKind_WORK_KIND_UPDATE_ORRERY

var countedQueued = time.Unix(1_700_000_000, 0)

// openCounting opens a store whose calls are counted, and returns it with its Counter.
func openCounting(t *testing.T) (*store.Store, *storetest.Counter) {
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

// namesInsert reports whether a write ran the statement that queues an inbox item.
func namesInsert(call store.Call) bool {
	return slices.Contains(call.Queries, "InsertInboxItem")
}

// TestCountingStoreCountsWritesAndReads queues one item and lists the unsettled work once: the counter sees one write
// that ran InsertInboxItem, and one read of ListUnsettledInbox.
func TestCountingStoreCountsWritesAndReads(t *testing.T) {
	t.Parallel()
	st, counter := openCounting(t)
	_, err := st.QueueWork(t.Context(), "host-a", countedKind, store.WorkOwner{}, []byte("w"), countedQueued)
	if err != nil {
		t.Fatalf("QueueWork: %v", err)
	}
	writes := counter.Writes()
	if len(writes) != 1 || !writes[0].Write || !namesInsert(writes[0]) {
		t.Fatalf("writes = %+v, want one write that ran InsertInboxItem", writes)
	}
	if got := counter.WritesRunning("InsertInboxItem"); got != 1 {
		t.Fatalf("writes running InsertInboxItem = %d, want 1", got)
	}
	items, err := st.UnsettledWork(t.Context(), "host-a")
	if err != nil {
		t.Fatalf("UnsettledWork: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("unsettled work = %d items, want the one queued", len(items))
	}
	if got := counter.Reads("ListUnsettledInbox"); got != 1 {
		t.Fatalf("reads of ListUnsettledInbox = %d, want 1", got)
	}
}

// TestCountingStoreHoldsAWriteOpen holds the first write in its commit. The second write cannot commit while the first
// is held, and commits once the first is released.
func TestCountingStoreHoldsAWriteOpen(t *testing.T) {
	t.Parallel()
	st, counter := openCounting(t)
	hold := counter.Hold(namesInsert)

	first := make(chan error, 1)
	go func() {
		_, err := st.QueueWork(t.Context(), "host-a", countedKind, store.WorkOwner{}, []byte("first"), countedQueued)
		first <- err
	}()
	if held := <-hold.Reached(); !namesInsert(held) {
		t.Fatalf("held write = %+v, want the write that ran InsertInboxItem", held)
	}

	second := make(chan error, 1)
	go func() {
		_, err := st.QueueWork(t.Context(), "host-b", countedKind, store.WorkOwner{}, []byte("second"), countedQueued)
		second <- err
	}()
	select {
	case err := <-second:
		t.Fatalf("second write returned %v while the first is held open", err)
	default:
	}
	if got := len(counter.Writes()); got != 1 {
		t.Fatalf("writes reached commit = %d while the first is held, want 1", got)
	}

	hold.Release()
	if err := <-first; err != nil {
		t.Fatalf("held write: %v", err)
	}
	if err := <-second; err != nil {
		t.Fatalf("second write: %v", err)
	}
	if got := len(counter.Writes()); got != 2 {
		t.Fatalf("writes reached commit = %d after release, want 2", got)
	}
}

// TestCountingStoreFailsAWrite fails a write, and then a statement of a write. Each returns its error, and leaves its
// row absent.
func TestCountingStoreFailsAWrite(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	queue := func(t *testing.T, st *store.Store) error {
		t.Helper()
		_, err := st.QueueWork(t.Context(), "host-a", countedKind, store.WorkOwner{}, []byte("w"), countedQueued)
		return err
	}
	t.Run("write", func(t *testing.T) {
		st, counter := openCounting(t)
		counter.Fail(namesInsert, boom)
		if err := queue(t, st); !errors.Is(err, boom) {
			t.Fatalf("QueueWork under a failed write = %v, want %v", err, boom)
		}
		wantNoUnsettledWork(t, st, "host-a")
	})
	t.Run("statement", func(t *testing.T) {
		st, counter := openCounting(t)
		counter.FailStatement(func(query string) bool { return query == "InsertInboxItem" }, boom)
		if err := queue(t, st); !errors.Is(err, boom) {
			t.Fatalf("QueueWork under a failed statement = %v, want %v", err, boom)
		}
		wantNoUnsettledWork(t, st, "host-a")
	})
}

// wantNoUnsettledWork requires that host's inbox holds no unsettled item.
func wantNoUnsettledWork(t *testing.T, st *store.Store, host string) {
	t.Helper()
	items, err := st.UnsettledWork(t.Context(), host)
	if err != nil {
		t.Fatalf("UnsettledWork: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("unsettled work of %s = %d items, want none: the failed write left its row", host, len(items))
	}
}
