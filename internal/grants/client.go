package grants

import (
	"context"

	"github.com/joshsymonds/orrery/internal/fleet"
)

// ClientGrant pairs restored custody with the complete committed attempt.
// Resolve from the journal, never from a completion message.
type ClientGrant struct {
	Lease fleet.ClientLease
	Use   fleet.Use
}

// ClientState describes the last authenticated process observation.
type ClientState uint8

// ClientUncertain retains custody until positive evidence arrives.
const (
	ClientUncertain ClientState = iota
	ClientRunning
	ClientExited
	ClientStopped
)

// ClientObservation is independently authenticated against the exact grant.
// Only positive terminal evidence permits settlement.
type ClientObservation struct {
	Grant         ClientGrant
	State         ClientState
	ObservationID string
	ExitCode      int
}

// ClientCustody observes existing grants only. Terminal consumes a separate
// authenticated event in ctx. Reconcile may run without a live stream.
type ClientCustody struct {
	Reclaim   func(context.Context, fleet.ClientAdmission, ClientGrant) error
	Stop      func(context.Context, ClientGrant) (ClientObservation, error)
	Terminal  func(context.Context, ClientGrant) (ClientObservation, error)
	Reconcile func(context.Context, ClientGrant) (ClientObservation, error)
}

// Complete requires every recovery and terminal observer.
func (c ClientCustody) Complete() bool {
	return c.Reclaim != nil && c.Stop != nil && c.Terminal != nil && c.Reconcile != nil
}

// TerminalFor compares an authenticated observation to independent durable
// custody. The broker must still claim settlement atomically.
func (o ClientObservation) TerminalFor(expected ClientGrant) bool {
	saved, observed := expected.Use, o.Grant.Use
	return o.ObservationID != "" && (o.State == ClientExited || o.State == ClientStopped) &&
		expected.Lease.Valid() && expected.Lease == o.Grant.Lease && expected.localPlacement() &&
		saved.DecisionID != "" && saved.DecisionID == observed.DecisionID &&
		saved.Snapshot.ID != "" && saved.Snapshot == observed.Snapshot &&
		saved.Version.RequestID == saved.Attempt.RequestID && saved.Version == observed.Version &&
		SameFleetAttempt(saved.Attempt, observed.Attempt) && samePlace(saved.Placement, observed.Placement)
}

func (g ClientGrant) localPlacement() bool {
	peer := g.Lease.Process
	attempt, place := g.Use.Attempt, g.Use.Placement
	return attempt.Machine.GetMachineId() == peer.MachineID && attempt.Machine.GetIncarnation() == peer.Incarnation &&
		place.RouteID != "" && place.HolderID == attempt.HolderID && len(place.DeviceIDs) == 0 &&
		place.Destination.GetMachineId() == peer.MachineID && place.Destination.GetIncarnation() == peer.Incarnation
}
