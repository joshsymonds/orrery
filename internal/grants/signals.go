package grants

import (
	"context"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// SignalSnapshot is one consistent, detached broker cut, not the truncated FleetBoard.First.
// Private: only scoped, redacted projections may cross the service boundary.
type SignalSnapshot struct {
	ID        string
	At        time.Time
	Status    Status
	Machines  []FleetBoardMachine
	Classes   []FleetBoardClass
	Waiting   []BoardWait
	Running   []BoardRun
	Settling  []Settling
	Requests  map[string]*fleetv1.FleetRequest
	Attempts  map[string]fleet.AttemptKey     // by grant
	Samples   map[string]*fleetv1.FleetSample // by machine
	Pending   []*fleetv1.FleetRecord          // wakes, holds, next looks and unresolved outcomes
	Providers []fleet.Provider
}

// SnapshotSource returns every row, never a best-effort concatenation of live reads.
type SnapshotSource interface {
	SignalSnapshot(context.Context) (SignalSnapshot, error)
}

// SignalSnapshot refuses until the broker can capture a complete cut.
func (*Broker) SignalSnapshot(context.Context) (SignalSnapshot, error) {
	return SignalSnapshot{}, fleet.ErrSignalsUnavailable
}
