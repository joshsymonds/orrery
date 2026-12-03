package fleetctl_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// behindProtocol is the fleet protocol of a host that an older build runs: one that is not ProtocolVersion.
const behindProtocol = fleetctl.ProtocolVersion - 1

// protocolHeartbeat returns the report of a heartbeat that speaks protocol, as a host sends it.
func protocolHeartbeat(protocol uint32) *fleetv1.ReportRequest {
	return &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Heartbeat{
		Heartbeat: &fleetv1.Heartbeat{Protocol: protocol},
	}}
}

// attachWork returns the Work of an attach host-work kind, without an id. A Link of it waits for the connection the host
// dials.
func attachWork() *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_Attach{Attach: &fleetv1.Attach{Session: "synthetic-session"}}}
}

// queueHeld queues work of kind in paneHost's inbox through the store, as a controller that has since restarted left it, so no
// Keeper holds a caller for it. It returns the item's id in decimal.
func queueHeld(t *testing.T, st *store.Store, kind fleetv1.WorkKind, work *fleetv1.Work) string {
	t.Helper()
	body, err := proto.Marshal(work)
	if err != nil {
		t.Fatalf("marshal the held %s: %v", kind, err)
	}
	id, err := st.QueueWork(t.Context(), paneHost, kind, store.WorkOwner{}, body, inboxNow())
	if err != nil {
		t.Fatalf("QueueWork %s: %v", kind, err)
	}
	return strconv.FormatInt(id, 10)
}

// queueHeldSend queues a send_text of text in paneHost's inbox through the store, as queueHeld does. A behind host's Keeper refuses
// a pane send, so the store is the only way to hold one for it. It returns the item's id in decimal.
func queueHeldSend(t *testing.T, st *store.Store, text string) string {
	t.Helper()
	return queueHeld(t, st, fleetv1.WorkKind_WORK_KIND_SEND_TEXT, sendTextWork(text))
}

// behindErrorOf returns the *BehindError that err is, and fails the test when err is not one.
func behindErrorOf(t *testing.T, err error) *fleetctl.BehindError {
	t.Helper()
	var behind *fleetctl.BehindError
	if !errors.As(err, &behind) {
		t.Fatalf("error = %v, want a *BehindError", err)
	}
	return behind
}

// clearQueued discards the signals the clock has taken since the test last cleared them, so that awaitQueued waits for the next
// item the Keeper queues.
func clearQueued(clock *durableClock) {
	for len(clock.queued) > 0 {
		<-clock.queued
	}
}

// awaitQueued returns once the Keeper has queued an item and stored it. The clock is read under the Keeper's lock as an item is
// queued, and Ready takes that lock, so Ready returns only after the item's store write has ended.
func awaitQueued(clock *durableClock, keeper *fleetctl.Keeper) {
	<-clock.queued
	_, _ = keeper.Ready(paneHost)
}

