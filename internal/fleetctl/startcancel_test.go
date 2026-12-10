package fleetctl_test

import (
	"context"
	"database/sql"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	// The blank import registers the "sqlite3" driver the stored rows are read with.
	_ "github.com/mattn/go-sqlite3"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// inboxRowCount returns how many host_inbox rows hold the id, read from the store file at path, settled or not.
func inboxRowCount(t *testing.T, path, id string) int {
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
	if err := db.QueryRow("SELECT COUNT(*) FROM host_inbox WHERE id = ?", id).Scan(&rows); err != nil {
		t.Fatalf("count rows of item %s: %v", id, err)
	}
	return rows
}

// TestFleetWorkDurableStartCancelsOrphanedWork checks that a second controller's start cancels the rows a first one left
// unsettled, by whose caller they were: an item no Take has sent is settled canceled on the controller and never sent,
// and an item a Take has sent gets a cancel Work that the second Take sends, and that its Result settles.
func TestFleetWorkDurableStartCancelsOrphanedWork(t *testing.T) {
	t.Parallel()
	rig := newDurableRig(t)
	first := rig.newKeeper()
	queued := make(chan struct{}, 1)
	first.OnQueued(signalQueued(queued))
	takeCtx, cancelTake := context.WithCancel(t.Context())
	works, takeDone := runTake(takeCtx, first)
	// The first Take sends the call and the host work, so they are taken. Their callers are the first controller's, and nothing
	// withdraws them here.
	call := startCall(context.Background(), first, screenWork())
	takenCall := receiveWork(t, works, call)
	sessions := startCallHost(context.Background(), first, sessionsWork())
	takenSessions := receiveWork(t, works, sessions)
	endTake(t, cancelTake, takeDone)

	// With no Take open, the watch and the command are queued and stay untaken. The watch is queued first, so its id is the lower.
	startWatch(context.Background(), first, func(*orreryv1.WatchConversationResponse) error { return nil })
	awaitUnsettled(t, rig.store, queued, 3)
	startCallHost(context.Background(), first, commandWork())
	ids := awaitUnsettled(t, rig.store, queued, 4)
	taken := []string{takenCall.GetId(), takenSessions.GetId()}
	untaken := ids[2:]

	second := rig.newKeeper()
	if err := second.CancelOrphans(t.Context()); err != nil {
		t.Fatalf("CancelOrphans: %v", err)
	}
	for _, id := range untaken {
		if got := storedResult(t, rig.path, id).GetResultCode(); got != fleetv1.ResultCode_RESULT_CODE_CANCELED {
			t.Fatalf("untaken item %s result_code = %v, want RESULT_CODE_CANCELED", id, got)
		}
	}
	if unsettled := unsettledIDs(t, rig.store); slices.ContainsFunc(untaken, func(id string) bool {
		return slices.Contains(unsettled, id)
	}) {
		t.Fatalf("unsettled after the start = %v, want the untaken items %v settled", unsettled, untaken)
	}

	// The second Take sends a cancel of each taken item in id order, and nothing else before them: the untaken items are never
	// sent. A fence queued after the cancels is the next Work.
	secondCtx, cancelSecond := context.WithCancel(t.Context())
	secondWorks, secondDone := runTake(secondCtx, second)
	cancels := make([]*fleetv1.Work, 0, len(taken))
	for _, id := range taken {
		got := <-secondWorks
		if got.GetCancel() == nil || got.GetCancel().GetWork() != id {
			t.Fatalf("Work of the second Take = %v, want a cancel that names the taken item %s", got, id)
		}
		cancels = append(cancels, got)
	}
	fence := queueUpdate(t, second, paneHost, "1111")
	if got := <-secondWorks; got.GetId() != fence {
		t.Fatalf("the Work after the cancels = %s, want the fence %s: an orphaned item was sent", got.GetId(), fence)
	}

	// The cancels' Results settle the taken items they name, so only the fence is left unsettled.
	for _, cancel := range cancels {
		reportFrom(t, second, resultReport(cancel.GetId()))
	}
	if left := unsettledIDs(t, rig.store); !slices.Equal(left, []string{fence}) {
		t.Fatalf("unsettled after the cancels' Results = %v, want only the fence %s", left, fence)
	}
	endTake(t, cancelSecond, secondDone)
}

// TestFleetWorkDurableStartKeepsSendsUpdatesAndDriveWork checks that a start leaves the rows it does not cancel unsettled, and
// that the next Take sends each of them: an UpdateOrrery, a send, and a host-work item a drive owns.
func TestFleetWorkDurableStartKeepsSendsUpdatesAndDriveWork(t *testing.T) {
	t.Parallel()
	rig := newDurableRig(t)
	owner := fleetctl.Owner{Epic: "orrery-0668c87/fleet-durable-messages", Seq: 7}
	first := rig.newKeeper()
	takeCtx, cancelTake := context.WithCancel(t.Context())
	works, takeDone := runTake(takeCtx, first)
	ownedCtx := fleetctl.WithOwner(context.Background(), owner)
	owned := startCallHost(ownedCtx, first, sessionsWork())
	ownedSent := receiveWork(t, works, owned)
	endTake(t, cancelTake, takeDone)

	// With no Take open, the update and the send are queued untaken, and a send to a host with no Take answers queued at once.
	update := queueUpdate(t, first, paneHost, "1111")
	sendID, queued, result, err := first.Send(t.Context(), paneHost, sendTextWork("hi"))
	if err != nil || !queued || result != nil {
		t.Fatalf("Send = queued %v, result %v, error %v, want queued with no result", queued, result, err)
	}
	ids := []string{ownedSent.GetId(), update, sendID}

	second := rig.newKeeper()
	if err := second.CancelOrphans(t.Context()); err != nil {
		t.Fatalf("CancelOrphans: %v", err)
	}
	if unsettled := unsettledIDs(t, rig.store); !slices.Equal(unsettled, ids) {
		t.Fatalf("unsettled after the start = %v, want the kept rows %v and no cancel", unsettled, ids)
	}

	secondCtx, cancelSecond := context.WithCancel(t.Context())
	secondWorks, secondDone := runTake(secondCtx, second)
	if got := <-secondWorks; !proto.Equal(got, withID(sessionsWork(), ids[0])) {
		t.Fatalf("the first Work after the start = %v, want the owned host work under %s", got, ids[0])
	}
	if got := <-secondWorks; got.GetId() != ids[1] || got.GetUpdateOrrery() == nil {
		t.Fatalf("the second Work after the start = %v, want the UpdateOrrery %s", got, ids[1])
	}
	if got := <-secondWorks; !proto.Equal(got, withID(sendTextWork("hi"), ids[2])) {
		t.Fatalf("the third Work after the start = %v, want the send %s", got, ids[2])
	}
	endTake(t, cancelSecond, secondDone)
}

// TestFleetWorkDurableStartResultAfterRestart checks that a row a start keeps unsettled is settled by a Result that arrives
// after the restart: the controller passes the Result on to the owner the row was queued under, since no caller waits for it.
func TestFleetWorkDurableStartResultAfterRestart(t *testing.T) {
	t.Parallel()
	rig := newDurableRig(t)
	owner := fleetctl.Owner{Epic: "orrery-0668c87/fleet-durable-messages", Seq: 7}
	first := rig.newKeeper()
	takeCtx, cancelTake := context.WithCancel(t.Context())
	works, takeDone := runTake(takeCtx, first)
	owned := startCallHost(fleetctl.WithOwner(context.Background(), owner), first, sessionsWork())
	sent := receiveWork(t, works, owned)
	endTake(t, cancelTake, takeDone)

	second := rig.newKeeper()
	if err := second.CancelOrphans(t.Context()); err != nil {
		t.Fatalf("CancelOrphans: %v", err)
	}
	if ids := unsettledIDs(t, rig.store); !slices.Equal(ids, []string{sent.GetId()}) {
		t.Fatalf("unsettled after the start = %v, want the kept owned item %s", ids, sent.GetId())
	}
	result := &fleetv1.Result{Id: sent.GetId(), Ok: true, Detail: "two sessions"}
	reportFrom(t, second, reportOf(result))
	if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
		t.Fatalf("unsettled after the Result = %v, want none", ids)
	}
	select {
	case call := <-rig.owned:
		if call.host != paneHost || call.owner != owner || !proto.Equal(call.result, result) ||
			!proto.Equal(call.work, withID(sessionsWork(), sent.GetId())) {
			t.Fatalf("Owned(%s, %+v, %v, %v), want the Result of the kept owned item",
				call.host, call.owner, call.work, call.result)
		}
	default:
		t.Fatal("Owned was not called for the Result of the kept owned item")
	}
}

