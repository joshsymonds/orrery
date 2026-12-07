package clientinbox_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	enginev1connect "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	orreryv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

const (
	testLogin      = "owner@example.com"
	testDevice     = "dev-1"
	takeSeq        = 9
	ackThroughSeq  = 7
	loginHeaderKey = "Tailscale-User-Login"
)

// wantAlert is the alert ack the Ack tests send and expect.
func wantAlert() *orreryv1.AlertAck {
	return &orreryv1.AlertAck{
		AlertId: "alert-1",
		State:   orreryv1.AlertAckState_ALERT_ACK_STATE_SEEN,
		Time:    100,
	}
}

// wantConversation is the conversation ack the Ack tests send and expect.
func wantConversation() *orreryv1.ConversationAck {
	return &orreryv1.ConversationAck{Pane: "%3", Host: "host-a", Seq: 12}
}

// partCall is one call a test part received: the part it was set for, the caller it was called with and the value it
// received beyond the caller, if any.
type partCall struct {
	part   string
	caller clientinbox.Caller
	value  any
}

// recorder keeps the calls the parts of a test receive. Parts run on the servers' goroutines, so it locks.
type recorder struct {
	mu    sync.Mutex
	calls []partCall
}

func (r *recorder) note(part string, caller clientinbox.Caller, value any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, partCall{part: part, caller: caller, value: value})
}

// callsTo returns the calls received by part, in order.
func (r *recorder) callsTo(part string) []partCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	var calls []partCall
	for _, c := range r.calls {
		if c.part == part {
			calls = append(calls, c)
		}
	}
	return calls
}

// setParts sets every part, each recording its call in rec. The Take part sends one item with takeSeq.
func setParts(h *clientinbox.Handlers, rec *recorder) {
	h.SetRegister(func(
		_ context.Context,
		caller clientinbox.Caller,
		_ *orreryv1.DevicesRegisterRequest,
	) (*orreryv1.DevicesRegisterResponse, error) {
		rec.note("Register", caller, nil)
		return &orreryv1.DevicesRegisterResponse{}, nil
	})
	h.SetTake(func(
		_ context.Context,
		caller clientinbox.Caller,
		_ *orreryv1.InboxTakeRequest,
		send func(*orreryv1.InboxTakeResponse) error,
	) error {
		rec.note("Take", caller, nil)
		return send(&orreryv1.InboxTakeResponse{Seq: takeSeq})
	})
	h.SetList(func(
		_ context.Context,
		caller clientinbox.Caller,
		_ *orreryv1.InboxListRequest,
	) (*orreryv1.InboxListResponse, error) {
		rec.note("List", caller, nil)
		return &orreryv1.InboxListResponse{}, nil
	})
	h.SetSend(func(
		_ context.Context,
		caller clientinbox.Caller,
		_ *orreryv1.InboxSendRequest,
	) (*orreryv1.InboxSendResponse, error) {
		rec.note("Send", caller, nil)
		return &orreryv1.InboxSendResponse{}, nil
	})
	h.SetAckThrough(ackThroughPart(rec))
	h.SetAckAlerts(ackAlertsPart(rec))
	h.SetAckConversations(ackConversationsPart(rec))
}

func ackThroughPart(rec *recorder) clientinbox.AckThrough {
	return func(_ context.Context, caller clientinbox.Caller, through int64) error {
		rec.note("AckThrough", caller, through)
		return nil
	}
}

func ackAlertsPart(rec *recorder) clientinbox.AckAlerts {
	return func(_ context.Context, caller clientinbox.Caller, acks []*orreryv1.AlertAck) error {
		rec.note("AckAlerts", caller, acks)
		return nil
	}
}

func ackConversationsPart(rec *recorder) clientinbox.AckConversations {
	return func(_ context.Context, caller clientinbox.Caller, acks []*orreryv1.ConversationAck) error {
		rec.note("AckConversations", caller, acks)
		return nil
	}
}

// serveClients mounts the serve side of h on an httptest server, and returns clients of its Devices and Inbox services.
func serveClients(t *testing.T, h *clientinbox.Handlers) (orreryv1connect.DevicesClient, orreryv1connect.InboxClient) {
	t.Helper()
	mux := http.NewServeMux()
	devicesPath, devices := orreryv1connect.NewDevicesHandler(h.Serve())
	mux.Handle(devicesPath, devices)
	inboxPath, inbox := orreryv1connect.NewInboxHandler(h.Serve())
	mux.Handle(inboxPath, inbox)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return orreryv1connect.NewDevicesClient(
			srv.Client(),
			srv.URL,
		), orreryv1connect.NewInboxClient(
			srv.Client(),
			srv.URL,
		)
}

