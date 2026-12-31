package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"connectrpc.com/connect"

	"github.com/joshsymonds/vada/internal/clientsend"
	"github.com/joshsymonds/vada/internal/deskstream"
	"github.com/joshsymonds/vada/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	vadav1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/notice"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/roles"
	"github.com/joshsymonds/vada/internal/store"
)

// Fleet is what the Fleet and Hosts services serve on a host. Router is the notice router that ReportSeen records each
// seen pane on, and Reports is the sink that ReportRead and ReportInput record each read and input on. Sends is the
// store reader that PaneSends reads each host's sends from. Desk is the desk hub that WatchDesk streams the desk's
// lines from. Keeper is the controller's record that Take, Report and the Hosts RPCs answer from, and Work is the
// controller's pane work that the Hosts Call, Send and Watch RPCs run through. A nil Router refuses ReportSeen as
// unavailable, a nil Reports refuses ReportRead and ReportInput as unavailable, a nil Sends refuses PaneSends as
// unavailable, a nil Desk refuses WatchDesk as unavailable, a nil Keeper refuses Take, Report and the Hosts RPCs as
// unavailable, and a nil Work refuses the Hosts Call, Send and Watch RPCs as unavailable. Logger logs a PaneSends read
// that fails for a cause other than a busy or missing store; a nil Logger logs nothing.
type Fleet struct {
	Checkouts    func(context.Context, string, map[string]string) ([]string, error)
	Subscription func(context.Context, string, *fleetv1.ProviderQuota) error
	Router       PaneSeenSink
	Reports      ReportSink
	Sends        PaneSendReader
	Desk         *deskstream.Hub
	Keeper       Keeper
	Work         PaneWork
	Logger       *slog.Logger
}

// PaneSeenSink receives seen reports with the optional session guard checked by the node.
type PaneSeenSink interface {
	SeenPane(ctx context.Context, key notice.Key, seen int64, expected string)
}

// PaneSendReader is the store reader that the PaneSends RPC reads each host's sends from, such as *store.Reader.
type PaneSendReader interface {
	// PaneSends returns the sends to pane of host whose time is in [from, to], oldest first. It returns an error that
	// matches store.ErrUnavailable when the store cannot be read.
	PaneSends(ctx context.Context, host, pane string, from, to int64) ([]store.PaneSend, error)
}

// ReportSink is what the ReportRead and ReportInput RPCs record each report on, such as the controller's notice router.
type ReportSink interface {
	// Read records that the pane key names was read at unix seconds read.
	Read(ctx context.Context, key notice.Key, read int64)
	// Input records that host had input at unix seconds input, with the view key the web view views it with.
	Input(ctx context.Context, host string, input int64, view protocol.ViewKey)
}

// Keeper is what the Take and Report RPCs and the Hosts RPCs call: the controller's record of its hosts and of the
// inbox each host takes its work from, such as fleetctl.Keeper.
type Keeper interface {
	// Report records one report of host: its heartbeat, a pane report, the Result of one Work, or one push of a follow's
	// stdout, which it answers with the need or the hold the node acts on.
	Report(ctx context.Context, host string, req *fleetv1.ReportRequest) (*fleetv1.ReportResponse, error)
	// Take streams the work queued for host to send, one Work to each call, until ctx ends or send fails.
	Take(ctx context.Context, host string, send func(*fleetv1.TakeResponse) error) error
	// Hosts returns the record of each host the hosts file lists, heard or not, and of each other host with a stored
	// report or an unsettled item, with the state it last reported.
	Hosts(ctx context.Context) ([]*fleetv1.HostRecord, error)
}

// PaneWork is what the Hosts Call, Send and Watch RPCs run a host's pane work through, such as fleetctl.Keeper.
type PaneWork interface {
	// Call runs work on host and answers with the Result the host gives it.
	Call(ctx context.Context, host string, work *fleetv1.Work) (*fleetv1.Result, error)
	// Send queues work in host's inbox and answers with its id. queued is true when the host holds no Take or did not
	// answer within fleetctl.CallTimeout, so the work waits in the host's inbox to land.
	Send(
		ctx context.Context,
		host string,
		work *fleetv1.Work,
	) (id string, queued bool, result *fleetv1.Result, err error)
	// Watch streams the deltas of req for a pane on host to send, until ctx ends, the host's stream ends or send fails.
	Watch(
		ctx context.Context,
		host string,
		req *vadav1.WatchConversationRequest,
		send func(*vadav1.WatchConversationResponse) error,
	) error
}

