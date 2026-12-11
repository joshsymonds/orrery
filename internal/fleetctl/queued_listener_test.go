package fleetctl_test

import (
	"context"
	"slices"
	"strconv"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// queuedItem is one call of the hook OnQueued sets: the host and the store id of the item the Keeper queued.
type queuedItem struct {
	host string
	id   int64
}

// listenQueued sets a listener on keeper that sends each call to the returned channel. The channel holds the calls the test
// has not received yet, so the listener never waits on the test.
func listenQueued(keeper *fleetctl.Keeper) <-chan queuedItem {
	told := make(chan queuedItem, 16)
	keeper.OnQueued(func(host string, id int64) {
		told <- queuedItem{host: host, id: id}
	})
	return told
}

// requireUnsettled fails the test unless item is for paneHost and the store's unsettled work of paneHost holds it.
func requireUnsettled(t *testing.T, rig *paneRig, item queuedItem) {
	t.Helper()
	if item.host != paneHost {
		t.Fatalf("listener was told host %s, want %s", item.host, paneHost)
	}
	ids := unsettledIDs(t, rig.store)
	if !slices.Contains(ids, strconv.FormatInt(item.id, 10)) {
		t.Fatalf("listener was told item %d, but its unsettled work = %v", item.id, ids)
	}
}

// takeTold returns the item the listener was told of as the Take sent sent, and fails the test when the listener was told of no
// item. The Keeper calls the listener before it wakes the Take that sends the item, so the call is on the channel by the time
// the Take has sent the item, and the test does not wait for it.
func takeTold(t *testing.T, told <-chan queuedItem, sent *fleetv1.Work) queuedItem {
	t.Helper()
	select {
	case item := <-told:
		if item.id != mustParseID(t, sent.GetId()) {
			t.Fatalf("listener was told item %d, but the Take sent item %s", item.id, sent.GetId())
		}
		return item
	default:
	}
	t.Fatalf("listener was not told of item %s before the Take sent it", sent.GetId())
	return queuedItem{}
}

// TestKeeperQueuedListenerToldOncePerItemAfterStore checks that the listener is told once for each item a host-work call, a
// pane call and a cancel queue, and that the item is already in the store when the listener is told of it.
func TestKeeperQueuedListenerToldOncePerItemAfterStore(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
	told := listenQueued(rig.keeper)

	hostCtx, cancelHostCall := context.WithCancel(t.Context())
	hostAnswers := startCallHost(hostCtx, rig.keeper, sessionsWork())
	hostSent := <-works
	hostItem := takeTold(t, told, hostSent)
	requireUnsettled(t, rig, hostItem)

	paneAnswers := startCall(t.Context(), rig.keeper, screenWork())
	paneSent := <-works
	paneItem := takeTold(t, told, paneSent)
	requireUnsettled(t, rig, paneItem)
	paneID := strconv.FormatInt(paneItem.id, 10)
	reportFrom(t, rig.keeper, reportOf(screenAnswer(paneID)))
	if answer := <-paneAnswers; answer.err != nil {
		t.Fatalf("Call: %v", answer.err)
	}

	cancelHostCall()
	unavailableOf(t, (<-hostAnswers).err)
	cancelSent := <-works
	cancelItem := takeTold(t, told, cancelSent)
	requireUnsettled(t, rig, cancelItem)
	if cancelSent.GetCancel().GetWork() != strconv.FormatInt(hostItem.id, 10) {
		t.Fatalf("cancel names item %s, want the host-work item %d", cancelSent.GetCancel().GetWork(), hostItem.id)
	}
	// Each queue call has returned by now, so a second call for any of the three items would already be on the channel.
	select {
	case extra := <-told:
		t.Fatalf("listener was told %v after its three items, want each item told once", extra)
	default:
	}
	endTake(t, cancelTake, takeErr)
}

// TestKeeperQueuedListenerUnsetChangesNothing checks that with no listener set, a host-work call and a pane call store their
// items and send them as they do without the hook.
func TestKeeperQueuedListenerUnsetChangesNothing(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	cancelTake, works, takeErr := startOpenTake(t, rig.keeper)

	hostAnswers := startCallHost(t.Context(), rig.keeper, sessionsWork())
	hostSent := <-works
	if ids := unsettledIDs(t, rig.store); !slices.Equal(ids, []string{hostSent.GetId()}) {
		t.Fatalf("unsettled while the call waits = %v, want its one item %s", ids, hostSent.GetId())
	}
	reportFrom(t, rig.keeper, reportOf(&fleetv1.Result{Id: hostSent.GetId(), Ok: true, Detail: "two sessions"}))
	if answer := <-hostAnswers; answer.err != nil {
		t.Fatalf("CallHost: %v", answer.err)
	}

	paneAnswers := startCall(t.Context(), rig.keeper, screenWork())
	paneSent := <-works
	if ids := unsettledIDs(t, rig.store); !slices.Equal(ids, []string{paneSent.GetId()}) {
		t.Fatalf("unsettled while the call waits = %v, want its one item %s", ids, paneSent.GetId())
	}
	reportFrom(t, rig.keeper, reportOf(screenAnswer(paneSent.GetId())))
	if answer := <-paneAnswers; answer.err != nil {
		t.Fatalf("Call: %v", answer.err)
	}
	endTake(t, cancelTake, takeErr)
}
