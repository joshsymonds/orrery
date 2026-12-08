package clientinbox

import (
	"context"
	"fmt"
	"net/http"
	"sync"

	"connectrpc.com/connect"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	enginev1connect "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	orreryv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

// loginHeader names the header Tailscale serve sets to the signed-in login of a request. It is server.HeaderLogin, which
// this package cannot import: once serve mounts these handlers, internal/server would import this package back.
const loginHeader = "Tailscale-User-Login"

// Caller is the user and the device a call is for.
type Caller struct {
	Login  string
	Device string
}

// RegisterPart records a device that signs in to the inbox, for its caller, and returns the device as stored.
type RegisterPart func(
	ctx context.Context,
	caller Caller,
	req *orreryv1.DevicesRegisterRequest,
) (*orreryv1.DevicesRegisterResponse, error)

// ReportPart records a device's presence report for its caller.
type ReportPart func(ctx context.Context, caller Caller, req *orreryv1.PresenceReportRequest) error

// TakePart streams the inbox items after req's sequence number to send, in sequence order, until it returns.
type TakePart func(
	ctx context.Context,
	caller Caller,
	req *orreryv1.InboxTakeRequest,
	send func(*orreryv1.InboxTakeResponse) error,
) error

// ListPart returns the open alerts for its caller.
type ListPart func(ctx context.Context, caller Caller, req *orreryv1.InboxListRequest) (*orreryv1.InboxListResponse, error)

// SendPart sends one client message for its caller and returns its receipt.
type SendPart func(ctx context.Context, caller Caller, req *orreryv1.InboxSendRequest) (*orreryv1.InboxSendResponse, error)

// AckThrough records the caller's acknowledgement of the inbox items up to through.
type AckThrough func(ctx context.Context, caller Caller, through int64) error

// AckAlerts records the caller's acks of alerts.
type AckAlerts func(ctx context.Context, caller Caller, acks []*orreryv1.AlertAck) error

// AckConversations records the caller's acks of its place in conversations.
type AckConversations func(ctx context.Context, caller Caller, acks []*orreryv1.ConversationAck) error

// parts is the set of parts a Handlers holds. A nil part is not set.
type parts struct {
	register         RegisterPart
	report           ReportPart
	take             TakePart
	list             ListPart
	send             SendPart
	ackThrough       AckThrough
	ackAlerts        AckAlerts
	ackConversations AckConversations
}

// Handlers holds the parts of the client inbox's Devices and Inbox services. Each contract fills the parts it builds. A
// call whose part is not set answers connect.CodeUnimplemented. Handlers is safe for concurrent use.
type Handlers struct {
	mu sync.Mutex
	p  parts
}

// NewHandlers returns Handlers with no part set.
func NewHandlers() *Handlers {
	return &Handlers{}
}

// SetRegister sets the part of Devices.Register.
func (h *Handlers) SetRegister(part RegisterPart) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.p.register = part
}

// SetReport sets the part of the presence report the sessions socket's Devices.Report carries.
func (h *Handlers) SetReport(part ReportPart) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.p.report = part
}

// SetTake sets the part of Inbox.Take.
func (h *Handlers) SetTake(part TakePart) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.p.take = part
}

// SetList sets the part of Inbox.List.
func (h *Handlers) SetList(part ListPart) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.p.list = part
}

// SetSend sets the part of Inbox.Send.
func (h *Handlers) SetSend(part SendPart) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.p.send = part
}

// SetAckThrough sets the consumer of the through field of Inbox.Ack.
func (h *Handlers) SetAckThrough(part AckThrough) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.p.ackThrough = part
}

// SetAckAlerts sets the consumer of the alerts field of Inbox.Ack.
func (h *Handlers) SetAckAlerts(part AckAlerts) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.p.ackAlerts = part
}

// SetAckConversations sets the consumer of the conversations field of Inbox.Ack.
func (h *Handlers) SetAckConversations(part AckConversations) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.p.ackConversations = part
}

// current returns the parts as they are set now.
func (h *Handlers) current() parts {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.p
}

// ServeSide is the Devices and Inbox handlers that orrery serve mounts. Each request's login comes from the Tailscale
// login header and its device from HeaderDevice.
type ServeSide struct {
	h *Handlers
}

