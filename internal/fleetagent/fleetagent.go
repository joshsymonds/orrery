// Package fleetagent is the host's side of the fleet protocol: it reports the host's state to the controller and takes
// the work the controller queued for the host.
package fleetagent

import (
	"context"
	"errors"
	"log/slog"

	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/node"
)

// errAgentNotYet is what Report and Take return until their bodies are written.
var errAgentNotYet = errors.New("fleet agent: not implemented yet")

// Config is what the host's agent works with. Host is the orrery name of the host, which the agent names on each call
// through the Orrery-Host header, and Fleet is the client of the controller's Fleet service. Panes lists the host's
// panes, and Folders returns the folders under the host's roots and the roots themselves. Build is the full commit the
// running orrery was built from, or empty when unknown. StateDir is the directory the agent keeps its state in.
// RunUnit runs argv as the named unit, and UnitState returns the state the named unit is in. Clock supplies the timers
// the agent waits on, and Logger receives what the agent logs.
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
}

// Report sends one report of the host to the controller's Fleet service: its heartbeat, with its panes, load, memory,
// folders, roots and build, or a pane change, or the Result of one Work. The caller sends a heartbeat on each heartbeat
// interval. It returns the error the controller's Report answers with, or the error that ends the call.
func Report(_ context.Context, _ Config) error {
	return errAgentNotYet
}

// Take holds the controller's Take stream open for the host and runs each Work the controller queues for it, an
// UpdateOrrery by running its argv through RunUnit, then reports each run's Result back through Report. It returns when
// ctx ends or the stream ends with an error.
func Take(_ context.Context, _ Config) error {
	return errAgentNotYet
}
