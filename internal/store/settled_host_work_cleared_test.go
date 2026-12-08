package store_test

import (
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestSettledHostWorkClearedAtSettle queues a git, a file, a launch and a command item for one host. SettleWork settles
// the git and the file item, and SettleWorks settles a second git and file item with the launch and the command. The git
// and file rows are gone after their settle, which is one write each. The launch and command rows are settled and kept: a
// prune an hour after the settle keeps them, and only a prune past the retention deletes them.
func TestSettledHostWorkClearedAtSettle(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, counter := openBatchStore(t)
	const host = "host-a"
	queued := time.Unix(1_700_000_000, 0)
	settledAt := queued.Add(time.Minute)
	queue := func(kind fleetv1.WorkKind) int64 {
		t.Helper()
		id, err := st.QueueWork(ctx, host, kind, store.WorkOwner{}, []byte("work"), queued)
		if err != nil {
			t.Fatalf("QueueWork %s: %v", kind, err)
		}
		return id
	}
	gitID := queue(fleetv1.WorkKind_WORK_KIND_GIT)
	fileID := queue(fleetv1.WorkKind_WORK_KIND_FILE)
	gitTwo := queue(fleetv1.WorkKind_WORK_KIND_GIT)
	fileTwo := queue(fleetv1.WorkKind_WORK_KIND_FILE)
	launchID := queue(fleetv1.WorkKind_WORK_KIND_LAUNCH)
	commandID := queue(fleetv1.WorkKind_WORK_KIND_COMMAND)

	for _, id := range []int64{gitID, fileID} {
		before := len(counter.Writes())
		if ok, err := st.SettleWork(ctx, host, id, []byte("result"), settledAt); err != nil || !ok {
			t.Fatalf("SettleWork of %d = %v, %v, want settled", id, ok, err)
		}
		if got := len(counter.Writes()) - before; got != 1 {
			t.Fatalf("writes of SettleWork of %d = %d, want 1: the clear is in the settle's own write", id, got)
		}
	}

	settles := []store.Settle{
		{Host: host, ID: gitTwo, Result: []byte("git"), At: settledAt},
		{Host: host, ID: fileTwo, Result: []byte("file"), At: settledAt},
		{Host: host, ID: launchID, Result: []byte("launch"), At: settledAt},
		{Host: host, ID: commandID, Result: []byte("command"), At: settledAt},
	}
	results, err := st.SettleWorks(ctx, settles)
	if err != nil {
		t.Fatalf("SettleWorks: %v", err)
	}
	wantKinds := []fleetv1.WorkKind{
		fleetv1.WorkKind_WORK_KIND_GIT, fleetv1.WorkKind_WORK_KIND_FILE,
		fleetv1.WorkKind_WORK_KIND_LAUNCH, fleetv1.WorkKind_WORK_KIND_COMMAND,
	}
	for i, result := range results {
		if !result.Settled || result.Item.ID != settles[i].ID || result.Item.Kind != wantKinds[i] {
			t.Fatalf("SettleWorks result %d = %+v, want settled by this call the %s item %d",
				i, result, wantKinds[i], settles[i].ID)
		}
	}

	for _, id := range []int64{gitID, fileID, gitTwo, fileTwo} {
		if _, held, err := st.WorkItem(ctx, host, id); err != nil || held {
			t.Fatalf("WorkItem %d after its settle = held %t, %v; want the git or file row gone", id, held, err)
		}
	}
	for _, id := range []int64{launchID, commandID} {
		item, held, err := st.WorkItem(ctx, host, id)
		if err != nil || !held || !item.Settled.Equal(settledAt) || string(item.Result) == "" {
			t.Fatalf("WorkItem %d after its settle = %+v held %t, %v; want it settled and kept", id, item, held, err)
		}
	}

	if err := st.Prune(ctx, settledAt.Add(time.Hour)); err != nil {
		t.Fatalf("Prune an hour after the settle: %v", err)
	}
	for _, id := range []int64{launchID, commandID} {
		if _, held, err := st.WorkItem(ctx, host, id); err != nil || !held {
			t.Fatalf("WorkItem %d after a prune before retention = held %t, %v; want it kept", id, held, err)
		}
	}

	if err := st.Prune(ctx, settledAt.Add(store.EventRetention+time.Hour)); err != nil {
		t.Fatalf("Prune past retention: %v", err)
	}
	for _, id := range []int64{launchID, commandID} {
		if _, held, err := st.WorkItem(ctx, host, id); err != nil || held {
			t.Fatalf("WorkItem %d after a prune past retention = held %t, %v; want it deleted", id, held, err)
		}
	}
}