var (
	_ orreryv1connect.DevicesHandler = (*ServeSide)(nil)
	_ orreryv1connect.InboxHandler   = (*ServeSide)(nil)
)

// Serve returns the handlers that orrery serve mounts.
func (h *Handlers) Serve() *ServeSide {
	return &ServeSide{h: h}
}

// Register calls the RegisterPart.
func (s *ServeSide) Register(
	ctx context.Context,
	req *connect.Request[orreryv1.DevicesRegisterRequest],
) (*connect.Response[orreryv1.DevicesRegisterResponse], error) {
	part := s.h.current().register
	if part == nil {
		return nil, unimplemented("Register")
	}
	resp, err := part(ctx, headerCaller(req.Header()), req.Msg)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

// Take calls the TakePart, which sends its items on the stream.
func (s *ServeSide) Take(
	ctx context.Context,
	req *connect.Request[orreryv1.InboxTakeRequest],
	stream *connect.ServerStream[orreryv1.InboxTakeResponse],
) error {
	part := s.h.current().take
	if part == nil {
		return unimplemented("Take")
	}
	return part(ctx, headerCaller(req.Header()), req.Msg, stream.Send)
}

// Ack hands the request's fields to their consumers.
func (s *ServeSide) Ack(
	ctx context.Context,
	req *connect.Request[orreryv1.InboxAckRequest],
) (*connect.Response[orreryv1.InboxAckResponse], error) {
	if err := ack(ctx, s.h.current(), headerCaller(req.Header()), req.Msg); err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.InboxAckResponse{}), nil
}

// Send calls the SendPart.
func (s *ServeSide) Send(
	ctx context.Context,
	req *connect.Request[orreryv1.InboxSendRequest],
) (*connect.Response[orreryv1.InboxSendResponse], error) {
	part := s.h.current().send
	if part == nil {
		return nil, unimplemented("Send")
	}
	resp, err := part(ctx, headerCaller(req.Header()), req.Msg)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

// List calls the ListPart.
func (s *ServeSide) List(
	ctx context.Context,
	req *connect.Request[orreryv1.InboxListRequest],
) (*connect.Response[orreryv1.InboxListResponse], error) {
	part := s.h.current().list
	if part == nil {
		return nil, unimplemented("List")
	}
	resp, err := part(ctx, headerCaller(req.Header()), req.Msg)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

// SessionsSide is the Devices and Inbox handlers that orreryd's sessions.sock serves. The socket carries no login, so
// each request names the login and the device it is for, and the handlers take them from those fields.
type SessionsSide struct {
	h *Handlers
}

var (
	_ enginev1connect.DevicesHandler = (*SessionsSide)(nil)
	_ enginev1connect.InboxHandler   = (*SessionsSide)(nil)
)

// Sessions returns the handlers that sessions.sock serves.
func (h *Handlers) Sessions() *SessionsSide {
	return &SessionsSide{h: h}
}

// Register calls the RegisterPart with the embedded request.
func (s *SessionsSide) Register(
	ctx context.Context,
	req *connect.Request[enginev1.DevicesRegisterRequest],
) (*connect.Response[enginev1.DevicesRegisterResponse], error) {
	part := s.h.current().register
	if part == nil {
		return nil, unimplemented("Register")
	}
	resp, err := part(ctx, engineCaller(req.Msg.GetLogin(), req.Msg.GetDevice()), orEmpty(req.Msg.GetRequest()))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&enginev1.DevicesRegisterResponse{Response: resp}), nil
}

// Report calls the ReportPart with the embedded request.
func (s *SessionsSide) Report(
	ctx context.Context,
	req *connect.Request[enginev1.DevicesReportRequest],
) (*connect.Response[enginev1.DevicesReportResponse], error) {
	part := s.h.current().report
	if part == nil {
		return nil, unimplemented("Report")
	}
	caller := engineCaller(req.Msg.GetLogin(), req.Msg.GetDevice())
	if err := part(ctx, caller, orEmpty(req.Msg.GetRequest())); err != nil {
		return nil, err
	}
	return connect.NewResponse(&enginev1.DevicesReportResponse{}), nil
}

// Take calls the TakePart with the embedded request, and wraps each item it sends in the engine response.
func (s *SessionsSide) Take(
	ctx context.Context,
	req *connect.Request[enginev1.InboxTakeRequest],
	stream *connect.ServerStream[enginev1.InboxTakeResponse],
) error {
	part := s.h.current().take
	if part == nil {
		return unimplemented("Take")
	}
	send := func(resp *orreryv1.InboxTakeResponse) error {
		return stream.Send(&enginev1.InboxTakeResponse{Response: resp})
	}
	return part(ctx, engineCaller(req.Msg.GetLogin(), req.Msg.GetDevice()), orEmpty(req.Msg.GetRequest()), send)
}

// Ack hands the embedded request's fields to their consumers.
func (s *SessionsSide) Ack(
	ctx context.Context,
	req *connect.Request[enginev1.InboxAckRequest],
) (*connect.Response[enginev1.InboxAckResponse], error) {
	caller := engineCaller(req.Msg.GetLogin(), req.Msg.GetDevice())
	if err := ack(ctx, s.h.current(), caller, orEmpty(req.Msg.GetRequest())); err != nil {
		return nil, err
	}
	return connect.NewResponse(&enginev1.InboxAckResponse{Response: &orreryv1.InboxAckResponse{}}), nil
}

// Send calls the SendPart with the embedded request.
func (s *SessionsSide) Send(
	ctx context.Context,
	req *connect.Request[enginev1.InboxSendRequest],
) (*connect.Response[enginev1.InboxSendResponse], error) {
	part := s.h.current().send
	if part == nil {
		return nil, unimplemented("Send")
	}
	resp, err := part(ctx, engineCaller(req.Msg.GetLogin(), req.Msg.GetDevice()), orEmpty(req.Msg.GetRequest()))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&enginev1.InboxSendResponse{Response: resp}), nil
}

