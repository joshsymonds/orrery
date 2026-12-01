package node

import (
	"context"
	"errors"
	"fmt"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Answer runs the host-work item work of every kind except attach, gate_attach and gone, and returns the Result the item
// answers with. It is a stub: the Result is not ok, and its detail names the method and wraps errors.ErrUnsupported.
func (a *Agent) Answer(_ context.Context, work *fleetv1.Work) *fleetv1.Result {
	return unsupported("Answer", work)
}

// unsupported returns the failed Result that a stub method answers work with. Its detail names the method and wraps
// errors.ErrUnsupported.
func unsupported(method string, work *fleetv1.Work) *fleetv1.Result {
	err := fmt.Errorf("node: %s: %w", method, errors.ErrUnsupported)
	return &fleetv1.Result{Id: work.GetId(), Ok: false, Detail: err.Error()}
}
