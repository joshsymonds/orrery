package fleetctl_test

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// TestPruneOnlyFromTidyHeartbeatMakesNoPrune stores an event, a settled inbox item and an engine session all older than
// the 14-day retention of the Keeper's clock, and then reports a heartbeat. The heartbeat syncs the host's panes, but
// the prune is the tidy's alone, so the heartbeat deletes none of them and runs no prune statement. The statements named
// are the write statements of the store's retention prune: the event and settled inbox deletes, and the deletes of stale
// engine sessions and their rows.
func TestPruneOnlyFromTidyHeartbeatMakesNoPrune(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	pruneStatements := []string{
		"PruneEvents", "PruneSettledInbox", "DeleteStaleEngineText", "DeleteStaleEnginePromptFailures",
		"DeleteStaleEngineSessions",
	}
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	opt, counter := storetest.Counting()
	st, err := store.Open(ctx, path, storetest.NoSync(), opt)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("store Close: %v", err)
		}
	})

	stale := time.Unix(keeperStart, 0).Add(-store.EventRetention - time.Hour)
	if err := st.SyncPane(ctx, "-L other", store.Pane{ID: "orrery-old", Pane: "%9"}, stale); err != nil {
		t.Fatalf("SyncPane at the stale time: %v", err)
	}
	item, err := st.QueueWork(
		ctx, keeperHost, fleetv1.WorkKind_WORK_KIND_SCREEN, store.WorkOwner{}, []byte("old"), stale,
	)
	if err != nil {
		t.Fatalf("QueueWork at the stale time: %v", err)
	}
	if ok, err := st.SettleWork(ctx, keeperHost, item, []byte("done"), stale); err != nil || !ok {
		t.Fatalf("SettleWork at the stale time = %v, %v, want settled", ok, err)
	}
	if err := st.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: "eng-old", Dir: "/old", State: "idle"},
	}, stale); err != nil {
		t.Fatalf("ApplyEngine at the stale time: %v", err)
	}

	before := len(counter.Writes())
	clock := &fakeClock{now: time.Unix(keeperStart, 0)}
	timers := &reachTimers{}
	keeper := fleetctl.New(fleetctl.Config{Store: st, Now: clock.Now, After: timers.After})
	// The heartbeat lists a pane, so the sync of its server runs, as it does on every heartbeat that has panes.
	mustReport(t, keeper, heartbeatReport(hostPane("-L orrery", "%1", "pane-1", "idle")))

	writes := counter.Writes()[before:]
	if len(writes) == 0 {
		t.Fatalf("the heartbeat made no write, so the check below proves nothing")
	}
	for _, write := range writes {
		for _, query := range write.Queries {
			if slices.Contains(pruneStatements, query) {
				t.Fatalf("a heartbeat ran the prune statement %s, want the tidy alone to prune", query)
			}
		}
	}
	if got := counter.Reads("ListStaleEngineSessionIDs"); got != 0 {
		t.Fatalf("a heartbeat read the stale engine sessions %d times, want 0", got)
	}

	page, err := store.NewReader(path).Events(ctx, 0, 100)
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	if !slices.ContainsFunc(page.Events, func(e store.Event) bool { return e.SessionID == "orrery-old" }) {
		t.Fatalf("the stale event of orrery-old was deleted by a heartbeat, got events %+v", page.Events)
	}
	if _, ok, err := st.WorkItem(ctx, keeperHost, item); err != nil || !ok {
		t.Fatalf("the settled inbox item %d after a heartbeat = %v, %v, want it kept", item, ok, err)
	}
	if _, err := st.EngineSession(ctx, "eng-old"); err != nil {
		t.Fatalf("the stale engine session after a heartbeat: %v, want it kept", err)
	}
}
