package fleetctl_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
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

// queueHeldSend queues a send_text of text in paneHost's inbox through the store, as a controller that has since restarted
// left it. A behind host's Keeper refuses a send, so the store is the only way to hold one for it. It returns the item's id
// in decimal.
func queueHeldSend(t *testing.T, st *store.Store, text string) string {
	t.Helper()
	body, err := proto.Marshal(sendTextWork(text))
	if err != nil {
		t.Fatalf("marshal the held send: %v", err)
	}
	id, err := st.QueueWork(
		t.Context(),
		paneHost,
		fleetv1.WorkKind_WORK_KIND_SEND_TEXT,
		store.WorkOwner{},
		body,
		inboxNow(),
	)
	if err != nil {
		t.Fatalf("QueueWork send_text: %v", err)
	}
	return strconv.FormatInt(id, 10)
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

// TestProtocolSkewUpdatesKeeper checks what the Keeper does with a host whose stored heartbeat reports another protocol
// than ProtocolVersion, a host that is behind. A Take of a behind host sends only its UpdateOrrery, and host work and the
// other items wait. Once its heartbeat reports the controller's protocol, the host is ready and its held items are sent.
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

		// The host work is queued while the host is still ready. A Link starts its timer once it has queued the item, and a
		// CallHost of a sessions item starts none, so receiving the timer shows the item is queued before the heartbeat below.
		startLink(ctx, rig.keeper, attachWork())
		<-rig.timers
		reportFrom(t, rig.keeper, protocolHeartbeat(behindProtocol))
		held := queueHeldSend(t, rig.store, "held")
		update := queueUpdate(t, rig.keeper, paneHost, "1111")
		close(release)
		if got := <-entered; got.GetId() != update {
			t.Fatalf("Work after the behind heartbeat = %s, want the update %s: "+
				"the held send %s and the host work wait", got.GetId(), update, held)
		}
		// A fence queued now is the next Work. Had the held send or the host work been sent, it would come before the fence.
		fence := queueUpdate(t, rig.keeper, paneHost, "2222")
		if got := <-entered; got.GetId() != fence {
			t.Fatalf("Work = %s, want the fence %s: the held send %s or the host work was sent",
				got.GetId(), fence, held)
		}
		if ids := unsettledIDs(t, rig.store); !slices.Equal(ids, []string{marker, held, update, fence}) {
			t.Fatalf("unsettled = %v, want the marker, the held send and both updates still unsettled", ids)
		}
		select {
		case err := <-done:
			t.Fatalf("Take ended with %v, want its stream open", err)
		default:
		}
		endTake(t, cancel, done)
	})

	t.Run("host_work_to_a_behind_host_waits_not_fails", func(t *testing.T) {
		t.Parallel()
		rig := newPaneRig(t)
		reportFrom(t, rig.keeper, protocolHeartbeat(behindProtocol))
		cancelTake, _, takeErr := startOpenTake(t, rig.keeper)

		_, err := rig.keeper.CallHost(t.Context(), paneHost, sessionsWork())
		behind := behindErrorOf(t, err)
		if behind.Host != paneHost || behind.Protocol != behindProtocol {
			t.Fatalf("BehindError = %+v, want host %s at protocol %d", behind, paneHost, behindProtocol)
		}
		if !errors.Is(err, holderhost.ErrUnreachable) {
			t.Fatalf("CallHost error %v does not match holderhost.ErrUnreachable, "+
				"so a host op would fail rather than wait for the host to be ready", err)
		}
		var unavailable *fleetctl.UnavailableError
		if errors.As(err, &unavailable) {
			t.Fatalf("CallHost error %v is a host failure, want the behind error", err)
		}
		want := fmt.Sprintf("fleet protocol %d and the controller speaks %d", behindProtocol, fleetctl.ProtocolVersion)
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("CallHost error %q does not name both protocols, want it to contain %q", err, want)
		}
		_, _, err = rig.keeper.Link(t.Context(), paneHost, attachWork())
		behindErrorOf(t, err)
		if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
			t.Fatalf("unsettled after the refused host work = %v, want nothing queued", ids)
		}
		if len(rig.timers) != 0 {
			t.Fatalf("refused host work started %d timers, want none", len(rig.timers))
		}
		endTake(t, cancelTake, takeErr)

		// With no open Take, a behind host still refuses host work with the behind error.
		_, err = rig.keeper.CallHost(t.Context(), paneHost, sessionsWork())
		behindErrorOf(t, err)
	})

	t.Run("pane_work_to_a_behind_host_is_unavailable", func(t *testing.T) {
		t.Parallel()
		rig := newPaneRig(t)
		reportFrom(t, rig.keeper, protocolHeartbeat(behindProtocol))
		cancelTake, _, takeErr := startOpenTake(t, rig.keeper)

		_, err := rig.keeper.Call(t.Context(), paneHost, screenWork())
		unavailableOf(t, err)
		behindErrorOf(t, err)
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
