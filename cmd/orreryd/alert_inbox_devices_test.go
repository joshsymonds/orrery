package main

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/alertinbox/alertinboxtest"
	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clientinbox/clientinboxtest"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/inapp"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/push"
)

// devicesAlertID is the id of the alert TestAlertInboxReachesRegisteredDevice raises.
const devicesAlertID = "synthetic-alert-devices"

// TestAlertInboxReachesRegisteredDevice checks the path an alert takes from the inbox to the devices that Devices.Register
// records, through the sessions socket. A device of the owner takes the alert the inbox raises, with the alert's id; the
// sessions socket's Inbox.List answers the open alert; a seen ack from the owner's second device makes the first device's
// Take send the alert's cleared item; and the alert then leaves Inbox.List. Each step waits on the call or the stream that
// carries it, and no step waits on time.
func TestAlertInboxReachesRegisteredDevice(t *testing.T) {
	ctx := t.Context()
	st := openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	clock := clientinboxtest.NewClock(inboxStart())
	renderers := make(clientinbox.Renderers)
	clients := newClientInbox(st, clock, renderers)
	// The inbox arms a timer only to hold a push for a foreground device's ack or to retry a refused push. The test does
	// neither, so the timer this returns is never armed to fire.
	inbox := alertinbox.New(alertinbox.Config{
		Host: inboxHost, Registry: clients.devices, Queue: clients.queue, Users: st, Store: st,
		Relay: alertinboxtest.NewRelay(), Pages: inapp.NewHub(), Now: clock.Now,
		After: func(time.Duration, func()) func() bool {
			return func() bool { return false }
		},
		Logger: slog.New(slog.DiscardHandler),
	})
	renderAlert := func(ctx context.Context, item clientinbox.Item) (*orreryv1.InboxTakeResponse, error) {
		return inbox.Item(ctx, item.Kind, item.Item)
	}
	renderers[clientinbox.ItemAlert] = renderAlert
	renderers[clientinbox.ItemCleared] = renderAlert
	clients.handlers.SetList(inbox.List)
	clients.handlers.SetAckAlerts(inbox.AckAlerts)
	if err := inbox.Start(ctx); err != nil {
		t.Fatalf("start alert inbox: %v", err)
	}
	t.Cleanup(inbox.Close)
	devices, items := inboxClients(t, serveSessionsSock(t, clients.handlers))

	for _, device := range []string{inboxDeviceA, inboxDeviceB} {
		if _, err := devices.Register(ctx, registerRequest(inboxUser, device)); err != nil {
			t.Fatalf("Register of %s for %s: %v", device, inboxUser, err)
		}
	}

	// The alert is queued before the device's Take opens, as TestDeviceInboxTakeThroughSessionsSock queues its item first:
	// a Take opened before any item waits for one, and the test would then block in that call, since the raise comes
	// from its own goroutine.
	err := inbox.Raise(ctx, alertinbox.Alert{
		ID: devicesAlertID, Key: notice.Key{Host: inboxHost, Pane: inboxPane}, State: "waiting",
		Title: "synthetic title", Body: "synthetic body",
		Push: func(context.Context) (push.Notification, error) {
			return push.Notification{ID: devicesAlertID, Summary: "synthetic summary"}, nil
		},
	}, func() {})
	if err != nil {
		t.Fatalf("raise alert %s: %v", devicesAlertID, err)
	}

	takeCtx, endTake := context.WithCancel(ctx)
	defer endTake()
	take, err := items.Take(takeCtx, connect.NewRequest(&enginev1.InboxTakeRequest{
		Login: inboxUser, Device: inboxDeviceA, Request: &orreryv1.InboxTakeRequest{},
	}))
	if err != nil {
		t.Fatalf("Take for %s: %v", inboxDeviceA, err)
	}

	if !take.Receive() {
		t.Fatalf("Take of %s sent no item: %v", inboxDeviceA, take.Err())
	}
	if got := take.Msg().GetResponse().GetAlert().GetId(); got != devicesAlertID {
		t.Fatalf("Take of %s sent alert %q, want %q", inboxDeviceA, got, devicesAlertID)
	}

	listed, err := items.List(ctx, connect.NewRequest(&enginev1.InboxListRequest{
		Login: inboxUser, Device: inboxDeviceA, Request: &orreryv1.InboxListRequest{},
	}))
	if err != nil {
		t.Fatalf("List for %s: %v", inboxDeviceA, err)
	}
	if got := listed.Msg.GetResponse().GetAlerts(); len(got) != 1 || got[0].GetId() != devicesAlertID {
		t.Fatalf("List answered %v, want the open alert %q", got, devicesAlertID)
	}

	// ack sends device's ack of the alert in state. A device gets the cleared item of an alert only once it has acked
	// the alert, delivered or seen, so the first device acks the alert it took before the second device clears it.
	ack := func(device string, state orreryv1.AlertAckState) {
		t.Helper()
		if _, err := items.Ack(ctx, connect.NewRequest(&enginev1.InboxAckRequest{
			Login: inboxUser, Device: device, Request: &orreryv1.InboxAckRequest{
				Alerts: []*orreryv1.AlertAck{{AlertId: devicesAlertID, State: state}},
			},
		})); err != nil {
			t.Fatalf("%v ack of %s from %s: %v", state, devicesAlertID, device, err)
		}
	}
	ack(inboxDeviceA, orreryv1.AlertAckState_ALERT_ACK_STATE_DELIVERED)
	ack(inboxDeviceB, orreryv1.AlertAckState_ALERT_ACK_STATE_SEEN)

	if !take.Receive() {
		t.Fatalf("Take of %s sent no cleared item: %v", inboxDeviceA, take.Err())
	}
	if got := take.Msg().GetResponse().GetCleared().GetId(); got != devicesAlertID {
		t.Fatalf("Take of %s sent cleared alert %q, want %q", inboxDeviceA, got, devicesAlertID)
	}

	listed, err = items.List(ctx, connect.NewRequest(&enginev1.InboxListRequest{
		Login: inboxUser, Device: inboxDeviceA, Request: &orreryv1.InboxListRequest{},
	}))
	if err != nil {
		t.Fatalf("List for %s after the clear: %v", inboxDeviceA, err)
	}
	if got := listed.Msg.GetResponse().GetAlerts(); len(got) != 0 {
		t.Fatalf("List after the clear answered %v, want no alert", got)
	}
}
