package main

import (
	"context"
	"errors"
	"log/slog"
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
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	inboxLogin      = "owner@example.com"
	inboxOtherLogin = "other@example.com"
	inboxDevice     = "device-1"
	inboxItem       = "alert-1"
	inboxHost       = "controller"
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

// clientInboxSocket builds the client inbox of a sessionHost over st, on clock, rendering items with renderers, and
// serves its handler parts on a sessions.sock of the test's directory until the test ends. It returns the host, whose
// clientQueue queues items, and the socket's path.
func clientInboxSocket(
	t *testing.T,
	st *store.Store,
	clock clientinbox.Clock,
	renderers clientinbox.Renderers,
) (*sessionHost, string) {
	t.Helper()
	host := &sessionHost{}
	host.newClientInbox(st, clock, renderers)
	path := protocol.SessionSocketPath(filepath.Join(t.TempDir(), "orreryd.sock"))
	ln, err := enginehost.Listen(path)
	if err != nil {
		t.Fatalf("listen on sessions socket: %v", err)
	}
	ctx, stop := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() {
		served <- enginehost.ServeWith(ctx, ln, enginehost.ServeConfig{ClientInbox: host.clientInbox})
	}()
	t.Cleanup(func() {
		stop()
		if err := <-served; err != nil {
			t.Errorf("serve sessions socket: %v", err)
		}
	})
	return host, path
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
	ctx := t.Context()
	st := openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	renderers := make(clientinbox.Renderers)
	renderers[clientinbox.ItemAlert] = alertRenderer
	host, sock := clientInboxSocket(t, st, clientinboxtest.NewClock(inboxStart()), renderers)
	devices, inbox := inboxClients(t, sock)
	if _, err := devices.Register(ctx, registerRequest(inboxLogin, inboxDevice)); err != nil {
		t.Fatalf("Register of %s for %s: %v", inboxDevice, inboxLogin, err)
	}
	seq, err := host.clientQueue.Queue(ctx, inboxDevice, clientinbox.ItemAlert, inboxItem)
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

// TestDeviceForgottenByTidy checks that one tidy tick, on a clock past the store's event retention since the device was
// last seen, forgets the device with its unsettled items.
func TestDeviceForgottenByTidy(t *testing.T) {
	ctx := t.Context()
	st := openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	if _, err := st.RegisterDevice(ctx, inboxDevice, inboxLogin, "web", "laptop", inboxStart()); err != nil {
		t.Fatalf("register device %s: %v", inboxDevice, err)
	}
	if _, err := st.QueueDeviceItem(ctx, inboxDevice, "alert", inboxItem, inboxStart()); err != nil {
		t.Fatalf("queue alert for %s: %v", inboxDevice, err)
	}

	clock := clientinboxtest.NewClock(inboxStart())
	clock.Advance(store.EventRetention + time.Minute)
	logger := slog.New(slog.DiscardHandler)
	registry := clientinbox.NewRegistry(st, clock)
	notices := notice.New(inboxHost, nil, clock.Now, logger)

	tidyCtx, stop := context.WithCancel(ctx)
	ticks := make(chan time.Time)
	tidied := startTidy(tidyCtx, st, notices, registry, ticks, logger, true)
	ticks <- clock.Now()
	// The tidy takes this second send only once the first tick's prune and tidy have returned, so the wait is on the
	// tidy's own progress and not on a delay.
	ticks <- clock.Now()
	stop()
	<-tidied

	if _, err := st.Device(ctx, inboxDevice); !errors.Is(err, store.ErrDeviceNotFound) {
		t.Fatalf("device %s after the tidy: err %v, want ErrDeviceNotFound", inboxDevice, err)
	}
	items, err := st.DeviceItems(ctx, inboxDevice, 0, 10)
	if err != nil {
		t.Fatalf("read items of %s: %v", inboxDevice, err)
	}
	if len(items) != 0 {
		t.Fatalf("%d items of forgotten device %s remain, want none", len(items), inboxDevice)
	}
}
