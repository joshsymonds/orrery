package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/push"
)

// clientInboxUnavailable is the fixed message for a client inbox call when serve has no device or inbox client.
const clientInboxUnavailable = "client inbox service unavailable"

// clientInboxForward forwards the client inbox's calls to orreryd's Devices and Inbox clients on its private socket.
// Register attaches a push subscription to its device through push. Register, List, Send and Ack run under timeout, and
// Take runs as long as its stream. A nil client answers unavailable.
type clientInboxForward struct {
	devices     enginev1connect.DevicesClient
	inbox       enginev1connect.InboxClient
	push        *push.Store
	timeout     time.Duration
	sendTimeout time.Duration
	shutdown    <-chan struct{}
}

// registerClientInbox mounts the Devices and Inbox services of the client inbox on mux, forwarding to cfg's device and
// inbox commands, and returns their paths.
func registerClientInbox(mux *http.ServeMux, cfg Config) (string, string) {
	timeout := cfg.ControlTimeout
	if timeout == 0 {
		timeout = defaultControlTimeout
	}
	forward := clientInboxForward{
		devices: cfg.DeviceCommands, inbox: cfg.InboxCommands, push: cfg.Push, timeout: timeout,
		sendTimeout: cfg.EventSendTimeout, shutdown: cfg.Shutdown,
	}
	handlers := clientinbox.NewHandlers()
	handlers.SetRegister(forward.register)
	handlers.SetTake(forward.take)
	handlers.SetList(forward.list)
	handlers.SetSend(forward.send)
	handlers.SetAckThrough(forward.ackThrough)
	handlers.SetAckAlerts(forward.ackAlerts)
	handlers.SetAckConversations(forward.ackConversations)

	devicesPath, devices := orreryv1connect.NewDevicesHandler(handlers.Serve(), cfg.HandlerOptions...)
	mux.Handle(devicesPath, devices)
	inboxPath, inbox := orreryv1connect.NewInboxHandler(handlers.Serve(), cfg.HandlerOptions...)
	mux.Handle(inboxPath, withResponseWriter(inbox))
	return devicesPath, inboxPath
}

