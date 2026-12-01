// Package fleetagent is the host's side of the fleet protocol: it reports the host's state to the controller and takes
// the work the controller queued for the host.
package fleetagent

import (
	"context"
	"log/slog"
	"net"

	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/node"
)

// Config is what the host's agent works with. Host is the orrery name of the host, which the agent names on each call
// through the Orrery-Host header, and Fleet is the client of the controller's Fleet service. Panes lists the host's
// panes, and Folders returns the folders under the host's roots and the roots themselves. Build is the full commit the
// running orrery was built from, or empty when unknown. StateDir is the directory the agent keeps its state in.
// RunUnit runs argv as the named unit, and UnitState returns the state the named unit is in. Clock supplies the timers
// the agent waits on, and Logger receives what the agent logs. HostWork answers the host-work Works the controller queues
// for the host: the kinds other than attach, gate_attach and gone, and those three, which it runs over a holder link.
// LinkDial dials the holder link of the Work whose id it is given, and returns the connection the link carries.
type Config struct {
	Host      string
	Fleet     fleetv1connect.FleetClient
	Panes     node.HostPanes
	Folders   func() (folders, roots []string)
	Build     string
	StateDir  string
	RunUnit   func(ctx context.Context, unit string, argv []string) error
	UnitState func(ctx context.Context, unit string) (string, error)
	Clock     holder.Clock
	Logger    *slog.Logger
	HostWork  HostWork
	LinkDial  func(ctx context.Context, id string) (net.Conn, error)
}
