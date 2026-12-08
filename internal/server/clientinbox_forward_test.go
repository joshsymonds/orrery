package server_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/server"
)

const (
	// syntheticDevice is the device the client header names in the Push, Take, Ack and Presence tests.
	syntheticDevice = "synthetic-device-a"
	// registeredDevice is the device Devices.Register names in its request, and the device it attaches a stored
	// endpoint to.
	registeredDevice = "synthetic-device-b"
)

// fakeDevicesEngine is a recording orreryd Devices. Register answers the device its request names, for the login it
// was called for. Report answers nothing. Each call is recorded.
type fakeDevicesEngine struct {
	enginev1connect.UnimplementedDevicesHandler
	mu        sync.Mutex
	registers []*enginev1.DevicesRegisterRequest
	reports   []*enginev1.DevicesReportRequest
}

// Register records req and answers the device it names.
func (f *fakeDevicesEngine) Register(
	_ context.Context,
	req *connect.Request[enginev1.DevicesRegisterRequest],
) (*connect.Response[enginev1.DevicesRegisterResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.registers = append(f.registers, req.Msg)
	return connect.NewResponse(&enginev1.DevicesRegisterResponse{Response: &orreryv1.DevicesRegisterResponse{
		Device: &orreryv1.Device{Id: req.Msg.GetRequest().GetId(), User: req.Msg.GetLogin()},
	}}), nil
}

// Report records req.
func (f *fakeDevicesEngine) Report(
	_ context.Context,
	req *connect.Request[enginev1.DevicesReportRequest],
) (*connect.Response[enginev1.DevicesReportResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reports = append(f.reports, req.Msg)
	return connect.NewResponse(&enginev1.DevicesReportResponse{}), nil
}

// registered returns the Devices.Register requests the fake has received, in order.
func (f *fakeDevicesEngine) registered() []*enginev1.DevicesRegisterRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.registers)
}

// reported returns the Devices.Report requests the fake has received, in order.
func (f *fakeDevicesEngine) reported() []*enginev1.DevicesReportRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.reports)
}

// fakeInboxEngine is a recording orreryd Inbox. Take records its request, sends its items in order and ends. List
// records its request and answers syntheticAlerts. Ack records its request. Send records its request and answers what
// answerSend set. Each call is recorded.
type fakeInboxEngine struct {
	enginev1connect.UnimplementedInboxHandler
	items      []*enginev1.InboxTakeResponse
	mu         sync.Mutex
	takes      []*enginev1.InboxTakeRequest
	lists      []*enginev1.InboxListRequest
	acks       []*enginev1.InboxAckRequest
	sends      []*enginev1.InboxSendRequest
	sendAnswer *enginev1.InboxSendResponse
	sendErr    error
}

// syntheticAlerts returns the two open alerts that fakeInboxEngine's List answers, in order.
func syntheticAlerts() []*orreryv1.Alert {
	return []*orreryv1.Alert{{Id: "synthetic-alert-a"}, {Id: "synthetic-alert-b"}}
}

// List records req and answers the fake's alerts, in order.
func (f *fakeInboxEngine) List(
	_ context.Context,
	req *connect.Request[enginev1.InboxListRequest],
) (*connect.Response[enginev1.InboxListResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists = append(f.lists, req.Msg)
	return connect.NewResponse(&enginev1.InboxListResponse{
		Response: &orreryv1.InboxListResponse{Alerts: syntheticAlerts()},
	}), nil
}

// Take records req, then sends each of the fake's items on stream.
func (f *fakeInboxEngine) Take(
	_ context.Context,
	req *connect.Request[enginev1.InboxTakeRequest],
	stream *connect.ServerStream[enginev1.InboxTakeResponse],
) error {
	f.mu.Lock()
	f.takes = append(f.takes, req.Msg)
	f.mu.Unlock()
	for _, item := range f.items {
		if err := stream.Send(item); err != nil {
			return err
		}
	}
	return nil
}

// Ack records req.
func (f *fakeInboxEngine) Ack(
	_ context.Context,
	req *connect.Request[enginev1.InboxAckRequest],
) (*connect.Response[enginev1.InboxAckResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acks = append(f.acks, req.Msg)
	return connect.NewResponse(&enginev1.InboxAckResponse{}), nil
}

// Send records req, then answers the response answerSend set, or else its error.
func (f *fakeInboxEngine) Send(
	_ context.Context,
	req *connect.Request[enginev1.InboxSendRequest],
) (*connect.Response[enginev1.InboxSendResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sends = append(f.sends, req.Msg)
	if f.sendErr != nil {
		return nil, f.sendErr
	}
	return connect.NewResponse(f.sendAnswer), nil
}

// answerSend sets what Send answers: res, or else err when err is not nil.
func (f *fakeInboxEngine) answerSend(res *enginev1.InboxSendResponse, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sendAnswer = res
	f.sendErr = err
}

// taken returns the Inbox.Take requests the fake has received, in order.
func (f *fakeInboxEngine) taken() []*enginev1.InboxTakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.takes)
}

// listed returns the Inbox.List requests the fake has received, in order.
func (f *fakeInboxEngine) listed() []*enginev1.InboxListRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.lists)
}

