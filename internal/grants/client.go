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

type ClientState uint8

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

func (c ClientCustody) Complete() bool {
	return c.Reclaim != nil && c.Stop != nil && c.Terminal != nil && c.Reconcile != nil
}

// TerminalFor compares an authenticated observation to independent durable
// custody. The broker must still claim settlement atomically.
func (o ClientObservation) TerminalFor(expected ClientGrant) bool {
	u, v := expected.Use, o.Grant.Use
	p := expected.Lease.Process
	return o.ObservationID != "" && (o.State == ClientExited || o.State == ClientStopped) &&
		expected.Lease.Valid() && expected.Lease == o.Grant.Lease &&
		u.DecisionID != "" && u.DecisionID == v.DecisionID && u.Snapshot.ID != "" && u.Snapshot == v.Snapshot &&
		u.Version.RequestID == u.Attempt.RequestID && u.Version == v.Version &&
		SameFleetAttempt(u.Attempt, v.Attempt) && u.Attempt.Machine.GetMachineId() == p.MachineID &&
		u.Attempt.Machine.GetIncarnation() == p.Incarnation && u.Placement.RouteID != "" &&
		u.Placement.HolderID == u.Attempt.HolderID && len(u.Placement.DeviceIDs) == 0 &&
		u.Placement.Destination.GetMachineId() == p.MachineID && u.Placement.Destination.GetIncarnation() == p.Incarnation &&
		samePlace(u.Placement, v.Placement)
}
