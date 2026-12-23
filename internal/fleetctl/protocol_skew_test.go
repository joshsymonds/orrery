package fleetctl_test

import (
	"context"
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

// queueHeld queues work of kind in paneHost's inbox through the store, as a controller that has since restarted left it, so no
// Keeper holds a caller for it. It returns the item's id in decimal.
func queueHeld(t *testing.T, st *store.Store, kind fleetv1.WorkKind, work *fleetv1.Work) string {
	t.Helper()
	body, err := proto.Marshal(work)
	if err != nil {
		t.Fatalf("marshal the held %s: %v", kind, err)
	}
	id, err := st.QueueWork(t.Context(), paneHost, kind, body, inboxNow())
	if err != nil {
		t.Fatalf("QueueWork %s: %v", kind, err)
	}
	return strconv.FormatInt(id, 10)
}

// queueHeldSend queues a send_text of text in paneHost's inbox through the store, as queueHeld does. It returns the item's id in
// decimal.
func queueHeldSend(t *testing.T, st *store.Store, text string) string {
	t.Helper()
	return queueHeld(t, st, fleetv1.WorkKind_WORK_KIND_SEND_TEXT, sendTextWork(text))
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

// steppedTake is a Take of paneHost whose passes the test runs one at a time (see Keeper.StepTake), so what a pass does not send
// is known once the pass returns.
type steppedTake struct {
	pass func(send func(*fleetv1.TakeResponse) error) error
}

// openSteppedTake opens a steppedTake, which ends with the test.
func openSteppedTake(t *testing.T, keeper *fleetctl.Keeper) steppedTake {
	t.Helper()
	pass, end, err := keeper.StepTake(t.Context(), paneHost)
	if err != nil {
		t.Fatalf("StepTake: %v", err)
	}
	t.Cleanup(end)
	return steppedTake{pass: pass}
}

// run runs one pass, and returns the Works it sent, in order.
func (s steppedTake) run(t *testing.T) []*fleetv1.Work {
	t.Helper()
	var sent []*fleetv1.Work
	err := s.pass(func(resp *fleetv1.TakeResponse) error {
		sent = append(sent, resp.GetWork())
		return nil
	})
	if err != nil {
		t.Fatalf("pass: %v", err)
	}
	return sent
}

// workIDs returns the ids of works, in order.
func workIDs(works []*fleetv1.Work) []string {
	ids := make([]string, 0, len(works))
	for _, work := range works {
		ids = append(ids, work.GetId())
	}
	return ids
}

// TestProtocolSkewKeeper checks what the Keeper does with a host that is behind: one whose stored heartbeat reports a protocol
// other than ProtocolVersion. Its Take sends nothing, and its items wait, unrefused. Once its heartbeat reports the controller's
// protocol, the host is ready and its held items are sent.
func TestProtocolSkewKeeper(t *testing.T) {
	t.Parallel()
	t.Run("behind_host_is_sent_nothing", func(t *testing.T) {
		t.Parallel()
		rig := newPaneRig(t)
		reportFrom(t, rig.keeper, protocolHeartbeat(behindProtocol))
		hostWork := queueHeld(t, rig.store, fleetv1.WorkKind_WORK_KIND_SESSIONS, sessionsWork())
		held := queueHeldSend(t, rig.store, "held")
		take := openSteppedTake(t, rig.keeper)
		if sent := take.run(t); len(sent) != 0 {
			t.Fatalf("a behind host was sent %v, want nothing", sent)
		}
		requireStoredItem(t, rig.store, hostWork, fleetv1.WorkKind_WORK_KIND_SESSIONS, false)
		requireStoredItem(t, rig.store, held, fleetv1.WorkKind_WORK_KIND_SEND_TEXT, false)

		reportFrom(t, rig.keeper, protocolHeartbeat(fleetctl.ProtocolVersion))
		if got, want := workIDs(take.run(t)), []string{hostWork, held}; !slices.Equal(got, want) {
			t.Fatalf("sent after the match = %v, want the held items %v in order", got, want)
		}
	})

	t.Run("call_to_a_behind_host_waits_not_fails", func(t *testing.T) {
		t.Parallel()
		rig := newDurableRig(t)
		keeper := rig.newKeeper()
		reportFrom(t, keeper, protocolHeartbeat(behindProtocol))
		take := openSteppedTake(t, keeper)
		clearQueued(rig.clock)
		answers := startCallHost(t.Context(), keeper, sessionsWork())
		awaitQueued(rig.clock, keeper)
		if sent := take.run(t); len(sent) != 0 {
			t.Fatalf("a behind host was sent %v, want the call to wait", sent)
		}

		// Once the host reports the controller's protocol, the call is sent, and it is answered with its Result, not refused.
		reportFrom(t, keeper, protocolHeartbeat(fleetctl.ProtocolVersion))
		sent := take.run(t)
		if len(sent) != 1 || sent[0].GetSessions() == nil {
			t.Fatalf("sent after the match = %v, want the call", sent)
		}
		want := &fleetv1.Result{Id: sent[0].GetId(), Ok: true, Detail: "two sessions"}
		reportFrom(t, keeper, reportOf(want))
		if answer := <-answers; answer.err != nil || !proto.Equal(answer.result, want) {
			t.Fatalf("CallHost = %v, %v, want the Result %v, not a refusal", answer.result, answer.err, want)
		}
	})

	t.Run("pane_work_to_a_behind_host_waits_queued", func(t *testing.T) {
		t.Parallel()
		rig := newDurableRig(t)
		keeper := rig.newKeeper()
		reportFrom(t, keeper, protocolHeartbeat(behindProtocol))
		take := openSteppedTake(t, keeper)
		clearQueued(rig.clock)
		ctx, leave := context.WithCancel(t.Context())
		defer leave()
		calls := startCall(ctx, keeper, screenWork())
		awaitQueued(rig.clock, keeper)
		sends := startSend(ctx, keeper, sendTextWork("hi"))
		awaitQueued(rig.clock, keeper)
		watches := startWatch(ctx, keeper, func(*orreryv1.WatchConversationResponse) error { return nil })
		awaitQueued(rig.clock, keeper)

		if sent := take.run(t); len(sent) != 0 {
			t.Fatalf("a behind host was sent %v, want the call, the send and the watch to wait", sent)
		}
		select {
		case answer := <-calls:
			t.Fatalf("Call to a behind host answered %v, %v, want it to wait", answer.result, answer.err)
		case answer := <-sends:
			t.Fatalf("Send to a behind host answered %+v, want it to wait", answer)
		case err := <-watches:
			t.Fatalf("Watch to a behind host ended with %v, want it to wait", err)
		default:
		}

		// Once the host reports the controller's protocol, the three are sent in the order they were queued. The call is
		// answered with the Result its host gives, not refused.
		reportFrom(t, keeper, protocolHeartbeat(fleetctl.ProtocolVersion))
		sent := take.run(t)
		if len(sent) != 3 || sent[0].GetScreen() == nil || sent[1].GetSendText() == nil ||
			sent[2].GetWatchConversation() == nil {
			t.Fatalf("sent after the match = %v, want the call, the send and the watch", sent)
		}
		want := &fleetv1.Result{Id: sent[0].GetId(), Ok: true, Detail: "two sessions"}
		reportFrom(t, keeper, reportOf(want))
		if answer := <-calls; answer.err != nil || !proto.Equal(answer.result, want) {
			t.Fatalf("Call = %v, %v, want the Result %v, not a refusal", answer.result, answer.err, want)
		}
		leave()
		if answer := <-sends; answer.err != nil || !answer.queued {
			t.Fatalf("Send = queued %v, error %v, want queued with no error once its caller left",
				answer.queued, answer.err)
		}
		if err := <-watches; err != nil {
			t.Fatalf("Watch = %v, want nil once its caller left", err)
		}
	})

	t.Run("ready_when_protocol_matches", func(t *testing.T) {
		t.Parallel()
		rig := newPaneRig(t)
		reportFrom(t, rig.keeper, protocolHeartbeat(behindProtocol))
		opened := make(chan string, 2)
		rig.keeper.OnReady(func(host string) { opened <- host })
		held := queueHeldSend(t, rig.store, "held")
		take := openSteppedTake(t, rig.keeper)
		ready, changed := rig.keeper.Ready(paneHost)
		if ready {
			t.Fatal("Ready = true for a behind host, want false")
		}
		if sent := take.run(t); len(sent) != 0 {
			t.Fatalf("a behind host was sent %v, want nothing", sent)
		}
		select {
		case <-changed:
			t.Fatal("Ready's channel closed while the host is behind")
		default:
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
		if got := workIDs(take.run(t)); !slices.Equal(got, []string{held}) {
			t.Fatalf("sent after the match = %v, want the held send %s", got, held)
		}
		if ready, _ := rig.keeper.Ready(paneHost); !ready {
			t.Fatal("Ready = false once the host matched, want true")
		}
	})
}

// TestBehindHostTakeStaysOpen checks that a running Take of a behind host keeps its stream open while its items wait, and sends
// them on that same stream once the host's heartbeat reports the controller's protocol.
func TestBehindHostTakeStaysOpen(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	cancel, works, done := startOpenTake(t, rig.keeper)
	reportFrom(t, rig.keeper, protocolHeartbeat(behindProtocol))
	held := queueHeldSend(t, rig.store, "held")
	reportFrom(t, rig.keeper, protocolHeartbeat(fleetctl.ProtocolVersion))
	select {
	case got := <-works:
		if got.GetId() != held {
			t.Fatalf("Work after the match = %s, want the held send %s", got.GetId(), held)
		}
	case err := <-done:
		t.Fatalf("Take ended with %v, want its stream open", err)
	}
	endTake(t, cancel, done)
}

// TestFleetR1_ClaimedBatchDowngrade changes protocol during the first send of a claimed batch, then restores compatibility on the
// same Take. The rest of the batch waits while the host is behind, and is then sent once, in order.
func TestFleetR1_ClaimedBatchDowngrade(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	first := queueMarker(t, rig.keeper, paneHost, "%1")
	follow := queueHeld(t, rig.store, fleetv1.WorkKind_WORK_KIND_FOLLOW, followWork("synthetic-session"))
	send := queueHeldSend(t, rig.store, "queued before downgrade")
	take := openSteppedTake(t, rig.keeper)

	var sent []string
	err := take.pass(func(resp *fleetv1.TakeResponse) error {
		sent = append(sent, resp.GetWork().GetId())
		if len(sent) == 1 {
			reportFrom(t, rig.keeper, protocolHeartbeat(behindProtocol))
		}
		return nil
	})
	if err != nil || !slices.Equal(sent, []string{first}) {
		t.Fatalf("downgraded pass sent %v, %v, want only the first item %s", sent, err, first)
	}
	items, err := rig.store.UnsettledWork(t.Context(), paneHost)
	if err != nil || !slices.Equal(idsOf(items), []string{first, follow, send}) {
		t.Fatalf("unsettled = %v, %v, want %s %s %s", idsOf(items), err, first, follow, send)
	}
	for _, item := range items {
		if item.Taken.IsZero() {
			t.Fatalf("item %d was not claimed with the batch", item.ID)
		}
	}
	if again := take.run(t); len(again) != 0 {
		t.Fatalf("a pass while behind sent %v, want nothing", again)
	}

	reportFrom(t, rig.keeper, protocolHeartbeat(fleetctl.ProtocolVersion))
	if got, want := workIDs(take.run(t)), []string{follow, send}; !slices.Equal(got, want) {
		t.Fatalf("resumed ids = %v, want %v in order", got, want)
	}
	// The resumed items stay unsettled, and another pass of the same Take sends neither again.
	if again := take.run(t); len(again) != 0 {
		t.Fatalf("a pass after the resumption sent %v again", again)
	}
}
