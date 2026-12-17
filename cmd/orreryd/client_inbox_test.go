package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clientinbox/clientinboxtest"
	"github.com/joshsymonds/orrery/internal/enginehost"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	enginev1connect "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	inboxLogin      = "owner@example.com"
	inboxOtherLogin = "other@example.com"
	inboxDevice     = "device-1"
	inboxItem       = "alert-1"
)

// inboxStart is the time the client inbox tests' clock starts at, which the device and its items are stored at.
func inboxStart() time.Time {
	return time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC)
}

// alertRenderer renders an alert item as an alert whose id is the item's name.
func alertRenderer(_ context.Context, item clientinbox.Item) (*orreryv1.InboxTakeResponse, error) {
	return &orreryv1.InboxTakeResponse{Item: &orreryv1.InboxTakeResponse_Alert{
		Alert: &orreryv1.Alert{Id: item.Item},
	}}, nil
}

// clientInboxSocket builds the client inbox over st with newClientInbox, the constructor serve uses, on clock, rendering
// items with renderers, and serves its handler parts on a sessions.sock of the test's directory until the test ends. It
// returns the queue that queues items, and the socket's path.
func clientInboxSocket(
	t *testing.T,
	st *store.Store,
	clock clientinbox.Clock,
	renderers clientinbox.Renderers,
) (*clientinbox.DeviceQueue, string) {
	t.Helper()
	clients := newClientInbox(st, clock, renderers)
	return clients.queue, serveSessionsSock(t, clients.handlers)
}

// serveSessionsSock serves handlers on a sessions.sock of the test's directory until the test ends, and returns the
// socket's path. The handler parts are read as each call comes, so a part set before a call is served.
func serveSessionsSock(t *testing.T, handlers *clientinbox.Handlers) string {
	t.Helper()
	path := protocol.SessionSocketPath(filepath.Join(t.TempDir(), "orreryd.sock"))
	ln, err := enginehost.Listen(path)
	if err != nil {
		t.Fatalf("listen on sessions socket: %v", err)
	}
	ctx, stop := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() {
		served <- enginehost.ServeWith(ctx, ln, enginehost.ServeConfig{ClientInbox: handlers})
	}()
	t.Cleanup(func() {
		stop()
		if err := <-served; err != nil {
			t.Errorf("serve sessions socket: %v", err)
		}
	})
	return path
}

// inboxClients returns the Devices and Inbox clients of the sessions socket at path.
func inboxClients(t *testing.T, path string) (enginev1connect.DevicesClient, enginev1connect.InboxClient) {
	t.Helper()
	httpClient := cronWiringHTTP(t, path)
	return enginev1connect.NewDevicesClient(httpClient, "http://devices.invalid"),
		enginev1connect.NewInboxClient(httpClient, "http://inbox.invalid")
}

// registerRequest is the sessions socket's Register call that records device id as a web device for login.
func registerRequest(login, id string) *connect.Request[enginev1.DevicesRegisterRequest] {
	return connect.NewRequest(&enginev1.DevicesRegisterRequest{
		Login:  login,
		Device: id,
		Request: &orreryv1.DevicesRegisterRequest{
			Id: id, Kind: orreryv1.DeviceKind_DEVICE_KIND_WEB, Name: "laptop",
		},
	})
}

// TestDeviceRegisterThroughSessionsSock checks that Devices.Register over the sessions socket stores the device under
// the login it names, and that another login's Register of the same id is refused as permission_denied, which changes
// nothing.
func TestDeviceRegisterThroughSessionsSock(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	_, sock := clientInboxSocket(t, st, clientinboxtest.NewClock(inboxStart()), make(clientinbox.Renderers))
	devices, _ := inboxClients(t, sock)

	if _, err := devices.Register(ctx, registerRequest(inboxLogin, inboxDevice)); err != nil {
		t.Fatalf("Register of %s for %s: %v", inboxDevice, inboxLogin, err)
	}
	stored, err := st.Device(ctx, inboxDevice)
	if err != nil {
		t.Fatalf("read device %s: %v", inboxDevice, err)
	}
	if stored.User != inboxLogin {
		t.Fatalf("device %s user = %q, want %q", inboxDevice, stored.User, inboxLogin)
	}

	_, err = devices.Register(ctx, registerRequest(inboxOtherLogin, inboxDevice))
	if err == nil {
		t.Fatalf("Register of %s for %s was accepted, want permission_denied", inboxDevice, inboxOtherLogin)
	}
	if code := connect.CodeOf(err); code != connect.CodePermissionDenied {
		t.Fatalf("Register of %s for %s: code %v, want %v",
			inboxDevice, inboxOtherLogin, code, connect.CodePermissionDenied)
	}
	stored, err = st.Device(ctx, inboxDevice)
	if err != nil {
		t.Fatalf("read device %s after the refusal: %v", inboxDevice, err)
	}
	if stored.User != inboxLogin {
		t.Fatalf("device %s user after the refusal = %q, want %q", inboxDevice, stored.User, inboxLogin)
	}
}