// routerUnavailableMessage is the message ReportSeen is refused with when there is no notice router.
const routerUnavailableMessage = "notice router unavailable"

// reportsUnavailableMessage is the message ReportRead and ReportInput are refused with when there is no report sink.
const reportsUnavailableMessage = "report sink unavailable"

// sendsUnavailableMessage is the message PaneSends is refused with when there is no sends reader.
const sendsUnavailableMessage = "pane sends unavailable"

// deskUnavailableMessage is the message WatchDesk is refused with when there is no desk hub.
const deskUnavailableMessage = "desk unavailable"

// keeperUnavailableMessage is the message Take, Report and the Hosts RPCs are refused with when there is no keeper.
const keeperUnavailableMessage = "fleet keeper unavailable"

// fleetService implements the Fleet RPCs over fleet. A nil fleet refuses ReportSeen and WatchDesk as unavailable, and a
// nil fleet or fleet.Keeper refuses Take and Report as unavailable.
type fleetService struct {
	fleet *Fleet
}

// hostsService implements the Hosts RPCs over fleet. A nil fleet or fleet.Keeper refuses List as unavailable,
// and a nil fleet or fleet.Work refuses Call, Send and Watch as unavailable.
type hostsService struct {
	manager *Manager
	fleet   *Fleet
}

// ReportSeen records that the caller's host saw the pane at the request's seen time. The caller's host is the one in
// the Vada-Host header: the relay sets it to the host it admitted, and the local socket sets it to the controller's
// name.
func (s *fleetService) ReportSeen(
	ctx context.Context,
	req *connect.Request[fleetv1.ReportSeenRequest],
) (*connect.Response[fleetv1.ReportSeenResponse], error) {
	if s.fleet == nil || s.fleet.Router == nil {
		return nil, refuse(connect.CodeUnavailable, routerUnavailableMessage)
	}
	host := req.Header().Get(protocol.HeaderHost)
	if host == "" {
		return nil, refuse(connect.CodeInvalidArgument, "the "+protocol.HeaderHost+" header names no host")
	}
	if live := req.Msg.Live; live != nil {
		if req.Msg.Pane != "" || req.Msg.Seen != 0 || req.Msg.ExpectedSession != "" ||
			live.Pane == "" || live.ClaudeSession == "" || live.Changed <= 0 {
			return nil, refuse(connect.CodeInvalidArgument, "invalid live pane report")
		}
		router, ok := s.fleet.Router.(interface {
			SeenLivePane(context.Context, notice.Key, string, int64)
		})
		if !ok {
			return nil, refuse(connect.CodeUnavailable, routerUnavailableMessage)
		}
		router.SeenLivePane(ctx, notice.Key{Pane: live.Pane, Host: host}, live.ClaudeSession, live.Changed)
		return connect.NewResponse(&fleetv1.ReportSeenResponse{LiveAccepted: true}), nil
	}
	key := notice.Key{Pane: req.Msg.GetPane(), Host: host}
	s.fleet.Router.SeenPane(ctx, key, req.Msg.GetSeen(), req.Msg.GetExpectedSession())
	return connect.NewResponse(&fleetv1.ReportSeenResponse{}), nil
}

// ReportRead records that the caller's host read the pane at the request's read time. The caller's host is the one in
// the Vada-Host header, as ReportSeen takes it.
func (s *fleetService) ReportRead(
	ctx context.Context,
	req *connect.Request[fleetv1.ReportReadRequest],
) (*connect.Response[fleetv1.ReportReadResponse], error) {
	if s.fleet == nil || s.fleet.Reports == nil {
		return nil, refuse(connect.CodeUnavailable, reportsUnavailableMessage)
	}
	host := req.Header().Get(protocol.HeaderHost)
	if host == "" {
		return nil, refuse(connect.CodeInvalidArgument, "the "+protocol.HeaderHost+" header names no host")
	}
	s.fleet.Reports.Read(ctx, notice.Key{Pane: req.Msg.GetPane(), Host: host}, req.Msg.GetRead())
	return connect.NewResponse(&fleetv1.ReportReadResponse{}), nil
}

