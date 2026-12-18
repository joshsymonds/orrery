package device_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/journeys/device"
	"github.com/joshsymonds/orrery/internal/server"
)

const (
	deviceA   = "journey-device-a"
	deviceB   = "journey-device-b"
	sessionID = "0123456789abcdef0123456789abcdef"
	// cliClient is the X-Orrery-Client value serve admits without a device (server.cliClient). A registered device
	// must not send it, or the journey would never pass through the device check.
	cliClient = "orrery events"
)

// call is one request the peer received: its path and the guard headers serve reads.
type call struct {
	Path, Login, Client, Device string
}

// guarded is the call a registered device makes to path: serve's login, client and device headers all set.
func guarded(path, id string) call {
	return call{Path: path, Login: device.Login, Client: device.ClientName, Device: id}
}

// peer is a narrow loopback Connect server for the client's five services. Each function answers its call, and a nil
// one answers unimplemented. It records the guard headers of every request and every request message, in arrival
// order.
type peer struct {
	register func(*orreryv1.DevicesRegisterRequest) (*orreryv1.DevicesRegisterResponse, error)
	start    func(*orreryv1.StartRequest) (*orreryv1.StartResponse, error)
	send     func(*orreryv1.InboxSendRequest) (*orreryv1.InboxSendResponse, error)
	ack      func(*orreryv1.InboxAckRequest) (*orreryv1.InboxAckResponse, error)
	get      func(*orreryv1.DeliveryGetRequest) (*orreryv1.DeliveryGetResponse, error)
	take     func(context.Context, *orreryv1.InboxTakeRequest,
		*connect.ServerStream[orreryv1.InboxTakeResponse]) error
	watch func(context.Context, *orreryv1.SessionsWatchConversationRequest,
		*connect.ServerStream[orreryv1.SessionsWatchConversationResponse]) error

	mu       sync.Mutex
	calls    []call
	messages []proto.Message
}

// serve starts the peer on a loopback listener for the test and returns its base URL.
func (p *peer) serve(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(orreryv1connect.NewDevicesHandler(devicesPeer{p: p}))
	mux.Handle(orreryv1connect.NewControlHandler(controlPeer{p: p}))
	mux.Handle(orreryv1connect.NewInboxHandler(inboxPeer{p: p}))
	mux.Handle(orreryv1connect.NewSessionsHandler(sessionsPeer{p: p}))
	mux.Handle(orreryv1connect.NewDeliveryHandler(deliveryPeer{p: p}))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.calls = append(p.calls, call{
			Path:   r.URL.Path,
			Login:  r.Header.Get(server.HeaderLogin),
			Client: r.Header.Get(server.HeaderClient),
			Device: r.Header.Get(clientinbox.HeaderDevice),
		})
		p.mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// keep records a request message the peer received.
func (p *peer) keep(msg proto.Message) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.messages = append(p.messages, proto.Clone(msg))
}

// received returns the calls and request messages the peer has received, in order.
func (p *peer) received() ([]call, []proto.Message) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.calls), slices.Clone(p.messages)
}

// errNotServed is the peer's answer to a call its test gave no function.
func errNotServed() error {
	return connect.NewError(connect.CodeUnimplemented, errors.New("the peer does not serve this call"))
}

// answer answers a unary call with f, or unimplemented when f is nil.
func answer[Req, Res any](f func(*Req) (*Res, error), msg *Req) (*connect.Response[Res], error) {
	if f == nil {
		return nil, errNotServed()
	}
	res, err := f(msg)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(res), nil
}

type devicesPeer struct{ p *peer }

func (d devicesPeer) Register(
	_ context.Context, req *connect.Request[orreryv1.DevicesRegisterRequest],
) (*connect.Response[orreryv1.DevicesRegisterResponse], error) {
	d.p.keep(req.Msg)
	return answer(d.p.register, req.Msg)
}

type controlPeer struct {
	orreryv1connect.UnimplementedControlHandler
	p *peer
}

func (c controlPeer) Start(
	_ context.Context, req *connect.Request[orreryv1.StartRequest],
) (*connect.Response[orreryv1.StartResponse], error) {
	c.p.keep(req.Msg)
	return answer(c.p.start, req.Msg)
}