// TestDeviceInboxTakeThroughSessionsSock checks that Inbox.Take over the sessions socket sends an item queued for the
// device, and that Inbox.Ack through the item's sequence number settles it.
func TestDeviceInboxTakeThroughSessionsSock(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	renderers := make(clientinbox.Renderers)
	renderers[clientinbox.ItemAlert] = alertRenderer
	queue, sock := clientInboxSocket(t, st, clientinboxtest.NewClock(inboxStart()), renderers)
	devices, inbox := inboxClients(t, sock)
	if _, err := devices.Register(ctx, registerRequest(inboxLogin, inboxDevice)); err != nil {
		t.Fatalf("Register of %s for %s: %v", inboxDevice, inboxLogin, err)
	}
	// An older delivery receipt must not strand the alert behind it on every reconnect.
	msg := store.ClientMessage{
		ID: "sent-message", Device: inboxDevice, DeviceSeq: 1, Kind: "say", Target: "session:test",
		Body: []byte("{}"), Received: inboxStart().Unix(), State: "delivered", StateAt: inboxStart().Unix(),
	}
	if _, _, err := st.StoreClientMessage(ctx, msg); err != nil {
		t.Fatal(err)
	}
	receiptSeq, err := queue.Queue(ctx, inboxDevice, clientinbox.ItemReceipt, msg.ID)
	if err != nil {
		t.Fatal(err)
	}
	seq, err := queue.Queue(ctx, inboxDevice, clientinbox.ItemAlert, inboxItem)
	if err != nil {
		t.Fatalf("queue alert for %s: %v", inboxDevice, err)
	}

	takeCtx, endTake := context.WithCancel(ctx)
	defer endTake()
	take, err := inbox.Take(takeCtx, connect.NewRequest(&enginev1.InboxTakeRequest{
		Login: inboxLogin, Device: inboxDevice, Request: &orreryv1.InboxTakeRequest{},
	}))
	if err != nil {
		t.Fatalf("Take for %s: %v", inboxDevice, err)
	}
	if !take.Receive() {
		t.Fatalf("Take sent no item: %v", take.Err())
	}
	first := take.Msg().GetResponse()
	if first.GetSeq() != receiptSeq || first.GetReceipt().GetId() != msg.ID ||
		first.GetReceipt().GetState() != orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED {
		t.Fatalf("first item = %v, want receipt at %d", first, receiptSeq)
	}
	if !take.Receive() {
		t.Fatalf("missing alert after receipt: %v", take.Err())
	}
	sent := take.Msg().GetResponse()
	if sent.GetSeq() != seq || sent.GetAlert().GetId() != inboxItem {
		t.Fatalf("Take sent seq %d alert %q, want seq %d alert %q",
			sent.GetSeq(), sent.GetAlert().GetId(), seq, inboxItem)
	}

	ack := connect.NewRequest(&enginev1.InboxAckRequest{
		Login: inboxLogin, Device: inboxDevice, Request: &orreryv1.InboxAckRequest{Through: seq},
	})
	if _, err := inbox.Ack(ctx, ack); err != nil {
		t.Fatalf("Ack through %d for %s: %v", seq, inboxDevice, err)
	}
	unsettled, err := st.DeviceItems(ctx, inboxDevice, 0, 10)
	if err != nil {
		t.Fatalf("read items of %s: %v", inboxDevice, err)
	}
	if len(unsettled) != 0 {
		t.Fatalf("after Ack through %d, %d items of %s are unsettled, want none", seq, len(unsettled), inboxDevice)
	}
}
