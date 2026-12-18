package suite

import (
	"context"
	"errors"

	"github.com/joshsymonds/orrery/internal/journeys"
)

// The events fleet-work's actors emit and its verdict reads. Only peers on a
// worker report holds and work; only the owner releases the barrier.
//
//   - fleetDispatch, fleetDependent: Tool end from the Director's peer
//     (Role director) after a scoped tool call with an explicit Host. Data is
//     the id the tool returned.
//   - fleetStart hold: Barrier from the dispatched execution. Host is the host
//     name read inside it, Data its caller id and Attempt its process.
//   - fleetStart release: Barrier from the owner once both holds are recorded.
//   - fleetWorkDone end: Command whose Cause is the hold and Data the output.
//   - fleetDependentWork start and end: Command from the dependent execution.
//     Start is shaped like a hold; end carries the input it consumed, the
//     worker-a and worker-b outputs joined by a newline.
const (
	fleetStart         = "fleet-start"
	fleetDispatch      = "dispatch"
	fleetDependent     = "dispatch-dependent"
	fleetWorkDone      = "work"
	fleetDependentWork = "dependent"
)

var errFleetWorkPending = errors.New("fleet-work: not implemented")

// fleetWork has a registered Director dispatch simultaneous work to worker-a
// and worker-b, holds both on a real barrier, then dispatches work that needs
// both results.
func fleetWork() journeys.Scenario {
	return journeys.Scenario{
		Name:   "fleet-work",
		Groups: []string{"fleet"},
		Required: []string{
			"director-dispatch",
			"remote-placement",
			"overlap",
			"completion",
			"prerequisite",
		},
		Setup:   func(context.Context, journeys.Recorder) error { return errFleetWorkPending },
		Actor:   func(context.Context, journeys.Recorder) error { return errFleetWorkPending },
		Verdict: fleetWorkChecks,
		Cleanup: func(context.Context) error { return nil },
	}
}

func fleetWorkChecks([]journeys.Event) []journeys.Check { return nil }
