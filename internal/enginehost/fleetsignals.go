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

// EstimatedStarter is an optional extension of CommandRunner. Never fall back to Start
// after receiving an explicit estimate, even a partial or all-zero estimate.
type EstimatedStarter interface {
	StartEstimated(ctx context.Context, caller string, argv []string, limit time.Duration, dir string,
		estimate *fleetv1.FleetDimensions) (*v1.RunCommandResponse, error)
}

// StartEstimated refuses before writing or queueing until the attempt sink is connected.
func (*CommandRuns) StartEstimated(context.Context, string, []string, time.Duration, string,
	*fleetv1.FleetDimensions) (*v1.RunCommandResponse, error) {
	return nil, fleet.ErrSignalsUnavailable
}

// SignalScope is verified server state, never decoded from selectors or a cursor.
type SignalScope struct {
	Session, Role, Project string
	Fleet                  bool
}

// SignalRead returns only redacted data within the verified scope. Stale snapshot
// bindings return FailedPrecondition; denied selectors return PermissionDenied.
type SignalRead[Q, R any] func(context.Context, SignalScope, *Q) (*R, error)

// SignalAccess keeps the legacy MachineReader unchanged. Resolve must authenticate
// the session or pane against current server state on every call including continuations.
type SignalAccess struct {
	Resolve   func(context.Context, store.EpicCaller) (SignalScope, error)
	Board     SignalRead[v1.WardenBoardRequest, v1.WardenBoardResponse]
	Estimates SignalRead[v1.RunEstimatesRequest, v1.RunEstimatesResponse]
	Now       SignalRead[v1.MachineNowRequest, v1.MachineNowResponse]
	History   SignalRead[v1.MachineHistoryRequest, v1.MachineHistoryResponse]
	Metrics   SignalRead[v1.CommandMetricsRequest, v1.CommandMetricsResponse]
}

// JudgeEvidence joins the complete cut with the evidence shared by fleet, host and watchdog.
type JudgeEvidence struct {
	Snapshot           grants.SignalSnapshot
	Focus              *v1.WardenBoardRequest
	Guidance, Outcomes []*v1.SignalDetail
	Pulses             map[string]*v1.RunPulse
	Feedback           map[string][]*fleetv1.FleetFeedback
}

// JudgePreview carries bounded rows, totals, omissions and the next scoped call.
type JudgePreview struct {
	Board *v1.WardenBoardResponse
	Next  *v1.WardenBoardRequest
}

// PreviewBuilder projects one authorized view without changing the broker cut.
type PreviewBuilder interface {
	Preview(context.Context, SignalScope, JudgeEvidence) (JudgePreview, error)
}

// ClosedPreview is the default until a redacting builder is supplied.
type ClosedPreview struct{}

// Preview never exposes raw judge evidence.
func (ClosedPreview) Preview(context.Context, SignalScope, JudgeEvidence) (JudgePreview, error) {
	return JudgePreview{}, fleet.ErrSignalsUnavailable
}

func scopedRead[Q, R any](ctx context.Context, service *machineService, req *connect.Request[Q], tool string,
	read SignalRead[Q, R]) (*connect.Response[R], error) {
	if err := service.ready(); err != nil {
		return nil, err
	}
	if read == nil {
		return nil, refuseEpic(connect.CodeUnimplemented, tool+" detail unavailable")
	}
	caller, ok := CallerOf(req.Header())
	if !ok || service.signals.Resolve == nil {
		return nil, refuseEpic(connect.CodePermissionDenied, "signal access denied")
	}
	scope, err := service.signals.Resolve(ctx, caller)
	if err != nil || scope.Session == "" || (!scope.Fleet && scope.Project == "") {
		return nil, refuseEpic(connect.CodePermissionDenied, "signal access denied")
	}
	msg, err := read(ctx, scope, req.Msg)
	if err != nil {
		var refusal *connect.Error
		if errors.As(err, &refusal) {
			return nil, err
		}
		return nil, refuseEpic(connect.CodeUnavailable, tool+" unavailable")
	}
	if msg == nil {
		return nil, refuseEpic(connect.CodeUnavailable, tool+" unavailable")
	}
	return connect.NewResponse(msg), nil
}

func (s *machineService) WardenBoard(ctx context.Context, req *connect.Request[v1.WardenBoardRequest]) (
	*connect.Response[v1.WardenBoardResponse], error) {
	return scopedRead(ctx, s, req, "warden_board", s.signals.Board)
}

func (s *machineService) RunEstimates(ctx context.Context, req *connect.Request[v1.RunEstimatesRequest]) (
	*connect.Response[v1.RunEstimatesResponse], error) {
	return scopedRead(ctx, s, req, "run_estimates", s.signals.Estimates)
}
