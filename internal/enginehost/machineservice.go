package enginehost

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// machineUnavailableMessage is the message every Machines RPC is refused with when there is no machine reader.
const machineUnavailableMessage = "machine reads unavailable"

// MachineReader is the set of machine reads the Machines service answers with. MachineReads satisfies it.
type MachineReader interface {
	MachineNow(ctx context.Context, req *v1.MachineNowRequest) (*v1.MachineNowResponse, error)
	MachineHistory(ctx context.Context, req *v1.MachineHistoryRequest) (*v1.MachineHistoryResponse, error)
	CommandMetrics(ctx context.Context, req *v1.CommandMetricsRequest) (*v1.CommandMetricsResponse, error)
}

// MachineReadBroker is the set of grants broker reads MachineReads makes. *grants.Broker satisfies it. Later reads add
// the broker reads they need to it.
type MachineReadBroker interface {
	FleetBoard() grants.FleetBoard
	GrantedRun(grant string) (grants.BoardRun, bool)
	GrantedRuns() []grants.GrantedRun
}

// MachineStore is the set of store reads MachineReads makes. *store.Store satisfies it.
type MachineStore interface {
	NewestHostHealth(ctx context.Context, host string) (store.HostHealth, bool, error)
	FleetHosts(ctx context.Context) ([]store.FleetHost, error)
	CommandRuns(ctx context.Context, repository, commandKey string, limit int) ([]store.ProcessRun, error)
	RunRulings(ctx context.Context, grant string) ([]store.RunRuling, error)
	HostHealthBetween(ctx context.Context, host string, from, to time.Time) ([]store.HostHealth, error)
	InstanceRuns(ctx context.Context, instance string, from, to time.Time) ([]store.ProcessRun, error)
	GrantRun(ctx context.Context, grant string) (store.ProcessRun, bool, error)
}

// MachineReads is the orreryd MachineReader: it answers the Machines reads from the grants broker, the store and the
// live runs. Broker, Store and Live are the reads' sources, and Now is the clock they are judged against.
type MachineReads struct {
	signer signalSigner
	Broker MachineReadBroker
	Store  MachineStore
	Live   *LiveRuns
	Now    func() time.Time
	// Guidance resolves only repository identities from the authorized cut.
	Guidance func(context.Context, GuidanceSource) (*v1.SignalDetail, error)
	// Observations supplies authenticated samples keyed by the trusted destination.
	Observations func(context.Context, string) (fleet.Observation, *fleetv1.FleetSample, error)
}

// machineService implements the Machines RPCs over reader. A nil reader answers every RPC as unavailable.
type machineService struct {
	reader  MachineReader
	signals SignalAccess
}

// ready returns the refusal every Machines RPC gets when there is no machine reader.
func (s *machineService) ready() error {
	if s.reader == nil {
		return refuseEpic(connect.CodeUnavailable, machineUnavailableMessage)
	}
	return nil
}

// MachineNow returns how the machine the request names is doing now, as the reader reads it.
func (s *machineService) MachineNow(
	ctx context.Context,
	req *connect.Request[v1.MachineNowRequest],
) (*connect.Response[v1.MachineNowResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if s.signals.Resolve != nil || req.Msg.GetPage() != nil || req.Msg.GetRequest() != "" || req.Msg.GetPart() != "" ||
		req.Msg.GetGrant() != "" {
		return scopedRead(ctx, s, req, "machine_now", s.signals.Now)
	}
	res, err := s.reader.MachineNow(ctx, req.Msg)
	if err != nil {
		return nil, machineReadError(err)
	}
	return connect.NewResponse(res), nil
}

// MachineHistory returns how the machine the request names has done over the window the request gives, as the reader
// reads it.
func (s *machineService) MachineHistory(
	ctx context.Context,
	req *connect.Request[v1.MachineHistoryRequest],
) (*connect.Response[v1.MachineHistoryResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if s.signals.Resolve != nil || req.Msg.GetPage() != nil || req.Msg.GetRequest() != "" || req.Msg.GetPart() != "" ||
		req.Msg.GetGrant() != "" ||
		len(req.Msg.GetSignals()) != 0 {
		return scopedRead(ctx, s, req, "machine_history", s.signals.History)
	}
	res, err := s.reader.MachineHistory(ctx, req.Msg)
	if err != nil {
		return nil, machineReadError(err)
	}
	return connect.NewResponse(res), nil
}

// CommandMetrics returns how the command the request names has run, as the reader reads it.
func (s *machineService) CommandMetrics(
	ctx context.Context,
	req *connect.Request[v1.CommandMetricsRequest],
) (*connect.Response[v1.CommandMetricsResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if s.signals.Resolve != nil || req.Msg.GetPage() != nil || req.Msg.GetRequest() != "" || req.Msg.GetPart() != "" {
		return scopedRead(ctx, s, req, "command_metrics", s.signals.Metrics)
	}
	res, err := s.reader.CommandMetrics(ctx, req.Msg)
	if err != nil {
		return nil, machineReadError(err)
	}
	return connect.NewResponse(res), nil
}

// machineReadError returns err as a Connect error. A Connect error the reader returned keeps its code, and any other
// error is internal. Either way the message is the text the reader gave, which the model reads.
func machineReadError(err error) error {
	var connectErr *connect.Error
	if errors.As(err, &connectErr) {
		return err
	}
	return errors.Join(connect.NewError(connect.CodeInternal, err))
}