// register forwards Devices.Register to the engine for the caller's login, with the device set to the request's id.
// When the request's push endpoint is stored, it is attached to that device first. The response names the endpoint
// the device has stored, as Device.push.
func (f clientInboxForward) register(
	ctx context.Context,
	caller clientinbox.Caller,
	req *orreryv1.DevicesRegisterRequest,
) (*orreryv1.DevicesRegisterResponse, error) {
	if f.devices == nil {
		return nil, listError(connect.CodeUnavailable, clientInboxUnavailable)
	}
	id := req.GetId()
	if endpoint := req.GetPush(); endpoint != "" {
		if err := f.push.Attach(endpoint, id); err != nil && !errors.Is(err, push.ErrNotRegistered) {
			return nil, connectError(err)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()
	res, err := f.devices.Register(ctx, connect.NewRequest(&enginev1.DevicesRegisterRequest{
		Login: caller.Login, Device: id, Request: req,
	}))
	if err != nil {
		return nil, translateError(wrapEngine("devices register", err))
	}
	resp := res.Msg.GetResponse()
	endpoint, err := f.push.DeviceEndpoint(id)
	if err != nil {
		return nil, connectError(err)
	}
	if device := resp.GetDevice(); device != nil {
		device.Push = endpoint
	}
	return resp, nil
}

// take relays the engine's Inbox.Take for the caller's login and device, item by item, until the engine stream ends,
// the send fails or ctx ends. Ending the relay cancels the engine stream.
func (f clientInboxForward) take(
	ctx context.Context,
	caller clientinbox.Caller,
	req *orreryv1.InboxTakeRequest,
	send func(*orreryv1.InboxTakeResponse) error,
) error {
	if f.inbox == nil {
		return listError(connect.CodeUnavailable, clientInboxUnavailable)
	}
	upstream, cancel := relayContext(ctx, f.shutdown)
	defer cancel()
	stream, err := f.inbox.Take(upstream, connect.NewRequest(&enginev1.InboxTakeRequest{
		Login: caller.Login, Device: caller.Device, Request: req,
	}))
	if err != nil {
		return endRelay(ctx, translateError(wrapEngine("inbox take", err)), f.sendTimeout, f.shutdown)
	}
	for stream.Receive() {
		if stopping(f.shutdown) {
			break
		}
		err = sendWithin(ctx, f.sendTimeout, f.shutdown, send, stream.Msg().GetResponse())
		if err != nil {
			break
		}
	}
	cancel()
	if receiveErr := stream.Err(); receiveErr != nil && err == nil {
		err = translateError(wrapEngine("inbox take", receiveErr))
	}
	return endRelay(ctx, errors.Join(err, stream.Close()), f.sendTimeout, f.shutdown)
}

// list forwards Inbox.List to the engine's Inbox.List for the caller's login and device, under the timeout, and
// returns the open alerts the engine answers.
func (f clientInboxForward) list(
	ctx context.Context,
	caller clientinbox.Caller,
	req *orreryv1.InboxListRequest,
) (*orreryv1.InboxListResponse, error) {
	if f.inbox == nil {
		return nil, listError(connect.CodeUnavailable, clientInboxUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()
	res, err := f.inbox.List(ctx, connect.NewRequest(&enginev1.InboxListRequest{
		Login: caller.Login, Device: caller.Device, Request: req,
	}))
	if err != nil {
		return nil, translateError(wrapEngine("inbox list", err))
	}
	return res.Msg.GetResponse(), nil
}

// send forwards the message of an Inbox.Send to the engine's Inbox.Send for the caller's login and device, under the
// timeout, and answers the receipt the engine returns.
func (f clientInboxForward) send(
	ctx context.Context,
	caller clientinbox.Caller,
	req *orreryv1.InboxSendRequest,
) (*orreryv1.InboxSendResponse, error) {
	if f.inbox == nil {
		return nil, listError(connect.CodeUnavailable, clientInboxUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()
	res, err := f.inbox.Send(ctx, connect.NewRequest(&enginev1.InboxSendRequest{
		Login: caller.Login, Device: caller.Device, Request: req,
	}))
	if err != nil {
		return nil, translateError(wrapEngine("inbox send", err))
	}
	return res.Msg.GetResponse(), nil
}

// ackThrough forwards the through field of an Ack to the engine's Inbox.Ack.
func (f clientInboxForward) ackThrough(ctx context.Context, caller clientinbox.Caller, through int64) error {
	return f.ack(ctx, caller, &orreryv1.InboxAckRequest{Through: through})
}

// ackAlerts forwards the alerts field of an Ack to the engine's Inbox.Ack.
func (f clientInboxForward) ackAlerts(ctx context.Context, caller clientinbox.Caller, acks []*orreryv1.AlertAck) error {
	return f.ack(ctx, caller, &orreryv1.InboxAckRequest{Alerts: acks})
}

// ackConversations forwards the conversations field of an Ack to the engine's Inbox.Ack.
func (f clientInboxForward) ackConversations(
	ctx context.Context,
	caller clientinbox.Caller,
	acks []*orreryv1.ConversationAck,
) error {
	return f.ack(ctx, caller, &orreryv1.InboxAckRequest{Conversations: acks})
}

// ack forwards the one field of an Ack that req carries, for the caller's login and device, to the engine's Inbox.Ack
// under the timeout.
func (f clientInboxForward) ack(ctx context.Context, caller clientinbox.Caller, req *orreryv1.InboxAckRequest) error {
	if f.inbox == nil {
		return listError(connect.CodeUnavailable, clientInboxUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()
	if _, err := f.inbox.Ack(ctx, connect.NewRequest(&enginev1.InboxAckRequest{
		Login: caller.Login, Device: caller.Device, Request: req,
	})); err != nil {
		return translateError(wrapEngine("inbox ack", err))
	}
	return nil
}
