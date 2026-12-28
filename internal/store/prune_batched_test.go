package store_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// openPruneStore opens a migrated store at a new path, with opts, and returns it and its path. It closes when the test
// ends.
func openPruneStore(t *testing.T, opts ...store.Option) (*store.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	s, err := store.Open(t.Context(), path, append([]store.Option{storetest.NoSync()}, opts...)...)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("store Close: %v", err)
		}
	})
	return s, path
}

// TestPruneBatchedEventsInSeveralWrites prunes five events of one time, which the cutoff passes, in batches of two. The
// newest event is kept, so four are deleted: two full batches, and then an empty one that ends the loop. That is three
// writes. A write that deleted more than two rows would end the loop sooner, so three writes show that each deleted at
// most two.
func TestPruneBatchedEventsInSeveralWrites(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opt, counter := storetest.Counting()
	s, path := openPruneStore(t, opt)
	t0 := time.Unix(1_700_000_000, 0)
	panes := make([]store.Pane, 0, 5)
	for i := 1; i <= 5; i++ {
		panes = append(panes, store.Pane{ID: fmt.Sprintf("orrery-%d", i), Pane: fmt.Sprintf("%%%d", i)})
	}
	if err := s.SyncServer(ctx, "", "-L a", panes, t0); err != nil {
		t.Fatalf("SyncServer at T: %v", err)
	}

	now := t0.Add(store.EventRetention + time.Hour)
	if err := store.PruneInBatches(ctx, s, now, 2, nil); err != nil {
		t.Fatalf("PruneInBatches of two: %v", err)
	}

	if got := counter.WritesRunning("PruneEvents"); got != 3 {
		t.Fatalf("writes that pruned events: got %d, want 3 (four events in batches of two, then an empty batch)", got)
	}
	page, err := store.NewReader(path).Events(ctx, 0, 100)
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	if len(page.Events) != 1 || page.Events[0].Seq != 5 {
		t.Fatalf("events after the prune: got %+v, want only the newest, seq 5", page.Events)
	}
}

// TestPruneBatchedRecheckKeepsRevivedCandidate reads three stale engine sessions as candidates, and then, before any of
// them is deleted, gives eng-a an event and makes eng-b live. Both are kept, and eng-c, still stale, is removed. The
// candidate read named all three, so only each delete's own re-check keeps eng-a, and only the live ids read for its
// batch keep eng-b.
func TestPruneBatchedRecheckKeepsRevivedCandidate(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _ := openPruneStore(t)
	t0 := time.Unix(1_700_000_000, 0)
	if err := s.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: "eng-a", Dir: "/a", State: "idle"},
		store.EngineAdd{ID: "eng-b", Dir: "/b", State: "idle"},
		store.EngineAdd{ID: "eng-c", Dir: "/c", State: "idle"},
	}, t0); err != nil {
		t.Fatalf("ApplyEngine at T: %v", err)
	}

	now := t0.Add(store.EventRetention + time.Hour)
	revive := func() {
		if err := s.ApplyEngine(ctx, []store.EngineOp{
			store.EnginePrompt{ID: "eng-a", Text: "later", PromptID: "p2"},
		}, now); err != nil {
			t.Fatalf("ApplyEngine eng-a event after the read: %v", err)
		}
		s.SetEngineLive(func() []string { return []string{"eng-b"} })
	}
	if err := store.PruneInBatches(ctx, s, now, 2, revive); err != nil {
		t.Fatalf("PruneInBatches of two: %v", err)
	}

	for _, id := range []string{"eng-a", "eng-b"} {
		if _, err := s.EngineSession(ctx, id); err != nil {
			t.Fatalf("engine session %s after the prune: %v, want it kept", id, err)
		}
	}
	if _, err := s.EngineSession(ctx, "eng-c"); !errors.Is(err, store.ErrNoEngineSession) {
		t.Fatalf("engine session eng-c after the prune: error %v, want ErrNoEngineSession", err)
	}
}

// TestPruneNothingNoScanWrite prunes with nothing stale: the one engine session is recent, and the only events are
// recent. The prune's writes then delete only events and settled inbox items, and no write names a session statement.
// The stale engine sessions are read on the read pool, which is no write.
func TestPruneNothingNoScanWrite(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opt, counter := storetest.Counting()
	s, _ := openPruneStore(t, opt)
	t0 := time.Unix(1_700_000_000, 0)
	if err := s.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: "eng-a", Dir: "/a", State: "idle"},
	}, t0); err != nil {
		t.Fatalf("ApplyEngine at T: %v", err)
	}

	before := len(counter.Writes())
	if err := s.Prune(ctx, t0.Add(time.Hour)); err != nil {
		t.Fatalf("Prune an hour after T: %v", err)
	}

	writes := counter.Writes()[before:]
	if len(writes) == 0 {
		t.Fatalf("the prune made no write, so the check below proves nothing")
	}
	for _, write := range writes {
		for _, query := range write.Queries {
			if query != "PruneEvents" && query != "PruneSettledInbox" {
				t.Fatalf("a prune with nothing stale made a write that ran %s, want only the event and inbox deletes",
					query)
			}
		}
	}
	if got := counter.Reads("ListStaleEngineSessionIDs"); got != 1 {
		t.Fatalf("reads of the stale engine sessions: got %d, want 1 on the read pool", got)
	}
}

// A long retained prefix must not be searched on the writer for every batch.
func TestPruneRetainedPrefixOnReadPool(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	opt, counter := storetest.Counting()
	s, path := openPruneStore(t, opt)
	at := time.Unix(1_700_000_000, 0)
	ops := make([]store.EngineOp, 0, 46)
	ops = append(ops, store.EngineAdd{ID: "role", Kind: store.KindService, State: "working"})
	for i := range 20 {
		id := fmt.Sprintf("turn-%d", i)
		ops = append(
			ops,
			store.EnginePrompt{
				ID:            "role",
				OwnerVerified: true,
				Sender:        store.PromptSenderOwner,
				PromptID:      id,
				Text:          id,
			},
			store.ServiceReply{ID: "role", Message: id, Text: "reply"},
		)
	}
	for i := range 5 {
		ops = append(ops, store.ServiceSeen{ID: "role", Seen: fmt.Sprint(i)})
	}
	if err := s.ApplyEngine(ctx, ops, at); err != nil {
		t.Fatal(err)
	}
	if err := store.PruneInBatches(ctx, s, at.Add(store.EventRetention+time.Hour), 2, nil); err != nil {
		t.Fatal(err)
	}
	page, err := store.NewReader(path).Events(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Events) != 41 || page.Events[40].Seq != 46 {
		t.Fatalf("want 40 service events and newest marker, got %+v", page.Events)
	}
	for i, event := range page.Events[:40] {
		if event.Seq != int64(i+2) {
			t.Fatalf("service history at %d has seq %d, want %d", i, event.Seq, i+2)
		}
	}
	if got := counter.Reads("ListPrunableEventSeqs"); got != 3 {
		t.Fatalf("candidate reads = %d, want three pages for five deletions", got)
	}
}
