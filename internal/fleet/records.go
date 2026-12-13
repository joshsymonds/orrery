package fleet

import (
	"context"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// History is the lossless unit of restart. The generated request and oneof
// record bodies are also the durable format. Entries are in sequence order
// starting at one, not ordered by peer clocks or collapsed to the last result.
type History struct {
	Request *fleetv1.FleetRequest
	Records []*fleetv1.FleetRecord
}

// Append names the head observed by the writer (zero for an empty history).
// The adapter must verify the sequence, links and ownership in one transaction.
type Append struct {
	RequestID        string
	ExpectedSequence int64
	Records          []*fleetv1.FleetRecord
}

// Journal is implemented outside fleet. SaveFleetRequest creates immutable
// work-key bindings atomically. AppendFleetRecords never replaces history.
// ReclaimFleet reads histories in arrival order; it does not reissue a grant,
// release a hold, infer success or replay an uncertain attempt.
type Journal interface {
	SaveFleetRequest(context.Context, *fleetv1.FleetRequest) error
	AppendFleetRecords(context.Context, Append) error
	ReadFleetHistory(context.Context, string) (History, error)
	ReadFleetPins(context.Context, *fleetv1.FleetWorkKey) (*fleetv1.FleetPins, error)
	ReclaimFleet(context.Context) ([]History, error)
}
