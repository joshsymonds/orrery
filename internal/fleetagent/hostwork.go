package fleetagent

import (
	"context"
	"net"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/node"
)

// HostWork is the host's side of the host-work kinds of Work. Answer runs every kind except attach, gate_attach and gone,
// and returns the Result the Work answers with. Link runs those three over the holder link: it returns a failed Result
// without dialing when the link cannot start, and otherwise it dials with dial, runs the splice on its own goroutine, and
// returns the ok Result, which for gone carries the exit record.
type HostWork interface {
	// Answer runs work, a Work of a kind other than attach, gate_attach and gone, and returns its Result.
	Answer(ctx context.Context, work *fleetv1.Work) *fleetv1.Result
	// Link runs work, a Work of kind attach, gate_attach or gone, over the connection dial returns.
	Link(ctx context.Context, work *fleetv1.Work, dial func(context.Context) (net.Conn, error)) *fleetv1.Result
}

// Compile-time check that the node Agent is the HostWork of its host.
var _ HostWork = (*node.Agent)(nil)
