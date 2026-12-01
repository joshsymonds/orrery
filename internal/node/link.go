package node

import (
	"context"
	"net"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Link runs the host-work item work of an attach, gate_attach or gone kind. It returns a failed Result without dialing
// when the link cannot start. Otherwise it dials the holder link with dial, runs the splice on its own goroutine, and
// returns the ok Result. It is a stub: it returns a failed Result, without dialing, whose detail names the method and wraps
// errors.ErrUnsupported.
func (a *Agent) Link(_ context.Context, work *fleetv1.Work, _ func(context.Context) (net.Conn, error)) *fleetv1.Result {
	return unsupported("Link", work)
}