// TestProtocolSkewUpdatesKeeper checks what the Keeper does with a host whose stored heartbeat reports another protocol
// than ProtocolVersion, a host that is behind. A Take of a behind host sends only its UpdateOrrery, and host work and the
// other items wait, unrefused. Once its heartbeat reports the controller's protocol, the host is ready and its held items are
// sent.
func TestProtocolSkewUpdatesKeeper(t *testing.T) {
	t.Parallel()
	t.Run("behind_host_is_sent_only_its_update", func(t *testing.T) {
		t.Parallel()
		rig := newPaneRig(t)
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		marker := queueUpdate(t, rig.keeper, paneHost, "0000")
		// The Take's send blocks until the test releases it, so the test decides when the Take's pass has read the inbox.
		entered := make(chan *fleetv1.Work, 8)
		release := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			done <- rig.keeper.Take(ctx, paneHost, func(resp *fleetv1.TakeResponse) error {
				entered <- resp.GetWork()
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
		}()
		if got := <-entered; got.GetId() != marker {
			t.Fatalf("first Work = %s, want the marker update %s", got.GetId(), marker)
		}

		// The host work is stored while the host is still ready. It is an item of a sessions kind that no caller waits for, stored
		// through the store, which is synchronous, so the item is in place before the heartbeat below.
		hostWork := queueHeld(t, rig.store, fleetv1.WorkKind_WORK_KIND_SESSIONS, sessionsWork())
		reportFrom(t, rig.keeper, protocolHeartbeat(behindProtocol))
		held := queueHeldSend(t, rig.store, "held")
		update := queueUpdate(t, rig.keeper, paneHost, "1111")
		close(release)
		if got := <-entered; got.GetId() != update {
			t.Fatalf("Work after the behind heartbeat = %s, want the update %s: "+
				"the held send %s and the host work %s wait", got.GetId(), update, held, hostWork)
		}
		// A fence queued now is the next Work. Had the held send or the host work been sent, it would come before the fence.
		fence := queueUpdate(t, rig.keeper, paneHost, "2222")
		if got := <-entered; got.GetId() != fence {
			t.Fatalf("Work = %s, want the fence %s: the held send %s or the host work %s was sent",
				got.GetId(), fence, held, hostWork)
		}
		if ids := unsettledIDs(t, rig.store); !slices.Equal(ids, []string{marker, hostWork, held, update, fence}) {
			t.Fatalf("unsettled = %v, want the marker, the host work, the held send and both updates still unsettled",
				ids)
		}
		select {
		case err := <-done:
			t.Fatalf("Take ended with %v, want its stream open", err)
		default:
		}
		endTake(t, cancel, done)
	})

	t.Run("call_to_a_behind_host_waits_not_fails", func(t *testing.T) {
		t.Parallel()
		rig := newDurableRig(t)
		keeper := rig.newKeeper()
		reportFrom(t, keeper, protocolHeartbeat(behindProtocol))
		cancelTake, works, takeErr := startOpenTake(t, keeper)
		clearQueued(rig.clock)
		answers := startCallHost(t.Context(), keeper, sessionsWork())
		awaitQueued(rig.clock, keeper)

		// The behind host's Take sends only updates. The call's item is stored before the fence is queued, so a Take that sent the
		// call would send it before the fence.
		fence := queueUpdate(t, keeper, paneHost, "1111")
		if got := <-works; got.GetId() != fence {
			t.Fatalf("Work = %s, want the fence %s: the call to the behind host was sent", got.GetId(), fence)
		}

		// Once the host reports the controller's protocol, the call is sent, and it is answered with its Result, not refused.
		reportFrom(t, keeper, protocolHeartbeat(fleetctl.ProtocolVersion))
		sent := receiveWork(t, works, answers)
		want := &fleetv1.Result{Id: sent.GetId(), Ok: true, Detail: "two sessions"}
		reportFrom(t, keeper, reportOf(want))
		if answer := <-answers; answer.err != nil || !proto.Equal(answer.result, want) {
			t.Fatalf("CallHost = %v, %v, want the Result %v, not a refusal", answer.result, answer.err, want)
		}
		endTake(t, cancelTake, takeErr)
	})

	t.Run("link_to_a_behind_host_waits_not_fails", func(t *testing.T) {
		t.Parallel()
		rig := newDurableRig(t)
		keeper := rig.newKeeper()
		reportFrom(t, keeper, protocolHeartbeat(behindProtocol))
		cancelTake, works, takeErr := startOpenTake(t, keeper)
		clearQueued(rig.clock)
		answers := startLink(t.Context(), keeper, attachWork())
		awaitQueued(rig.clock, keeper)

		// As in the call's subtest, the link's item is stored before the fence is queued, so the fence is the first Work sent.
		fence := queueUpdate(t, keeper, paneHost, "1111")
		if got := <-works; got.GetId() != fence {
			t.Fatalf("Work = %s, want the fence %s: the link to the behind host was sent", got.GetId(), fence)
		}

		// Once the host reports the controller's protocol, the link is sent, and the Link is answered with the Result the host
		// gives, not with a behind error.
		reportFrom(t, keeper, protocolHeartbeat(fleetctl.ProtocolVersion))
		sent := receiveWork(t, works, answers)
		failed := &fleetv1.Result{Id: sent.GetId(), Ok: false, Detail: "no holder", Code: "failed"}
		reportFrom(t, keeper, reportOf(failed))
		answer := <-answers
		var behind *fleetctl.BehindError
		if errors.As(answer.err, &behind) || answer.err == nil {
			t.Fatalf("Link = %v, want the failed Result as its error, not a behind error", answer.err)
		}
		endTake(t, cancelTake, takeErr)
	})

	t.Run("pane_work_to_a_behind_host_is_unavailable", func(t *testing.T) {
		t.Parallel()
		rig := newPaneRig(t)
		reportFrom(t, rig.keeper, protocolHeartbeat(behindProtocol))
		cancelTake, _, takeErr := startOpenTake(t, rig.keeper)

		_, err := rig.keeper.Call(t.Context(), paneHost, screenWork())
		unavailableOf(t, err)
		if behind := behindErrorOf(t, err); behind.Host != paneHost || behind.Protocol != behindProtocol {
			t.Fatalf("BehindError = %+v, want host %s at protocol %d", behind, paneHost, behindProtocol)
		}
		id, queued, _, err := rig.keeper.Send(t.Context(), paneHost, sendTextWork("hi"))
		unavailableOf(t, err)
		if id != "" || queued {
			t.Fatalf("Send to a behind host = id %q, queued %v, want nothing queued", id, queued)
		}
		err = rig.keeper.Watch(t.Context(), paneHost, watchRequest(), func(*orreryv1.WatchConversationResponse) error {
			return nil
		})
		unavailableOf(t, err)
		behindErrorOf(t, err)
		if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
			t.Fatalf("unsettled after the refused pane work = %v, want nothing queued", ids)
		}
		endTake(t, cancelTake, takeErr)
	})

	t.Run("ready_when_protocol_matches", func(t *testing.T) {
		t.Parallel()
		rig := newPaneRig(t)
		reportFrom(t, rig.keeper, protocolHeartbeat(behindProtocol))
		opened := make(chan string, 2)
		rig.keeper.OnReady(func(host string) { opened <- host })
		update := queueUpdate(t, rig.keeper, paneHost, "1111")
		held := queueHeldSend(t, rig.store, "held")
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		works, done := runTake(ctx, rig.keeper)
		// The update is the Take's first Work, so the Take is open and behind when Ready is asked below.
		if got := <-works; got.GetId() != update {
			t.Fatalf("first Work = %s, want the update %s", got.GetId(), update)
		}
		ready, changed := rig.keeper.Ready(paneHost)
		if ready {
			t.Fatal("Ready = true for a behind host, want false")
		}
		select {
		case <-changed:
			t.Fatal("Ready's channel closed while the host is behind")
		default:
		}
		if len(opened) != 0 {
			t.Fatal("OnReady was called while the host is behind")
		}

		reportFrom(t, rig.keeper, protocolHeartbeat(fleetctl.ProtocolVersion))
		select {
		case <-changed:
		default:
			t.Fatal("Ready's channel did not close when the host's heartbeat matched the controller's protocol")
		}
		select {
		case host := <-opened:
			if host != paneHost {
				t.Fatalf("OnReady called with %q, want %s", host, paneHost)
			}
		default:
			t.Fatal("OnReady was not called when the host's heartbeat matched the controller's protocol")
		}
		if got := <-works; got.GetId() != held {
			t.Fatalf("Work after the match = %s, want the held send %s", got.GetId(), held)
		}
		if ready, _ := rig.keeper.Ready(paneHost); !ready {
			t.Fatal("Ready = false once the host matched, want true")
		}
		endTake(t, cancel, done)
	})
}