type inboxPeer struct {
	orreryv1connect.UnimplementedInboxHandler
	p *peer
}

func (i inboxPeer) Send(
	_ context.Context, req *connect.Request[orreryv1.InboxSendRequest],
) (*connect.Response[orreryv1.InboxSendResponse], error) {
	i.p.keep(req.Msg)
	return answer(i.p.send, req.Msg)
}

func (i inboxPeer) Ack(
	_ context.Context, req *connect.Request[orreryv1.InboxAckRequest],
) (*connect.Response[orreryv1.InboxAckResponse], error) {
	i.p.keep(req.Msg)
	return answer(i.p.ack, req.Msg)
}

func (i inboxPeer) Take(
	ctx context.Context, req *connect.Request[orreryv1.InboxTakeRequest],
	stream *connect.ServerStream[orreryv1.InboxTakeResponse],
) error {
	i.p.keep(req.Msg)
	if i.p.take == nil {
		return errNotServed()
	}
	return i.p.take(ctx, req.Msg, stream)
}

type sessionsPeer struct {
	orreryv1connect.UnimplementedSessionsHandler
	p *peer
}

func (s sessionsPeer) WatchConversation(
	ctx context.Context, req *connect.Request[orreryv1.SessionsWatchConversationRequest],
	stream *connect.ServerStream[orreryv1.SessionsWatchConversationResponse],
) error {
	s.p.keep(req.Msg)
	if s.p.watch == nil {
		return errNotServed()
	}
	return s.p.watch(ctx, req.Msg, stream)
}

type deliveryPeer struct {
	orreryv1connect.UnimplementedDeliveryHandler
	p *peer
}

func (d deliveryPeer) Get(
	_ context.Context, req *connect.Request[orreryv1.DeliveryGetRequest],
) (*connect.Response[orreryv1.DeliveryGetResponse], error) {
	d.p.keep(req.Msg)
	return answer(d.p.get, req.Msg)
}

// dial returns a client of baseURL for device id, closed at cleanup before the peer stops.
func dial(t *testing.T, baseURL, id string) *device.Client {
	t.Helper()
	c, err := device.New(baseURL, id)
	if err != nil {
		t.Fatalf("New(%q, %q): %v", baseURL, id, err)
	}
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return c
}

// drain reads an opened server stream to its end and returns its messages. It fails the test when the stream did not
// open or ended with an error.
func drain[T any](t *testing.T, stream *connect.ServerStreamForClient[T], err error) []*T {
	t.Helper()
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	var got []*T
	for stream.Receive() {
		got = append(got, stream.Msg())
	}
	if err := stream.Err(); err != nil {
		t.Fatalf("stream ended with %v", err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("close stream: %v", err)
	}
	return got
}

// requireMessages fails the test unless got holds exactly want, in order.
func requireMessages(t *testing.T, got, want []proto.Message) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("peer received %d messages %v, want %d %v", len(got), got, len(want), want)
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Errorf("message %d = %v, want %v", i, got[i], want[i])
		}
	}
}

// receiptItem is the inbox item of seq carrying the delivered receipt of message id.
func receiptItem(seq int64, id string) *orreryv1.InboxTakeResponse {
	return &orreryv1.InboxTakeResponse{Seq: seq, Item: &orreryv1.InboxTakeResponse_Receipt{
		Receipt: &orreryv1.MessageReceipt{Id: id, State: orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED},
	}}
}

// hello is the device's first message to the journey session, with the id the device minted for it.
func hello() *orreryv1.InboxSendRequest {
	const id = "message-1"
	return &orreryv1.InboxSendRequest{Message: &orreryv1.ClientMessage{
		Id: id, DeviceSeq: 1, Composed: 1_700_000_000,
		Body: &orreryv1.ClientMessage_Say{Say: &orreryv1.SayRequest{Id: sessionID, Text: "hello", PromptId: id}},
	}}
}

