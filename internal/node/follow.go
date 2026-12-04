package node

import (
	"context"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Follow runs the follow work until it settles, and returns its Result, as fleetagent.HostWork describes it. It is not
// built yet: it pushes nothing and answers a failed Result coded unimplemented.
func (*Agent) Follow(
	_ context.Context,
	work *fleetv1.Work,
	_ func(context.Context, *fleetv1.Output) (*fleetv1.ReportResponse, error),
) *fleetv1.Result {
	return &fleetv1.Result{
		Id:         work.GetId(),
		ResultCode: fleetv1.ResultCode_RESULT_CODE_UNIMPLEMENTED,
		Detail:     "node: follow is not built yet",
	}
}