// acked returns the Inbox.Ack requests the fake has received, in order.
func (f *fakeInboxEngine) acked() []*enginev1.InboxAckRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.acks)
}

// sent returns the Inbox.Send requests the fake has received, in order.
func (f *fakeInboxEngine) sent() []*enginev1.InboxSendRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sends)
}

// forwardRig is a guarded orreryd serve whose Devices and Inbox forward to fake engine services on loopback, with a
// push store of its own. client carries allowedLogin, and url is the serve's address.
type forwardRig struct {
	url     string
	client  *http.Client
	store   *push.Store
	devices *fakeDevicesEngine
	inbox   *fakeInboxEngine
}

// newForwardRig starts the fake engine services, with items as the inbox's items, and a serve that forwards to them.
func newForwardRig(t *testing.T, items ...*enginev1.InboxTakeResponse) *forwardRig {
	t.Helper()
	rig := &forwardRig{
		store:   newPushStore(t),
		devices: &fakeDevicesEngine{},
		inbox:   &fakeInboxEngine{items: items},
	}

	engineMux := http.NewServeMux()
	devicesPath, devicesHandler := enginev1connect.NewDevicesHandler(rig.devices)
	engineMux.Handle(devicesPath, devicesHandler)
	inboxPath, inboxHandler := enginev1connect.NewInboxHandler(rig.inbox)
	engineMux.Handle(inboxPath, inboxHandler)
	engine := httptest.NewServer(engineMux)
	t.Cleanup(engine.Close)

	handler, err := server.New(server.Config{
		Logins:         []string{allowedLogin},
		Tmux:           newTmuxClient(t),
		Push:           rig.store,
		DeviceCommands: enginev1connect.NewDevicesClient(http.DefaultClient, engine.URL),
		InboxCommands:  enginev1connect.NewInboxClient(http.DefaultClient, engine.URL),
		// A fixed clock, so that no test reads the wall clock.
		Now: func() time.Time { return time.Unix(1_700_000_000, 0) },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	rig.url = srv.URL
	rig.client = &http.Client{Transport: headerTransport{base: http.DefaultTransport, login: allowedLogin}}
	return rig
}

// TestDeviceRegisterPushSubscription checks that Push.Register stores the subscription under the device its header
// names, and that Devices.Register attaches the stored endpoint to its device, forwarding the login and the device,
// and that the response names the endpoint.
func TestDeviceRegisterPushSubscription(t *testing.T) {
	t.Parallel()
	rig := newForwardRig(t)
	endpoint := "https://" + pushHost + "/synthetic-device-push"
	p256dh, auth := pushKeys(t)

	pushReq := connect.NewRequest(&orreryv1.RegisterRequest{Endpoint: endpoint, P256Dh: p256dh, Auth: auth})
	pushReq.Header().Set(clientinbox.HeaderDevice, syntheticDevice)
	if _, err := orreryv1connect.NewPushClient(rig.client, rig.url).Register(t.Context(), pushReq); err != nil {
		t.Fatalf("Push.Register: %v", err)
	}
	if got := storedSubscription(t, rig.store, endpoint).Device; got != syntheticDevice {
		t.Fatalf("stored device of the subscription = %q, want %q", got, syntheticDevice)
	}

	res, err := orreryv1connect.NewDevicesClient(rig.client, rig.url).Register(t.Context(),
		connect.NewRequest(&orreryv1.DevicesRegisterRequest{
			Id:   registeredDevice,
			Kind: orreryv1.DeviceKind_DEVICE_KIND_WEB,
			Name: "synthetic browser",
			Push: endpoint,
		}))
	if err != nil {
		t.Fatalf("Devices.Register: %v", err)
	}
	if got := res.Msg.GetDevice().GetPush(); got != endpoint {
		t.Fatalf("Devices.Register device push = %q, want %q", got, endpoint)
	}
	if got := storedSubscription(t, rig.store, endpoint).Device; got != registeredDevice {
		t.Fatalf("stored device after Devices.Register = %q, want %q", got, registeredDevice)
	}

	registers := rig.devices.registered()
	if len(registers) != 1 {
		t.Fatalf("engine Devices.Register calls = %d, want 1", len(registers))
	}
	if got := registers[0]; got.GetLogin() != allowedLogin || got.GetDevice() != registeredDevice ||
		got.GetRequest().GetPush() != endpoint {
		t.Fatalf("engine Devices.Register = login %q device %q push %q, want login %q device %q push %q",
			got.GetLogin(), got.GetDevice(), got.GetRequest().GetPush(),
			allowedLogin, registeredDevice, endpoint)
	}
}

// TestDeviceInboxTakeForwarded checks that Inbox.Take forwards the caller's login, its device and its request to the
// engine, relays each item the engine sends in order, and that Inbox.Ack forwards its through field the same way.
func TestDeviceInboxTakeForwarded(t *testing.T) {
	t.Parallel()
	alert := &enginev1.InboxTakeResponse{Response: &orreryv1.InboxTakeResponse{
		Seq:  5,
		Item: &orreryv1.InboxTakeResponse_Alert{Alert: &orreryv1.Alert{Id: "synthetic-alert"}},
	}}
	cleared := &enginev1.InboxTakeResponse{Response: &orreryv1.InboxTakeResponse{
		Seq:  6,
		Item: &orreryv1.InboxTakeResponse_Cleared{Cleared: &orreryv1.AlertCleared{Id: "synthetic-alert"}},
	}}
	rig := newForwardRig(t, alert, cleared)
	inbox := orreryv1connect.NewInboxClient(rig.client, rig.url)

	takeReq := connect.NewRequest(&orreryv1.InboxTakeRequest{After: 4})
	takeReq.Header().Set(clientinbox.HeaderDevice, syntheticDevice)
	got := takeItems(t, inbox, takeReq)
	want := []*orreryv1.InboxTakeResponse{alert.GetResponse(), cleared.GetResponse()}
	if len(got) != len(want) {
		t.Fatalf("Inbox.Take relayed %d items, want %d", len(got), len(want))
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Fatalf("Inbox.Take item %d = %v, want %v", i, got[i], want[i])
		}
	}

	takes := rig.inbox.taken()
	if len(takes) != 1 || takes[0].GetLogin() != allowedLogin || takes[0].GetDevice() != syntheticDevice ||
		takes[0].GetRequest().GetAfter() != 4 {
		t.Fatalf("engine Inbox.Take calls = %v, want one for login %q device %q after 4",
			takes, allowedLogin, syntheticDevice)
	}

	ackReq := connect.NewRequest(&orreryv1.InboxAckRequest{Through: 6})
	ackReq.Header().Set(clientinbox.HeaderDevice, syntheticDevice)
	if _, err := inbox.Ack(t.Context(), ackReq); err != nil {
		t.Fatalf("Inbox.Ack: %v", err)
	}
	acks := rig.inbox.acked()
	if len(acks) != 1 || acks[0].GetLogin() != allowedLogin || acks[0].GetDevice() != syntheticDevice ||
		acks[0].GetRequest().GetThrough() != 6 {
		t.Fatalf("engine Inbox.Ack calls = %v, want one for login %q device %q through 6",
			acks, allowedLogin, syntheticDevice)
	}
}

// TestClientInboxListForwarded checks that Inbox.List answers the alerts the engine's List answers, in order, and that
// it forwards the caller's login, its device and its request to the engine.
func TestClientInboxListForwarded(t *testing.T) {
	t.Parallel()
	rig := newForwardRig(t)
	inbox := orreryv1connect.NewInboxClient(rig.client, rig.url)

	listReq := connect.NewRequest(&orreryv1.InboxListRequest{})
	listReq.Header().Set(clientinbox.HeaderDevice, syntheticDevice)
	res, err := inbox.List(t.Context(), listReq)
	if err != nil {
		t.Fatalf("Inbox.List: %v", err)
	}
	want := syntheticAlerts()
	got := res.Msg.GetAlerts()
	if len(got) != len(want) {
		t.Fatalf("Inbox.List answered %d alerts, want %d", len(got), len(want))
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Fatalf("Inbox.List alert %d = %v, want %v", i, got[i], want[i])
		}
	}

	lists := rig.inbox.listed()
	if len(lists) != 1 || lists[0].GetLogin() != allowedLogin || lists[0].GetDevice() != syntheticDevice ||
		lists[0].GetRequest() == nil {
		t.Fatalf("engine Inbox.List calls = %v, want one for login %q device %q carrying its request",
			lists, allowedLogin, syntheticDevice)
	}
}