// TestNewRefusesAnythingButALoopbackDevice keeps the client inside the private world: New takes only a plain http
// loopback address and a device id, and refuses the rest before any request.
func TestNewRefusesAnythingButALoopbackDevice(t *testing.T) {
	t.Parallel()
	for name, args := range map[string][2]string{
		"remote address": {"http://192.0.2.1:8080", deviceA},
		"named host":     {"http://orrery.example.test", deviceA},
		"other scheme":   {"ftp://127.0.0.1:21", deviceA},
		"unparsable":     {"http://[::1", deviceA},
		"no device":      {"http://127.0.0.1:8080", ""},
	} {
		if c, err := device.New(args[0], args[1]); err == nil {
			_ = c.Close()
			t.Errorf("%s: New(%q, %q) succeeded, want a refusal", name, args[0], args[1])
		}
	}
	for _, baseURL := range []string{"http://127.0.0.1:8080", "http://[::1]:8080"} {
		c, err := device.New(baseURL, deviceA)
		if err != nil {
			t.Errorf("New(%q) = %v, want a client of the loopback address", baseURL, err)
			continue
		}
		if err := c.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}
}

// TestRegisterNamesTheDeviceThroughTheGuard registers through Devices.Register with the device's id and a known kind,
// carrying the login, client and device headers serve's guard reads, with a client value that does not bypass the
// device check.
func TestRegisterNamesTheDeviceThroughTheGuard(t *testing.T) {
	t.Parallel()
	if device.ClientName == "" || device.ClientName == cliClient {
		t.Fatalf("ClientName = %q, want a device client that serve's device check applies to", device.ClientName)
	}
	p := &peer{register: func(req *orreryv1.DevicesRegisterRequest) (*orreryv1.DevicesRegisterResponse, error) {
		return &orreryv1.DevicesRegisterResponse{Device: &orreryv1.Device{
			Id: req.GetId(), User: device.Login, Kind: req.GetKind(), Name: req.GetName(),
		}}, nil
	}}
	c := dial(t, p.serve(t), deviceA)

	if err := c.Register(t.Context()); err != nil {
		t.Fatalf("Register: %v", err)
	}

	calls, messages := p.received()
	if want := []call{guarded(orreryv1connect.DevicesRegisterProcedure, deviceA)}; !slices.Equal(calls, want) {
		t.Fatalf("calls = %+v, want %+v", calls, want)
	}
	if len(messages) != 1 {
		t.Fatalf("peer received %d messages %v, want the one register request", len(messages), messages)
	}
	req, ok := messages[0].(*orreryv1.DevicesRegisterRequest)
	if !ok || req.GetId() != deviceA {
		t.Fatalf("register request = %v, want id %q", messages[0], deviceA)
	}
	kind := req.GetKind()
	_, known := orreryv1.DeviceKind_name[int32(kind)]
	if !known || kind == orreryv1.DeviceKind_DEVICE_KIND_UNSPECIFIED {
		t.Errorf("register kind = %v, want a kind Devices.Register accepts", kind)
	}
}

// TestRegisterReturnsTheServersRefusal passes the server's own error back once, without a retry.
func TestRegisterReturnsTheServersRefusal(t *testing.T) {
	t.Parallel()
	p := &peer{register: func(*orreryv1.DevicesRegisterRequest) (*orreryv1.DevicesRegisterResponse, error) {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("the device belongs to another login"))
	}}
	c := dial(t, p.serve(t), deviceA)

	err := c.Register(t.Context())
	if got := connect.CodeOf(err); got != connect.CodePermissionDenied {
		t.Fatalf("Register = %v (code %v), want the server's permission_denied", err, got)
	}
	if calls, _ := p.received(); len(calls) != 1 {
		t.Errorf("peer received %d calls %+v, want the one refused register", len(calls), calls)
	}
}