// ReportInput records that the caller's host had input at the request's input time, with the view key the request names.
// The caller's host is the one in the Vada-Host header, as ReportSeen takes it.
func (s *fleetService) ReportInput(
	ctx context.Context,
	req *connect.Request[fleetv1.ReportInputRequest],
) (*connect.Response[fleetv1.ReportInputResponse], error) {
	if s.fleet == nil || s.fleet.Reports == nil {
		return nil, refuse(connect.CodeUnavailable, reportsUnavailableMessage)
	}
	host := req.Header().Get(protocol.HeaderHost)
	if host == "" {
		return nil, refuse(connect.CodeInvalidArgument, "the "+protocol.HeaderHost+" header names no host")
	}
	view := protocol.ViewKey{
		Pane:    req.Msg.GetViewPane(),
		Session: req.Msg.GetViewSession(),
	}
	s.fleet.Reports.Input(ctx, host, req.Msg.GetInput(), view)
	return connect.NewResponse(&fleetv1.ReportInputResponse{}), nil
}

// PaneSends answers the sends the caller's host recorded to the pane in the request's range, oldest first. The caller's
// host is the one in the Vada-Host header, as ReportSeen takes it. A store that cannot be read is unavailable, whatever
// the cause, since the sends only mark echoes and a node marks none on an unavailable answer. A cause other than a
// busy or missing store, such as a file that is not the store, is logged at error, since only a fix to the controller
// clears it.
func (s *fleetService) PaneSends(
	ctx context.Context,
	req *connect.Request[fleetv1.PaneSendsRequest],
) (*connect.Response[fleetv1.PaneSendsResponse], error) {
	if s.fleet == nil || s.fleet.Sends == nil {
		return nil, refuse(connect.CodeUnavailable, sendsUnavailableMessage)
	}
	host := req.Header().Get(protocol.HeaderHost)
	if host == "" {
		return nil, refuse(connect.CodeInvalidArgument, "the "+protocol.HeaderHost+" header names no host")
	}
	sends, err := s.fleet.Sends.PaneSends(ctx, host, req.Msg.GetPane(), req.Msg.GetFrom(), req.Msg.GetTo())
	if err != nil {
		if !errors.Is(err, store.ErrUnavailable) && s.fleet.Logger != nil {
			s.fleet.Logger.ErrorContext(ctx, "pane sends unreadable; echoes go unmarked", "host", host, "error", err)
		}
		return nil, refuse(connect.CodeUnavailable, err.Error())
	}
	resp := &fleetv1.PaneSendsResponse{Sends: make([]*fleetv1.PaneSend, 0, len(sends))}
	for _, send := range sends {
		resp.Sends = append(resp.Sends, &fleetv1.PaneSend{
			Text: send.Text, Client: send.Client, At: send.At, Message: send.Message,
		})
	}
	return connect.NewResponse(resp), nil
}

// Take streams the work the keeper queues for the caller's host, one Work to each message, until the caller goes. The
// caller's host is the one in the Vada-Host header, as ReportSeen takes it.
func (s *fleetService) Take(
	ctx context.Context,
	req *connect.Request[fleetv1.TakeRequest],
	stream *connect.ServerStream[fleetv1.TakeResponse],
) error {
	if s.fleet == nil || s.fleet.Keeper == nil {
		return refuse(connect.CodeUnavailable, keeperUnavailableMessage)
	}
	host := req.Header().Get(protocol.HeaderHost)
	if host == "" {
		return refuse(connect.CodeInvalidArgument, "the "+protocol.HeaderHost+" header names no host")
	}
	if err := s.fleet.Keeper.Take(ctx, host, stream.Send); err != nil {
		return fmt.Errorf("take for %s: %w", host, err)
	}
	return nil
}

