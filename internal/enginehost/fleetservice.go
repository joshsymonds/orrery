package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/deskstream"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// Fleet is what the Fleet and Hosts services serve on a host. Router is the notice router that ReportSeen records each
// seen pane on, and Desk is the desk hub that WatchDesk streams the desk's lines from. Keeper is the controller's
// record that Take, Report and the Hosts RPCs answer from. A nil Router refuses ReportSeen as unavailable, a nil Desk
// refuses WatchDesk as unavailable, and a nil Keeper refuses Take, Report and the Hosts RPCs as unavailable.
type Fleet struct {
	Router Router
	Desk   *deskstream.Hub
	Keeper Keeper
}

// Keeper is what the Take and Report RPCs and the Hosts RPCs call: the controller's record of its hosts and of the
// inbox each host takes its work from, such as fleetctl.Keeper.
type Keeper interface {
	// Report records one report of host: its heartbeat, a pane report, or the Result of one Work.
	Report(ctx context.Context, host string, req *fleetv1.ReportRequest) error
	// Take streams the work queued for host to send, one Work to each call, until ctx ends or send fails.
	Take(ctx context.Context, host string, send func(*fleetv1.TakeResponse) error) error
	// QueueUpdate queues an UpdateOrrery that installs target on host by running argv, and returns the item's id. It also
	// settles each of supersedes that names an unsettled UpdateOrrery of host.
	QueueUpdate(ctx context.Context, host, target string, argv, supersedes []string) (id string, queued bool, err error)
	// Hosts returns the record of each host the hosts file lists, heard or not, and of each other host with a stored
	// report or an unsettled item, with the state it last reported and its unsettled items.
	Hosts(ctx context.Context) ([]*fleetv1.HostRecord, error)
}

// routerUnavailableMessage is the message ReportSeen is refused with when there is no notice router.
const routerUnavailableMessage = "notice router unavailable"

// deskUnavailableMessage is the message WatchDesk is refused with when there is no desk hub.
const deskUnavailableMessage = "desk unavailable"

// keeperUnavailableMessage is the message Take, Report and the Hosts RPCs are refused with when there is no keeper.
const keeperUnavailableMessage = "fleet keeper unavailable"

// fleetService implements the Fleet RPCs over fleet. A nil fleet refuses ReportSeen and WatchDesk as unavailable, and a
// nil fleet or fleet.Keeper refuses Take and Report as unavailable.
type fleetService struct {
	fleet *Fleet
}

// hostsService implements the Hosts RPCs over fleet. A nil fleet or fleet.Keeper refuses every RPC as unavailable.
type hostsService struct {
	fleet *Fleet
}

// ReportSeen records that the caller's host saw the pane at the request's seen time. The caller's host is the one in
// the Orrery-Host header: the relay sets it to the host it admitted, and the local socket sets it to the controller's
// name.
func (s *fleetService) ReportSeen(
	ctx context.Context,
	req *connect.Request[fleetv1.ReportSeenRequest],
) (*connect.Response[fleetv1.ReportSeenResponse], error) {
	if s.fleet == nil || s.fleet.Router == nil {
		return nil, refuseFleet(connect.CodeUnavailable, routerUnavailableMessage)
	}
	host := req.Header().Get(protocol.HeaderHost)
	if host == "" {
		return nil, refuseFleet(connect.CodeInvalidArgument, "the "+protocol.HeaderHost+" header names no host")
	}
	s.fleet.Router.Seen(ctx, notice.Key{Pane: req.Msg.GetPane(), Host: host}, req.Msg.GetSeen())
	return connect.NewResponse(&fleetv1.ReportSeenResponse{}), nil
}

// Take streams the work the keeper queues for the caller's host, one Work to each message, until the caller goes. The
// caller's host is the one in the Orrery-Host header, as ReportSeen takes it.
func (s *fleetService) Take(
	ctx context.Context,
	req *connect.Request[fleetv1.TakeRequest],
	stream *connect.ServerStream[fleetv1.TakeResponse],
) error {
	if s.fleet == nil || s.fleet.Keeper == nil {
		return refuseFleet(connect.CodeUnavailable, keeperUnavailableMessage)
	}
	host := req.Header().Get(protocol.HeaderHost)
	if host == "" {
		return refuseFleet(connect.CodeInvalidArgument, "the "+protocol.HeaderHost+" header names no host")
	}
	if err := s.fleet.Keeper.Take(ctx, host, stream.Send); err != nil {
		return fmt.Errorf("take for %s: %w", host, err)
	}
	return nil
}

