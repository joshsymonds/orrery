package fleet

import (
	"context"
	"errors"
	"time"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// ActiveInventory is the private installation side of FreshInventory. A
// candidate is a selector, not authority. Check independent reach, role,
// incarnation, boot, capabilities and policy before probing and again at use.
// Ready returns the authenticated peer for this candidate, not the last
// heartbeat for a name. Advertise only installed, usable owner support.
// Missing facts exclude that route; they never enable a local fallback.
type ActiveInventory interface {
	Negotiator
	Inventory(context.Context, Binding, time.Time) (InventoryVersion, error)
	Ready(context.Context, Candidate) (Peer, error)
	Live(context.Context, Candidate) (Candidate, error)
	ReadSample(context.Context, Candidate, Authority) (RawSample, error)
	BeforeUse(context.Context, Use) error
}

// ExecutionPins are installation identities, never supplied by a heartbeat.
type ExecutionPins struct {
	Helper, Runner, Capabilities, Policy *fleetv1.FleetComponent
}

// OwnerStatus is a current measurement from the trusted destination owner,
// independent of both the controller pins and any node heartbeat.
type OwnerStatus struct {
	WorkerProtocol uint32
	Authority      Authority
	Installed      ExecutionPins
	Peer           Peer
	Recovered      bool
}

// Check requires an authenticated owner with an installed helper, not merely
// a readable declaration or an installed binary without a supervisor.
func (pins ExecutionPins) Check(status OwnerStatus, now time.Time, workerProtocol uint32) error {
	if workerProtocol == 0 || status.WorkerProtocol != workerProtocol {
		return errors.New("incompatible worker protocol")
	}
	if !status.Recovered || !status.Authority.Worker || status.Authority.Controller {
		return errors.New("destination owner unavailable")
	}
	actual := status.Installed
	if !matchesComponent(pins.Helper, actual.Helper) || !matchesComponent(pins.Runner, actual.Runner) {
		return errors.New("installed helper or runner changed")
	}
	if !matchesComponent(pins.Capabilities, actual.Capabilities) || !matchesComponent(pins.Policy, actual.Policy) {
		return errors.New("installed capability or policy pin changed")
	}
	peer := status.Peer
	peer.AsOf = now
	if check := (Active{}).Negotiate(peer, Version); !check.Executable {
		return errors.New(check.Findings[0].Summary)
	}
	return nil
}

func matchesComponent(pin, actual *fleetv1.FleetComponent) bool {
	return pin.GetVersion() != "" && validDigest(pin.GetSha256()) && proto.Equal(pin, actual)
}