// Report records one report of the caller's host with the keeper: its heartbeat, a pane report, or the Result of one
// Work. The caller's host is the one in the Vada-Host header, as ReportSeen takes it.
func (s *fleetService) Report(
	ctx context.Context,
	req *connect.Request[fleetv1.ReportRequest],
) (*connect.Response[fleetv1.ReportResponse], error) {
	if s.fleet == nil || s.fleet.Keeper == nil {
		return nil, refuse(connect.CodeUnavailable, keeperUnavailableMessage)
	}
	host := req.Header().Get(protocol.HeaderHost)
	if host == "" {
		return nil, refuse(connect.CodeInvalidArgument, "the "+protocol.HeaderHost+" header names no host")
	}
	if q := req.Msg.GetProviderQuota(); q != nil {
		if s.fleet.Subscription == nil {
			return nil, refuse(connect.CodeUnavailable, "subscription ledger unavailable")
		}
		if err := s.fleet.Subscription(ctx, host, q); err != nil {
			return nil, fmt.Errorf("provider quota: %w", err)
		}
		return connect.NewResponse(&fleetv1.ReportResponse{}), nil
	}
	resp, err := s.fleet.Keeper.Report(ctx, host, req.Msg)
	if err != nil {
		if errors.Is(err, fleetctl.ErrNoWatch) {
			return nil, refuse(connect.CodeNotFound, err.Error())
		}
		return nil, fmt.Errorf("report from %s: %w", host, err)
	}
	if hb := req.Msg.GetHeartbeat(); hb != nil && s.fleet.Checkouts != nil {
		resp.SessionDirs, err = s.fleet.Checkouts(ctx, host, hb.Checkouts)
		if err != nil {
			return nil, fmt.Errorf("checkout directories for %s: %w", host, err)
		}
	}
	return connect.NewResponse(resp), nil
}

// WatchDesk streams the desk's lines to the caller: the hello line, then each notice posted while the stream is open.
// The stream ends when the caller goes, when the desk hub closes, or when the stream falls behind.
func (s *fleetService) WatchDesk(
	ctx context.Context,
	_ *connect.Request[fleetv1.WatchDeskRequest],
	stream *connect.ServerStream[fleetv1.WatchDeskResponse],
) error {
	if s.fleet == nil || s.fleet.Desk == nil {
		return refuse(connect.CodeUnavailable, deskUnavailableMessage)
	}
	sub := s.fleet.Desk.Subscribe()
	defer sub.Close()
	for {
		select {
		case <-ctx.Done():
			return nil
		case b, ok := <-sub.Lines():
			if !ok {
				return nil
			}
			var line deskstream.Line
			if err := json.Unmarshal(b, &line); err != nil {
				return errors.Join(connect.NewError(connect.CodeInternal, fmt.Errorf("decode desk line: %w", err)))
			}
			if err := stream.Send(&fleetv1.WatchDeskResponse{
				LineKind:    deskLineKindOf(line.Kind),
				Host:        line.Host,
				NoticeState: noticeStateOf(line.State),
				Title:       line.Title,
				Body:        line.Body,
				Quiet:       line.Quiet,
			}); err != nil {
				return fmt.Errorf("send desk line: %w", err)
			}
		}
	}
}

// deskLineKindOf returns the DeskLineKind of the desk line kind, or DESK_LINE_KIND_UNSPECIFIED when kind names none.
func deskLineKindOf(kind string) fleetv1.DeskLineKind {
	switch kind {
	case deskstream.KindHello:
		return fleetv1.DeskLineKind_DESK_LINE_KIND_HELLO
	case deskstream.KindNotice:
		return fleetv1.DeskLineKind_DESK_LINE_KIND_NOTICE
	default:
		return fleetv1.DeskLineKind_DESK_LINE_KIND_UNSPECIFIED
	}
}

// noticeStateOf returns the NoticeState of the state a notice reports, or NOTICE_STATE_UNSPECIFIED when state is none of
// the states the desk stream carries.
func noticeStateOf(state string) fleetv1.NoticeState {
	switch state {
	case string(protocol.StateWaiting):
		return fleetv1.NoticeState_NOTICE_STATE_WAITING
	case string(protocol.StateDone):
		return fleetv1.NoticeState_NOTICE_STATE_DONE
	case limitQuestionState:
		return fleetv1.NoticeState_NOTICE_STATE_LIMITED
	case "firing":
		return fleetv1.NoticeState_NOTICE_STATE_FIRING
	case stateFailed:
		return fleetv1.NoticeState_NOTICE_STATE_FAILED
	case stateInterrupted:
		return fleetv1.NoticeState_NOTICE_STATE_INTERRUPTED
	case stateLost:
		return fleetv1.NoticeState_NOTICE_STATE_LOST
	default:
		return fleetv1.NoticeState_NOTICE_STATE_UNSPECIFIED
	}
}