// TestRegisterRejectsAnAnswerForAnotherDevice fails a registration whose answer is not this device of this login, so a
// misrouted answer is never taken for success.
func TestRegisterRejectsAnAnswerForAnotherDevice(t *testing.T) {
	t.Parallel()
	for name, stored := range map[string]*orreryv1.Device{
		"another device": {Id: deviceB, User: device.Login, Kind: orreryv1.DeviceKind_DEVICE_KIND_WEB},
		"another login":  {Id: deviceA, User: "someone@example.test", Kind: orreryv1.DeviceKind_DEVICE_KIND_WEB},
		"no device":      nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &peer{register: func(*orreryv1.DevicesRegisterRequest) (*orreryv1.DevicesRegisterResponse, error) {
				return &orreryv1.DevicesRegisterResponse{Device: stored}, nil
			}}
			c := dial(t, p.serve(t), deviceA)
			if err := c.Register(t.Context()); err == nil {
				t.Fatalf("Register accepted the answer %v for %s", stored, deviceA)
			}
		})
	}
}

// TestEveryServiceCarriesTheDevice drives Control.Start, Inbox.Send, Inbox.Take, Sessions.WatchConversation, Inbox.Ack
// and Delivery.Get through the client's generated clients. Each request reaches the server exactly as built, with the
// device's guard headers.
func TestEveryServiceCarriesTheDevice(t *testing.T) {
	t.Parallel()
	receipt := receiptItem(4, "message-1")
	delta := &orreryv1.SessionsWatchConversationResponse{Transcript: sessionID, Seq: 9, Reset_: true}
	p := &peer{
		start: func(req *orreryv1.StartRequest) (*orreryv1.StartResponse, error) {
			return &orreryv1.StartResponse{Id: req.GetId()}, nil
		},
		send: func(*orreryv1.InboxSendRequest) (*orreryv1.InboxSendResponse, error) {
			return &orreryv1.InboxSendResponse{Receipt: receipt.GetReceipt()}, nil
		},
		take: func(_ context.Context, _ *orreryv1.InboxTakeRequest,
			stream *connect.ServerStream[orreryv1.InboxTakeResponse]) error {
			return stream.Send(receipt)
		},
		watch: func(_ context.Context, _ *orreryv1.SessionsWatchConversationRequest,
			stream *connect.ServerStream[orreryv1.SessionsWatchConversationResponse]) error {
			return stream.Send(delta)
		},
		ack: func(*orreryv1.InboxAckRequest) (*orreryv1.InboxAckResponse, error) {
			return &orreryv1.InboxAckResponse{}, nil
		},
		get: func(*orreryv1.DeliveryGetRequest) (*orreryv1.DeliveryGetResponse, error) {
			return &orreryv1.DeliveryGetResponse{}, nil
		},
	}
	c := dial(t, p.serve(t), deviceA)
	ctx := t.Context()

	start := &orreryv1.StartRequest{Dir: "/private/project", Prompt: "begin", Id: sessionID}
	if res, err := c.Control.Start(ctx, connect.NewRequest(start)); err != nil || res.Msg.GetId() != sessionID {
		t.Fatalf("Control.Start = %v, %v, want session %s", res, err, sessionID)
	}
	send := hello()
	res, err := c.Inbox.Send(ctx, connect.NewRequest(send))
	if err != nil || !proto.Equal(res.Msg.GetReceipt(), receipt.GetReceipt()) {
		t.Fatalf("Inbox.Send = %v, %v, want the delivered receipt", res, err)
	}
	take := &orreryv1.InboxTakeRequest{After: 3}
	stream, err := c.Inbox.Take(ctx, connect.NewRequest(take))
	if items := drain(t, stream, err); len(items) != 1 || !proto.Equal(items[0], receipt) {
		t.Fatalf("Inbox.Take = %v, want [%v]", items, receipt)
	}
	watch := &orreryv1.SessionsWatchConversationRequest{Id: sessionID, Limit: 50}
	watched, err := c.Sessions.WatchConversation(ctx, connect.NewRequest(watch))
	if deltas := drain(t, watched, err); len(deltas) != 1 || !proto.Equal(deltas[0], delta) {
		t.Fatalf("Sessions.WatchConversation = %v, want [%v]", deltas, delta)
	}
	ack := &orreryv1.InboxAckRequest{Through: 4, Conversations: []*orreryv1.ConversationAck{
		{Session: sessionID, Transcript: sessionID, Seq: 9},
	}}
	if _, err := c.Inbox.Ack(ctx, connect.NewRequest(ack)); err != nil {
		t.Fatalf("Inbox.Ack: %v", err)
	}
	get := &orreryv1.DeliveryGetRequest{Design: "design-1"}
	if _, err := c.Delivery.Get(ctx, connect.NewRequest(get)); err != nil {
		t.Fatalf("Delivery.Get: %v", err)
	}

	calls, messages := p.received()
	want := []call{
		guarded(orreryv1connect.ControlStartProcedure, deviceA),
		guarded(orreryv1connect.InboxSendProcedure, deviceA),
		guarded(orreryv1connect.InboxTakeProcedure, deviceA),
		guarded(orreryv1connect.SessionsWatchConversationProcedure, deviceA),
		guarded(orreryv1connect.InboxAckProcedure, deviceA),
		guarded(orreryv1connect.DeliveryGetProcedure, deviceA),
	}
	if !slices.Equal(calls, want) {
		t.Errorf("calls = %+v, want %+v", calls, want)
	}
	requireMessages(t, messages, []proto.Message{start, send, take, watch, ack, get})
}