// sessionsClients mounts the sessions.sock side of h on an httptest server, and returns clients of its Devices and Inbox
// services.
func sessionsClients(
	t *testing.T,
	h *clientinbox.Handlers,
) (enginev1connect.DevicesClient, enginev1connect.InboxClient) {
	t.Helper()
	mux := http.NewServeMux()
	devicesPath, devices := enginev1connect.NewDevicesHandler(h.Sessions())
	mux.Handle(devicesPath, devices)
	inboxPath, inbox := enginev1connect.NewInboxHandler(h.Sessions())
	mux.Handle(inboxPath, inbox)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return enginev1connect.NewDevicesClient(
			srv.Client(),
			srv.URL,
		), enginev1connect.NewInboxClient(
			srv.Client(),
			srv.URL,
		)
}

// withServeHeaders sets the headers the serve side reads the caller from: the test's login and device.
func withServeHeaders[T any](req *connect.Request[T]) *connect.Request[T] {
	req.Header().Set(loginHeaderKey, testLogin)
	req.Header().Set(clientinbox.HeaderDevice, testDevice)
	return req
}

// drainServeTake calls Take and returns the items the stream sent, and the error that ended it.
func drainServeTake(
	ctx context.Context,
	inbox orreryv1connect.InboxClient,
	req *connect.Request[orreryv1.InboxTakeRequest],
) ([]*orreryv1.InboxTakeResponse, error) {
	stream, err := inbox.Take(ctx, req)
	if err != nil {
		return nil, err
	}
	var items []*orreryv1.InboxTakeResponse
	for stream.Receive() {
		items = append(items, stream.Msg())
	}
	return items, stream.Err()
}

// drainSessionsTake calls Take on the sessions.sock side and returns the items the stream sent, and the error that
// ended it.
func drainSessionsTake(
	ctx context.Context,
	inbox enginev1connect.InboxClient,
	req *connect.Request[enginev1.InboxTakeRequest],
) ([]*enginev1.InboxTakeResponse, error) {
	stream, err := inbox.Take(ctx, req)
	if err != nil {
		return nil, err
	}
	var items []*enginev1.InboxTakeResponse
	for stream.Receive() {
		items = append(items, stream.Msg())
	}
	return items, stream.Err()
}

// expectUnimplemented asserts that err is a connect error with code unimplemented.
func expectUnimplemented(t *testing.T, call string, err error) {
	t.Helper()
	if err == nil || connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("%s = %v, want code %v", call, err, connect.CodeUnimplemented)
	}
}

// expectCaller asserts that part received exactly one call, with the caller want.
func expectCaller(t *testing.T, rec *recorder, part string, want clientinbox.Caller) {
	t.Helper()
	calls := rec.callsTo(part)
	if len(calls) != 1 || calls[0].caller != want {
		t.Errorf("%s received %+v, want one call from %+v", part, calls, want)
	}
}

// checkAck asserts that one Ack reached each of its three consumers once, from want, with its own field.
func checkAck(t *testing.T, rec *recorder, want clientinbox.Caller) {
	t.Helper()
	through := rec.callsTo("AckThrough")
	alerts := rec.callsTo("AckAlerts")
	conversations := rec.callsTo("AckConversations")
	if len(through) != 1 || len(alerts) != 1 || len(conversations) != 1 {
		t.Fatalf("consumers were called %d, %d and %d times, want once each",
			len(through), len(alerts), len(conversations))
	}
	if through[0].caller != want || through[0].value != int64(ackThroughSeq) {
		t.Errorf("AckThrough received %+v, want through %d from %+v", through[0], ackThroughSeq, want)
	}
	gotAlerts, ok := alerts[0].value.([]*orreryv1.AlertAck)
	if alerts[0].caller != want || !ok || len(gotAlerts) != 1 || !proto.Equal(gotAlerts[0], wantAlert()) {
		t.Errorf("AckAlerts received %+v, want the alert ack from %+v", alerts[0], want)
	}
	gotConversations, ok := conversations[0].value.([]*orreryv1.ConversationAck)
	if conversations[0].caller != want || !ok || len(gotConversations) != 1 ||
		!proto.Equal(gotConversations[0], wantConversation()) {
		t.Errorf("AckConversations received %+v, want the conversation ack from %+v", conversations[0], want)
	}
}