// takeItems calls Inbox.Take with req, and returns the items its stream relays, in order. The stream must end cleanly.
func takeItems(
	t *testing.T,
	inbox orreryv1connect.InboxClient,
	req *connect.Request[orreryv1.InboxTakeRequest],
) []*orreryv1.InboxTakeResponse {
	t.Helper()
	stream, err := inbox.Take(t.Context(), req)
	if err != nil {
		t.Fatalf("Inbox.Take: %v", err)
	}
	var items []*orreryv1.InboxTakeResponse
	for stream.Receive() {
		items = append(items, stream.Msg())
	}
	if err = errors.Join(stream.Err(), stream.Close()); err != nil {
		t.Fatalf("Inbox.Take stream: %v", err)
	}
	return items
}

// TestServeForwardsInboxSend checks that Inbox.Send forwards the caller's login, its device and the message to the
// engine, and answers the receipt the engine returns. An engine refusal reaches the caller with its code.
func TestServeForwardsInboxSend(t *testing.T) {
	t.Parallel()
	message := &orreryv1.ClientMessage{
		Id:        "synthetic-message",
		DeviceSeq: 3,
		Composed:  1_700_000_000,
		Body:      &orreryv1.ClientMessage_Say{Say: &orreryv1.SayRequest{Id: "synthetic-session", Text: "hello"}},
	}

	t.Run("receipt", func(t *testing.T) {
		t.Parallel()
		rig := newForwardRig(t)
		receipt := &orreryv1.InboxSendResponse{Receipt: &orreryv1.MessageReceipt{
			Id:    message.GetId(),
			State: orreryv1.ReceiptState_RECEIPT_STATE_SENT,
			At:    1_700_000_001,
		}}
		rig.inbox.answerSend(&enginev1.InboxSendResponse{Response: receipt}, nil)

		req := connect.NewRequest(&orreryv1.InboxSendRequest{Message: message})
		req.Header().Set(clientinbox.HeaderDevice, syntheticDevice)
		res, err := orreryv1connect.NewInboxClient(rig.client, rig.url).Send(t.Context(), req)
		if err != nil {
			t.Fatalf("Inbox.Send: %v", err)
		}
		if !proto.Equal(res.Msg, receipt) {
			t.Fatalf("Inbox.Send receipt = %v, want %v", res.Msg, receipt)
		}

		sends := rig.inbox.sent()
		if len(sends) != 1 || sends[0].GetLogin() != allowedLogin || sends[0].GetDevice() != syntheticDevice ||
			!proto.Equal(sends[0].GetRequest().GetMessage(), message) {
			t.Fatalf("engine Inbox.Send calls = %v, want one for login %q device %q with message %v",
				sends, allowedLogin, syntheticDevice, message)
		}
	})

	t.Run("refusal", func(t *testing.T) {
		t.Parallel()
		rig := newForwardRig(t)
		rig.inbox.answerSend(nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("synthetic refusal")))

		req := connect.NewRequest(&orreryv1.InboxSendRequest{Message: message})
		req.Header().Set(clientinbox.HeaderDevice, syntheticDevice)
		_, err := orreryv1connect.NewInboxClient(rig.client, rig.url).Send(t.Context(), req)
		if got := connect.CodeOf(err); got != connect.CodeFailedPrecondition {
			t.Fatalf("Inbox.Send refused with code %v (%v), want %v", got, err, connect.CodeFailedPrecondition)
		}
	})
}