// List returns each host the hosts file lists, heard or not, and each other host with a stored report or an unsettled
// item, with the state it last reported, as the keeper holds it.
func (s *hostsService) List(
	ctx context.Context,
	_ *connect.Request[fleetv1.HostsListRequest],
) (*connect.Response[fleetv1.HostsListResponse], error) {
	if s.fleet == nil || s.fleet.Keeper == nil {
		return nil, refuse(connect.CodeUnavailable, keeperUnavailableMessage)
	}
	hosts, err := s.fleet.Keeper.Hosts(ctx)
	if err != nil {
		return nil, fmt.Errorf("list hosts: %w", err)
	}
	return connect.NewResponse(&fleetv1.HostsListResponse{Hosts: hosts}), nil
}

// Call runs the request's Work on the host the request names, and answers with the Result the host gives it.
func (s *hostsService) Call(
	ctx context.Context,
	req *connect.Request[fleetv1.HostsCallRequest],
) (*connect.Response[fleetv1.HostsCallResponse], error) {
	if s.fleet == nil || s.fleet.Work == nil {
		return nil, refuse(connect.CodeUnavailable, keeperUnavailableMessage)
	}
	host := req.Msg.GetHost()
	result, err := s.fleet.Work.Call(ctx, host, req.Msg.GetWork())
	if err != nil {
		return nil, fmt.Errorf("call on %s: %w", host, err)
	}
	if models := result.GetConversationModels(); req.Msg.Work.GetConversationModels() != nil && models != nil &&
		result.Ok {
		var routing roles.Routing
		if s.manager != nil {
			routing, err = s.manager.routing()
		}
		result.Answer = &fleetv1.Result_ConversationModels{
			ConversationModels: conversationCatalog(models, routing, err),
		}
	}
	return connect.NewResponse(&fleetv1.HostsCallResponse{Result: result}), nil
}

// Send queues the request's Work in the inbox of the host the request names, and answers with the item's id, and
// whether the host was not connected or did not answer in time so the Work waits to land.
func (s *hostsService) Send(
	ctx context.Context,
	req *connect.Request[fleetv1.HostsSendRequest],
) (*connect.Response[fleetv1.HostsSendResponse], error) {
	if s.fleet == nil || s.fleet.Work == nil {
		return nil, refuse(connect.CodeUnavailable, keeperUnavailableMessage)
	}
	host := req.Msg.GetHost()
	id, queued, result, err := s.fleet.Work.Send(ctx, host, req.Msg.GetWork())
	if err != nil {
		return nil, fmt.Errorf("send to %s: %w", host, err)
	}
	return connect.NewResponse(&fleetv1.HostsSendResponse{Id: id, Queued: queued, Result: result}), nil
}

// Watch streams the deltas of the request's watch to the caller, one HostsWatchResponse to each delta the host gives,
// until the caller goes or the host's stream ends. A host stream that fails ends the caller's with the Connect error its
// failed Result names, as clientsend.ResultError gives it, so the caller sees the host's code and reason. A host stream
// that ends cleanly ends the caller's with no error.
func (s *hostsService) Watch(
	ctx context.Context,
	req *connect.Request[fleetv1.HostsWatchRequest],
	stream *connect.ServerStream[fleetv1.HostsWatchResponse],
) error {
	if s.fleet == nil || s.fleet.Work == nil {
		return refuse(connect.CodeUnavailable, keeperUnavailableMessage)
	}
	host := req.Msg.GetHost()
	send := func(delta *vadav1.WatchConversationResponse) error {
		return stream.Send(&fleetv1.HostsWatchResponse{Delta: delta})
	}
	if err := s.fleet.Work.Watch(ctx, host, req.Msg.GetRequest(), send); err != nil {
		var failed *fleetctl.WatchFailedError
		if errors.As(err, &failed) {
			return errors.Join(clientsend.ResultError(failed.Result))
		}
		return fmt.Errorf("watch on %s: %w", host, err)
	}
	return nil
}
