package fleetinstall

import (
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
)

// Fixed service roles include the compatible handshake version.
const (
	FixedOwner   = "orrery-owner/1"
	FixedJournal = "orrery-journal/1"
)

// Fixed identifies the service protocol on an authorized tailnet machine.
// Principal is its stable device ID. No process identity is inferred.
func (s ServiceIdentity) Fixed(protocol string) bool {
	return s.Principal != "" && s.Revision != "" && s.Process == "" &&
		s.Protocol == protocol && (protocol == FixedOwner || protocol == FixedJournal)
}

// FixedBinding is read from the private deployment on each side. Neither
// endpoint can populate the other's expectations over the wire.
type FixedBinding struct {
	Worker, Controller fleet.Authority
	Owner, Journal     ServiceIdentity
}

// Valid requires distinct, pinned machines with complementary roles.
func (b FixedBinding) Valid() bool {
	return b.Owner.Fixed(FixedOwner) && b.Journal.Fixed(FixedJournal) &&
		b.Owner.Principal != b.Journal.Principal && b.Worker.Name != b.Controller.Name &&
		fleetinventory.Pinned(b.Worker) && fleetinventory.Pinned(b.Controller) &&
		b.Worker.Machine.GetMachineId() != b.Controller.Machine.GetMachineId() &&
		b.Worker.Worker && !b.Worker.Controller && b.Controller.Controller && !b.Controller.Worker &&
		b.Worker.LaunchedClass == "" && b.Controller.LaunchedClass == ""
}

// Matches checks both live authorities against the deployment.
func (b FixedBinding) Matches(current FixedBinding) bool {
	return b.Valid() && b.Owner == current.Owner && b.Journal == current.Journal &&
		fleetinventory.SameBinding(
			b.Worker,
			current.Worker,
		) && fleetinventory.SameBinding(b.Controller, current.Controller)
}