// TestDevicePresenceForwarded checks that a presence report carrying a device forwards its foreground to the engine's
// Devices.Report with the login and the device, and that a report without a device forwards nothing.
func TestDevicePresenceForwarded(t *testing.T) {
	t.Parallel()
	rig := newForwardRig(t)
	presence := orreryv1connect.NewPresenceClient(rig.client, rig.url)

	report := connect.NewRequest(&orreryv1.PresenceReportRequest{
		Foreground: true,
		Viewing:    &orreryv1.PresenceReportRequest_ViewingPane{ViewingPane: "%1"},
	})
	report.Header().Set(clientinbox.HeaderDevice, syntheticDevice)
	if _, err := presence.Report(t.Context(), report); err != nil {
		t.Fatalf("Presence.Report: %v", err)
	}
	reports := rig.devices.reported()
	if len(reports) != 1 || reports[0].GetLogin() != allowedLogin || reports[0].GetDevice() != syntheticDevice ||
		!reports[0].GetRequest().GetForeground() {
		t.Fatalf("engine Devices.Report calls = %v, want one for login %q device %q in the foreground",
			reports, allowedLogin, syntheticDevice)
	}

	if _, err := presence.Report(t.Context(),
		connect.NewRequest(&orreryv1.PresenceReportRequest{Foreground: true})); err != nil {
		t.Fatalf("Presence.Report without a device: %v", err)
	}
	if got := len(rig.devices.reported()); got != 1 {
		t.Fatalf("engine Devices.Report calls after a report without a device = %d, want 1", got)
	}
}