// Report records one report of the caller's host with the keeper: its heartbeat, a pane report, or the Result of one
// Work. The caller's host is the one in the Orrery-Host header, as ReportSeen takes it.
func (s *fleetService) Report(
	ctx context.Context,
	req *connect.Request[fleetv1.ReportRequest],
) (*connect.Response[fleetv1.ReportResponse], error) {
	if s.fleet == nil || s.fleet.Keeper == nil {
		return nil, refuseFleet(connect.CodeUnavailable, keeperUnavailableMessage)
	}
	host := req.Header().Get(protocol.HeaderHost)
	if host == "" {
		return nil, refuseFleet(connect.CodeInvalidArgument, "the "+protocol.HeaderHost+" header names no host")
	}
	if err := s.fleet.Keeper.Report(ctx, host, req.Msg); err != nil {
		return nil, fmt.Errorf("report from %s: %w", host, err)
	}
	return connect.NewResponse(&fleetv1.ReportResponse{}), nil
}

// WatchDesk streams the desk's lines to the caller: the hello line, then each notice posted while the stream is open.
// The stream ends when the caller goes, when the desk hub closes, or when the stream falls behind.
func (s *fleetService) WatchDesk(
	ctx context.Context,
	_ *connect.Request[fleetv1.WatchDeskRequest],
	stream *connect.ServerStream[fleetv1.WatchDeskResponse],
) error {
	if s.fleet == nil || s.fleet.Desk == nil {
		return refuseFleet(connect.CodeUnavailable, deskUnavailableMessage)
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
				Kind:  line.Kind,
				Host:  line.Host,
				State: line.State,
				Title: line.Title,
				Body:  line.Body,
				Quiet: line.Quiet,
			}); err != nil {
				return fmt.Errorf("send desk line: %w", err)
			}
		}
	}
}

// List returns each host the hosts file lists, heard or not, and each other host with a stored report or an unsettled
// item, with the state it last reported and its unsettled UpdateOrrery items, as the keeper holds them.
func (s *hostsService) List(
	ctx context.Context,
	_ *connect.Request[fleetv1.HostsListRequest],
) (*connect.Response[fleetv1.HostsListResponse], error) {
	if s.fleet == nil || s.fleet.Keeper == nil {
		return nil, refuseFleet(connect.CodeUnavailable, keeperUnavailableMessage)
	}
	hosts, err := s.fleet.Keeper.Hosts(ctx)
	if err != nil {
		return nil, fmt.Errorf("list hosts: %w", err)
	}
	return connect.NewResponse(&fleetv1.HostsListResponse{Hosts: hosts}), nil
}

// QueueUpdate queues an UpdateOrrery in the inbox of the host the request names, and answers with the item's id.
func (s *hostsService) QueueUpdate(
	ctx context.Context,
	req *connect.Request[fleetv1.HostsQueueUpdateRequest],
) (*connect.Response[fleetv1.HostsQueueUpdateResponse], error) {
	if s.fleet == nil || s.fleet.Keeper == nil {
		return nil, refuseFleet(connect.CodeUnavailable, keeperUnavailableMessage)
	}
	host := req.Msg.GetHost()
	id, queued, err := s.fleet.Keeper.QueueUpdate(
		ctx, host, req.Msg.GetTargetBuild(), req.Msg.GetArgv(), req.Msg.GetSupersedes(),
	)
	if err != nil {
		return nil, fmt.Errorf("queue update on %s: %w", host, err)
	}
	return connect.NewResponse(&fleetv1.HostsQueueUpdateResponse{Id: id, Queued: queued}), nil
}

// refuseFleet returns the Connect error with code and message that a Fleet RPC is refused with.
func refuseFleet(code connect.Code, message string) error {
	return errors.Join(connect.NewError(code, errors.New(message)))
}
