package enginehost

import (
	"context"
	"errors"
	"net/http"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/fleetproof"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// Only NewHandler mounts these. Enabling reads never enables control.
func mountFleetProof(mux *http.ServeMux, cfg ServeConfig) {
	control, receipts := cfg.FleetProofControl, cfg.FleetReceipts
	if control == nil {
		control = unavailableFleetProof{}
	}
	if receipts == nil {
		receipts = unavailableFleetProof{}
	}
	mux.Handle(enginev1connect.NewFleetProofControlHandler(control, cfg.Options...))
	mux.Handle(enginev1connect.NewFleetReceiptsHandler(receipts, cfg.Options...))
}

// ProofControl is for the authenticated controller session only. It has no
// step or command client. Never reflect arbitrary adapter errors into an RPC.
type ProofControl struct {
	Controller *ProofController
	Runner     fleetproof.Runner
}

// ExerciseFleet uses only the session's context, never request headers, to
// resolve authority. All work adapters share the same controller and queue.
func (service ProofControl) ExerciseFleet(ctx context.Context, req *connect.Request[v1.ExerciseFleetRequest]) (
	*connect.Response[v1.ExerciseFleetResponse], error,
) {
	if service.Controller == nil {
		return nil, refuseFleet(connect.CodeUnavailable, "fleet exercise control unavailable")
	}
	runner := service.Runner
	runner.Operator, runner.Admission, runner.Observer, runner.Disposable = service.Controller, service.Controller, service.Controller, service.Controller
	runner.QueueID, runner.Program, runner.Now = service.Controller.QueueID, service.Controller.Program, service.Controller.Now
	result, err := runner.Exercise(ctx, req.Msg)
	switch {
	case err == nil:
		return connect.NewResponse(result), nil
	case errors.Is(err, errProofDenied):
		return nil, refuseFleet(connect.CodePermissionDenied, errProofDenied.Error())
	case errors.Is(err, fleetproof.ErrConflict):
		return nil, refuseFleet(connect.CodeAlreadyExists, fleetproof.ErrConflict.Error())
	case errors.Is(err, fleetproof.ErrScenario):
		return nil, refuseFleet(connect.CodeFailedPrecondition, fleetproof.ErrScenario.Error())
	case errors.Is(err, fleetproof.ErrUnpublished):
		return nil, refuseFleet(connect.CodeAborted, fleetproof.ErrUnpublished.Error())
	case errors.Is(err, errProofProtocol):
		return nil, refuseFleet(connect.CodeFailedPrecondition, errProofProtocol.Error())
	case errors.Is(err, errProofSafety):
		return nil, refuseFleet(connect.CodeFailedPrecondition, errProofSafety.Error())
	case errors.Is(err, errProofRoute):
		return nil, refuseFleet(connect.CodeFailedPrecondition, errProofRoute.Error())
	default:
		return nil, refuseFleet(connect.CodeUnavailable, fleetproof.ErrUnavailable.Error())
	}
}

type unavailableFleetProof struct{}

func (unavailableFleetProof) ExerciseFleet(context.Context, *connect.Request[v1.ExerciseFleetRequest]) (
	*connect.Response[v1.ExerciseFleetResponse], error,
) {
	return nil, refuseFleet(connect.CodeUnavailable, "fleet exercise control unavailable")
}

func (unavailableFleetProof) GetFleetReceipt(context.Context, *connect.Request[v1.GetFleetReceiptRequest]) (
	*connect.Response[v1.GetFleetReceiptResponse], error,
) {
	return nil, refuseFleet(connect.CodeUnavailable, "fleet receipt reader unavailable")
}
