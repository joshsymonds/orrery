package fleetctl_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/proto"

	// The blank import registers the "sqlite3" driver the host_inbox rows are counted with.
	_ "github.com/mattn/go-sqlite3"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// sessionsWork returns the Work of a sessions host-work kind, without an id. A CallHost of it waits within CallTimeout.
func sessionsWork() *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}}
}

// emptyHeartbeat returns the report of a heartbeat with no panes, as a host sends it.
func emptyHeartbeat() *fleetv1.ReportRequest {
	return &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Heartbeat{Heartbeat: &fleetv1.Heartbeat{}}}
}

// startCallHost runs a CallHost of work on paneHost in its own goroutine, and returns the channel its answer comes on.
func startCallHost(ctx context.Context, keeper *fleetctl.Keeper, work *fleetv1.Work) <-chan callAnswer {
	answers := make(chan callAnswer, 1)
	go func() {
		result, err := keeper.CallHost(ctx, paneHost, work)
		answers <- callAnswer{result: result, err: err}
	}()
	return answers
}

// hostRig returns a paneRig over a new store, as newPaneRig does, and the path of that store, which a test counts the
// host_inbox rows of on a connection of its own.
func hostRig(t *testing.T) (*paneRig, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	rig := &paneRig{store: st, timers: make(chan paneTimer, 16), undelivered: make(chan undelivery, 16)}
	rig.keeper = rig.newKeeper()
	return rig, path
}

// inboxRows returns the number of rows of host_inbox in the store at path, counted on a connection of its own.
func inboxRows(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close store connection: %v", err)
		}
	}()
	var rows int
	if err := db.QueryRow("SELECT COUNT(*) FROM host_inbox").Scan(&rows); err != nil {
		t.Fatalf("count host_inbox rows: %v", err)
	}
	return rows
}

// TestHostWorkCallAnswers checks that CallHost gives its host-work Work the id 'h' and a number, sends it on the host's open
// Take within CallTimeout, and answers with the Result the host reports for that id.
func TestHostWorkCallAnswers(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
	answers := startCallHost(t.Context(), rig.keeper, sessionsWork())

	sent := <-works
	if !proto.Equal(sent, withID(sessionsWork(), "h1")) {
		t.Fatalf("sent %v, want the sessions Work under the first host-work id h1", sent)
	}
	if timer := <-rig.timers; timer.duration != fleetctl.CallTimeout {
		t.Fatalf("CallHost's timer = %v, want CallTimeout %v", timer.duration, fleetctl.CallTimeout)
	}
	want := &fleetv1.Result{Id: "h1", Ok: true, Detail: "two sessions"}
	reportFrom(t, rig.keeper, reportOf(want))
	answer := <-answers
	if answer.err != nil {
		t.Fatalf("CallHost: %v", answer.err)
	}
	if !proto.Equal(answer.result, want) {
		t.Fatalf("CallHost answered %v, want the Result %v", answer.result, want)
	}
	endTake(t, cancelTake, takeErr)
}

// TestHostWorkNoTakeUnavailable checks that CallHost refuses at once when its host holds no open Take: it answers with an
// *UnavailableError that names the host and when it was last heard, queues nothing, and starts no timer.
func TestHostWorkNoTakeUnavailable(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	reportFrom(t, rig.keeper, emptyHeartbeat())

	_, err := rig.keeper.CallHost(t.Context(), paneHost, sessionsWork())
	unavailable := unavailableOf(t, err)
	if unavailable.Host != paneHost {
		t.Fatalf("UnavailableError names host %s, want %s", unavailable.Host, paneHost)
	}
	if !unavailable.Heard.Equal(inboxNow()) {
		t.Fatalf("UnavailableError heard = %v, want the heartbeat's %v", unavailable.Heard, inboxNow())
	}
	if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
		t.Fatalf("unsettled after a refused CallHost = %v, want none", ids)
	}
	select {
	case timer := <-rig.timers:
		t.Fatalf("CallHost started a timer of %v, want none", timer.duration)
	default:
	}
}

// TestHostWorkWithdrawnWhenTakeEnds checks that a host-work item is withdrawn when its Take ends before the host answers:
// its CallHost fails with an *UnavailableError, and the host's next Take is never sent the item.
func TestHostWorkWithdrawnWhenTakeEnds(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
	answers := startCallHost(t.Context(), rig.keeper, sessionsWork())
	if got := <-works; got.GetId() != "h1" {
		t.Fatalf("first Take sent %s, want the host-work item h1", got.GetId())
	}
	endTake(t, cancelTake, takeErr)

	unavailable := unavailableOf(t, (<-answers).err)
	if unavailable.Host != paneHost {
		t.Fatalf("UnavailableError names host %s, want %s", unavailable.Host, paneHost)
	}

	// The next Take sends the stored item queued before it, and then the fence queued after that. The host-work item
	// would be sent between the two if it were redelivered.
	nextCtx, cancelNext := context.WithCancel(t.Context())
	t.Cleanup(cancelNext)
	stored := queueUpdate(t, rig.keeper, paneHost, "0001")
	nextWorks, nextDone := runTake(nextCtx, rig.keeper)
	if got := <-nextWorks; got.GetId() != stored {
		t.Fatalf("next Take sent %s, want the stored item %s", got.GetId(), stored)
	}
	fence := queueUpdate(t, rig.keeper, paneHost, "0002")
	if got := <-nextWorks; got.GetId() != fence {
		t.Fatalf("next Take sent %s, want the fence %s: the withdrawn item was redelivered", got.GetId(), fence)
	}
	endTake(t, cancelNext, nextDone)
}

// TestHostWorkNotStored checks that a host-work item is held in the Keeper's memory only: the store's host_inbox gains no
// row when the item is queued, sent, and answered.
func TestHostWorkNotStored(t *testing.T) {
	t.Parallel()
	rig, path := hostRig(t)
	cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
	before := inboxRows(t, path)

	answers := startCallHost(t.Context(), rig.keeper, sessionsWork())
	id := (<-works).GetId()
	if rows := inboxRows(t, path); rows != before {
		t.Fatalf("host_inbox rows while the item is sent = %d, want %d", rows, before)
	}
	reportFrom(t, rig.keeper, reportOf(&fleetv1.Result{Id: id, Ok: true}))
	if answer := <-answers; answer.err != nil {
		t.Fatalf("CallHost: %v", answer.err)
	}
	if rows := inboxRows(t, path); rows != before {
		t.Fatalf("host_inbox rows after the Result = %d, want %d", rows, before)
	}
	endTake(t, cancelTake, takeErr)
}