// TestClientsKeepTheirOwnDevice runs two devices against one server: each call names the device of its own client.
func TestClientsKeepTheirOwnDevice(t *testing.T) {
	t.Parallel()
	p := &peer{get: func(*orreryv1.DeliveryGetRequest) (*orreryv1.DeliveryGetResponse, error) {
		return &orreryv1.DeliveryGetResponse{}, nil
	}}
	baseURL := p.serve(t)
	a, b := dial(t, baseURL, deviceA), dial(t, baseURL, deviceB)
	ctx := t.Context()

	for _, c := range []*device.Client{a, b, a} {
		if _, err := c.Delivery.Get(ctx, connect.NewRequest(&orreryv1.DeliveryGetRequest{})); err != nil {
			t.Fatalf("Delivery.Get: %v", err)
		}
	}

	calls, _ := p.received()
	want := []call{
		guarded(orreryv1connect.DeliveryGetProcedure, deviceA),
		guarded(orreryv1connect.DeliveryGetProcedure, deviceB),
		guarded(orreryv1connect.DeliveryGetProcedure, deviceA),
	}
	if !slices.Equal(calls, want) {
		t.Errorf("calls = %+v, want %+v", calls, want)
	}
}

// TestSendReplaysTheExactMessage leaves retries to the journey. A refused send is reported with the server's code
// after one request, and the actor's replay of the same message reaches the server unchanged.
func TestSendReplaysTheExactMessage(t *testing.T) {
	t.Parallel()
	var refused sync.Once
	p := &peer{send: func(req *orreryv1.InboxSendRequest) (*orreryv1.InboxSendResponse, error) {
		var err error
		refused.Do(func() { err = connect.NewError(connect.CodeUnavailable, errors.New("host is restarting")) })
		if err != nil {
			return nil, err
		}
		return &orreryv1.InboxSendResponse{Receipt: receiptItem(1, req.GetMessage().GetId()).GetReceipt()}, nil
	}}
	c := dial(t, p.serve(t), deviceA)
	ctx := t.Context()
	send := hello()

	_, err := c.Inbox.Send(ctx, connect.NewRequest(send))
	if got := connect.CodeOf(err); got != connect.CodeUnavailable {
		t.Fatalf("first Inbox.Send = %v (code %v), want the server's unavailable", err, got)
	}
	if calls, _ := p.received(); len(calls) != 1 {
		t.Fatalf("peer received %d calls after a refused send, want 1: the client must not retry", len(calls))
	}
	res, err := c.Inbox.Send(ctx, connect.NewRequest(send))
	if err != nil || res.Msg.GetReceipt().GetId() != "message-1" {
		t.Fatalf("replayed Inbox.Send = %v, %v, want the receipt of message-1", res, err)
	}

	_, messages := p.received()
	requireMessages(t, messages, []proto.Message{send, send})
}