// List calls the ListPart with the embedded request.
func (s *SessionsSide) List(
	ctx context.Context,
	req *connect.Request[enginev1.InboxListRequest],
) (*connect.Response[enginev1.InboxListResponse], error) {
	part := s.h.current().list
	if part == nil {
		return nil, unimplemented("List")
	}
	resp, err := part(ctx, engineCaller(req.Msg.GetLogin(), req.Msg.GetDevice()), orEmpty(req.Msg.GetRequest()))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&enginev1.InboxListResponse{Response: resp}), nil
}

// ack hands an Ack's fields to their consumers: through when it is above 0, and the alerts and the conversations when
// each is nonempty. When a field it carries has no consumer set, it answers unimplemented before it calls any consumer.
func ack(ctx context.Context, set parts, caller Caller, req *orreryv1.InboxAckRequest) error {
	through, alerts, conversations := req.GetThrough(), req.GetAlerts(), req.GetConversations()
	switch {
	case through > 0 && set.ackThrough == nil:
		return unimplemented("AckThrough")
	case len(alerts) > 0 && set.ackAlerts == nil:
		return unimplemented("AckAlerts")
	case len(conversations) > 0 && set.ackConversations == nil:
		return unimplemented("AckConversations")
	}
	if through > 0 {
		if err := set.ackThrough(ctx, caller, through); err != nil {
			return err
		}
	}
	if len(alerts) > 0 {
		if err := set.ackAlerts(ctx, caller, alerts); err != nil {
			return err
		}
	}
	if len(conversations) > 0 {
		if err := set.ackConversations(ctx, caller, conversations); err != nil {
			return err
		}
	}
	return nil
}

// unimplemented is the error of a call whose part is not set.
func unimplemented(part string) *connect.Error {
	return connect.NewError(connect.CodeUnimplemented, fmt.Errorf("clientinbox: no %s part is set", part))
}

// headerCaller returns the caller a serve request names in its headers.
func headerCaller(header http.Header) Caller {
	return Caller{Login: header.Get(loginHeader), Device: header.Get(HeaderDevice)}
}

// engineCaller returns the caller a sessions.sock request names in its fields.
func engineCaller(login, device string) Caller {
	return Caller{Login: login, Device: device}
}

// orEmpty returns msg, or an empty message when the request names none.
func orEmpty[T any](msg *T) *T {
	if msg == nil {
		return new(T)
	}
	return msg
}