// ackRequest is an Ack that carries a through, an alert ack and a conversation ack.
func ackRequest() *orreryv1.InboxAckRequest {
	return &orreryv1.InboxAckRequest{
		Through:       ackThroughSeq,
		Alerts:        []*orreryv1.AlertAck{wantAlert()},
		Conversations: []*orreryv1.ConversationAck{wantConversation()},
	}
}

// TestClientInboxHandlerParts checks the serve side and the sessions.sock side of the Devices and Inbox handlers through
// connect servers: each call answers unimplemented while its part is not set, the parts receive the caller, and one Ack
// reaches its three consumers.
func TestClientInboxHandlerParts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("unset parts answer unimplemented on the serve side", func(t *testing.T) {
		t.Parallel()
		devices, inbox := serveClients(t, clientinbox.NewHandlers())
		_, err := devices.Register(ctx, connect.NewRequest(&orreryv1.DevicesRegisterRequest{Id: testDevice}))
		expectUnimplemented(t, "Devices.Register", err)
		_, err = drainServeTake(ctx, inbox, connect.NewRequest(&orreryv1.InboxTakeRequest{}))
		expectUnimplemented(t, "Inbox.Take", err)
		_, err = inbox.Send(ctx, connect.NewRequest(&orreryv1.InboxSendRequest{}))
		expectUnimplemented(t, "Inbox.Send", err)
		_, err = inbox.List(ctx, connect.NewRequest(&orreryv1.InboxListRequest{}))
		expectUnimplemented(t, "Inbox.List", err)
		_, err = inbox.Ack(ctx, connect.NewRequest(&orreryv1.InboxAckRequest{Through: ackThroughSeq}))
		expectUnimplemented(t, "Inbox.Ack", err)
	})

	t.Run("unset parts answer unimplemented on the sessions.sock side", func(t *testing.T) {
		t.Parallel()
		devices, inbox := sessionsClients(t, clientinbox.NewHandlers())
		_, err := devices.Register(ctx, connect.NewRequest(&enginev1.DevicesRegisterRequest{
			Login: testLogin, Device: testDevice, Request: &orreryv1.DevicesRegisterRequest{Id: testDevice},
		}))
		expectUnimplemented(t, "Devices.Register", err)
		_, err = drainSessionsTake(ctx, inbox, connect.NewRequest(&enginev1.InboxTakeRequest{
			Login: testLogin, Device: testDevice, Request: &orreryv1.InboxTakeRequest{},
		}))
		expectUnimplemented(t, "Inbox.Take", err)
		_, err = inbox.Send(ctx, connect.NewRequest(&enginev1.InboxSendRequest{
			Login: testLogin, Device: testDevice, Request: &orreryv1.InboxSendRequest{},
		}))
		expectUnimplemented(t, "Inbox.Send", err)
		_, err = inbox.List(ctx, connect.NewRequest(&enginev1.InboxListRequest{
			Login: testLogin, Device: testDevice, Request: &orreryv1.InboxListRequest{},
		}))
		expectUnimplemented(t, "Inbox.List", err)
		_, err = inbox.Ack(ctx, connect.NewRequest(&enginev1.InboxAckRequest{
			Login: testLogin, Device: testDevice, Request: &orreryv1.InboxAckRequest{Through: ackThroughSeq},
		}))
		expectUnimplemented(t, "Inbox.Ack", err)
	})

	t.Run("set parts receive the caller from the headers on the serve side", func(t *testing.T) {
		t.Parallel()
		rec := &recorder{}
		h := clientinbox.NewHandlers()
		setParts(h, rec)
		devices, inbox := serveClients(t, h)
		want := clientinbox.Caller{Login: testLogin, Device: testDevice}

		_, err := devices.Register(
			ctx,
			withServeHeaders(connect.NewRequest(&orreryv1.DevicesRegisterRequest{Id: testDevice})),
		)
		if err != nil {
			t.Fatalf("Devices.Register = %v, want nil", err)
		}
		items, err := drainServeTake(ctx, inbox, withServeHeaders(connect.NewRequest(&orreryv1.InboxTakeRequest{})))
		if err != nil || len(items) != 1 || items[0].GetSeq() != takeSeq {
			t.Fatalf("Inbox.Take = (%v, %v), want the one item with seq %d", items, err, takeSeq)
		}
		if _, err := inbox.List(ctx, withServeHeaders(connect.NewRequest(&orreryv1.InboxListRequest{}))); err != nil {
			t.Fatalf("Inbox.List = %v, want nil", err)
		}
		if _, err := inbox.Send(ctx, withServeHeaders(connect.NewRequest(&orreryv1.InboxSendRequest{}))); err != nil {
			t.Fatalf("Inbox.Send = %v, want nil", err)
		}
		expectCaller(t, rec, "Register", want)
		expectCaller(t, rec, "Take", want)
		expectCaller(t, rec, "List", want)
		expectCaller(t, rec, "Send", want)
	})

	t.Run("set parts receive the caller from the fields on the sessions.sock side", func(t *testing.T) {
		t.Parallel()
		rec := &recorder{}
		h := clientinbox.NewHandlers()
		setParts(h, rec)
		devices, inbox := sessionsClients(t, h)
		want := clientinbox.Caller{Login: testLogin, Device: testDevice}

		_, err := devices.Register(ctx, connect.NewRequest(&enginev1.DevicesRegisterRequest{
			Login: testLogin, Device: testDevice, Request: &orreryv1.DevicesRegisterRequest{Id: testDevice},
		}))
		if err != nil {
			t.Fatalf("Devices.Register = %v, want nil", err)
		}
		items, err := drainSessionsTake(ctx, inbox, connect.NewRequest(&enginev1.InboxTakeRequest{
			Login: testLogin, Device: testDevice, Request: &orreryv1.InboxTakeRequest{},
		}))
		if err != nil || len(items) != 1 || items[0].GetResponse().GetSeq() != takeSeq {
			t.Fatalf("Inbox.Take = (%v, %v), want the one item with seq %d", items, err, takeSeq)
		}
		if _, err := inbox.List(ctx, connect.NewRequest(&enginev1.InboxListRequest{
			Login: testLogin, Device: testDevice, Request: &orreryv1.InboxListRequest{},
		})); err != nil {
			t.Fatalf("Inbox.List = %v, want nil", err)
		}
		if _, err := inbox.Send(ctx, connect.NewRequest(&enginev1.InboxSendRequest{
			Login: testLogin, Device: testDevice, Request: &orreryv1.InboxSendRequest{},
		})); err != nil {
			t.Fatalf("Inbox.Send = %v, want nil", err)
		}
		expectCaller(t, rec, "Register", want)
		expectCaller(t, rec, "Take", want)
		expectCaller(t, rec, "List", want)
		expectCaller(t, rec, "Send", want)
	})

	t.Run(
		"one Ack hands its through, alerts and conversations to three consumers on the serve side",
		func(t *testing.T) {
			t.Parallel()
			rec := &recorder{}
			h := clientinbox.NewHandlers()
			setParts(h, rec)
			_, inbox := serveClients(t, h)

			if _, err := inbox.Ack(ctx, withServeHeaders(connect.NewRequest(ackRequest()))); err != nil {
				t.Fatalf("Inbox.Ack = %v, want nil", err)
			}
			checkAck(t, rec, clientinbox.Caller{Login: testLogin, Device: testDevice})
		},
	)

	t.Run(
		"one Ack hands its through, alerts and conversations to three consumers on the sessions.sock side",
		func(t *testing.T) {
			t.Parallel()
			rec := &recorder{}
			h := clientinbox.NewHandlers()
			setParts(h, rec)
			_, inbox := sessionsClients(t, h)

			if _, err := inbox.Ack(ctx, connect.NewRequest(&enginev1.InboxAckRequest{
				Login: testLogin, Device: testDevice, Request: ackRequest(),
			})); err != nil {
				t.Fatalf("Inbox.Ack = %v, want nil", err)
			}
			checkAck(t, rec, clientinbox.Caller{Login: testLogin, Device: testDevice})
		},
	)

	t.Run("an Ack whose field has no consumer answers unimplemented before any consumer runs", func(t *testing.T) {
		t.Parallel()
		rec := &recorder{}
		h := clientinbox.NewHandlers()
		h.SetAckThrough(ackThroughPart(rec))
		_, inbox := serveClients(t, h)

		_, err := inbox.Ack(ctx, withServeHeaders(connect.NewRequest(ackRequest())))
		expectUnimplemented(t, "Inbox.Ack", err)
		if got := rec.callsTo("AckThrough"); len(got) != 0 {
			t.Errorf("AckThrough ran %d times before the unset AckAlerts answered, want none", len(got))
		}
	})
}