// TestTakeResumesFromTheCursorAfterADroppedStream drops an open Take stream from the client side, which the server
// observes, and resumes on the same client from the cursor of the last item taken.
func TestTakeResumesFromTheCursorAfterADroppedStream(t *testing.T) {
	t.Parallel()
	dropped := make(chan struct{})
	p := &peer{take: func(ctx context.Context, req *orreryv1.InboxTakeRequest,
		stream *connect.ServerStream[orreryv1.InboxTakeResponse]) error {
		switch req.GetAfter() {
		case 0:
			if err := stream.Send(receiptItem(1, "message-1")); err != nil {
				return err
			}
			<-ctx.Done()
			close(dropped)
			return ctx.Err()
		case 1:
			return stream.Send(receiptItem(2, "message-2"))
		default:
			return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("unexpected cursor %d", req.GetAfter()))
		}
	}}
	c := dial(t, p.serve(t), deviceA)
	ctx := t.Context()

	first, err := c.Inbox.Take(ctx, connect.NewRequest(&orreryv1.InboxTakeRequest{}))
	if err != nil {
		t.Fatalf("open Inbox.Take: %v", err)
	}
	if !first.Receive() {
		t.Fatalf("first Take ended before its item: %v", first.Err())
	}
	cursor := first.Msg().GetSeq()
	if err := first.Close(); err != nil {
		t.Fatalf("drop the first Take: %v", err)
	}
	<-dropped

	second, err := c.Inbox.Take(ctx, connect.NewRequest(&orreryv1.InboxTakeRequest{After: cursor}))
	if items := drain(t, second, err); len(items) != 1 || !proto.Equal(items[0], receiptItem(2, "message-2")) {
		t.Fatalf("resumed Take = %v, want only the item after seq %d", items, cursor)
	}

	calls, messages := p.received()
	want := []call{
		guarded(orreryv1connect.InboxTakeProcedure, deviceA),
		guarded(orreryv1connect.InboxTakeProcedure, deviceA),
	}
	if !slices.Equal(calls, want) {
		t.Errorf("calls = %+v, want %+v", calls, want)
	}
	requireMessages(t, messages, []proto.Message{&orreryv1.InboxTakeRequest{}, &orreryv1.InboxTakeRequest{After: 1}})
}

// TestCloseEndsOpenStreamsAndLaterCalls closes a client with a conversation watch open. The server sees the stream end,
// the client's stream reports an error, and a later call fails without reaching the server.
func TestCloseEndsOpenStreamsAndLaterCalls(t *testing.T) {
	t.Parallel()
	ended := make(chan struct{})
	p := &peer{
		watch: func(ctx context.Context, _ *orreryv1.SessionsWatchConversationRequest,
			stream *connect.ServerStream[orreryv1.SessionsWatchConversationResponse]) error {
			delta := &orreryv1.SessionsWatchConversationResponse{Transcript: sessionID, Seq: 1}
			if err := stream.Send(delta); err != nil {
				return err
			}
			<-ctx.Done()
			close(ended)
			return ctx.Err()
		},
		ack: func(*orreryv1.InboxAckRequest) (*orreryv1.InboxAckResponse, error) {
			return &orreryv1.InboxAckResponse{}, nil
		},
	}
	baseURL := p.serve(t)
	c, err := device.New(baseURL, deviceA)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := t.Context()
	stream, err := c.Sessions.WatchConversation(ctx,
		connect.NewRequest(&orreryv1.SessionsWatchConversationRequest{Id: sessionID}))
	if err != nil {
		t.Fatalf("open Sessions.WatchConversation: %v", err)
	}
	if !stream.Receive() {
		t.Fatalf("watch ended before its first delta: %v", stream.Err())
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	<-ended
	if stream.Receive() {
		t.Fatalf("watch delivered %v after Close", stream.Msg())
	}
	if stream.Err() == nil {
		t.Error("watch ended cleanly after Close, want the closed client's error")
	}
	_ = stream.Close()
	if _, err := c.Inbox.Ack(ctx, connect.NewRequest(&orreryv1.InboxAckRequest{Through: 1})); err == nil {
		t.Error("Inbox.Ack succeeded on a closed client")
	}

	calls, _ := p.received()
	want := []call{guarded(orreryv1connect.SessionsWatchConversationProcedure, deviceA)}
	if !slices.Equal(calls, want) {
		t.Errorf("calls = %+v, want only the watch: a closed client sends nothing", calls)
	}
}