// TestFleetWorkDurableStartPrunesWithEvents checks that a row a start cancels is pruned with the events once it is older than
// EventRetention: the prune that the tidy runs deletes the settled row, and the store no longer holds it.
func TestFleetWorkDurableStartPrunesWithEvents(t *testing.T) {
	t.Parallel()
	rig := newDurableRig(t)
	first := rig.newKeeper()
	queued := make(chan struct{}, 1)
	first.OnQueued(signalQueued(queued))
	startCallHost(context.Background(), first, sessionsWork())
	id := awaitUnsettled(t, rig.store, queued, 1)[0]

	second := rig.newKeeper()
	if err := second.CancelOrphans(t.Context()); err != nil {
		t.Fatalf("CancelOrphans: %v", err)
	}
	if got := storedResult(t, rig.path, id).GetResultCode(); got != fleetv1.ResultCode_RESULT_CODE_CANCELED {
		t.Fatalf("the canceled item's result_code = %v, want RESULT_CODE_CANCELED", got)
	}
	if rows := inboxRowCount(t, rig.path, id); rows != 1 {
		t.Fatalf("before the prune the item has %d rows, want 1", rows)
	}

	// The cancel was settled now, so the tidy's prune, EventRetention and an hour later, deletes it. A heartbeat's sync runs no
	// prune, so the test runs the prune the tidy runs on its timer.
	rig.clock.advance(store.EventRetention + time.Hour)
	if err := rig.store.Prune(t.Context(), rig.clock.Now()); err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if rows := inboxRowCount(t, rig.path, id); rows != 0 {
		t.Fatalf("after the prune the item has %d rows, want none: a settled row older than EventRetention is pruned",
			rows)
	}
}
