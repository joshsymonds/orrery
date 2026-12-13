package enginehost

import (
	"context"
	"net/http"

	"connectrpc.com/connect"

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
