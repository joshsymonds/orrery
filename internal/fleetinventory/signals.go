package fleetinventory

import (
	"context"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
)

// Observer is bound by the controller to one existing authenticated node or SSH connection.
// It verifies Authority against the peer before returning capability or sample data.
// No address, program, credentials or new route can be supplied by the project.
type Observer interface {
	fleet.SampleSource
	Observe(context.Context, fleet.Authority, time.Time) (fleet.Observation, error)
}

// ObservationSources keeps the two trust paths separate; neither falls back to the other.
type ObservationSources struct {
	Node, SSH Observer
	Now       func() time.Time
}

// ClosedObserver cannot establish eligibility or report a successful empty sample.
type ClosedObserver struct{ fleet.ClosedSignals }

// Observe supplies no capabilities or authentication.
func (ClosedObserver) Observe(context.Context, fleet.Authority, time.Time) (fleet.Observation, error) {
	return fleet.Observation{}, fleet.ErrSignalsUnavailable
}
