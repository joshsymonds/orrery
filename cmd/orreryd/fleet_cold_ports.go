package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
)

// Cold ports read the equipment of one protected slot before any worker exists.
// Their boundaries, which every method below keeps:
//   - newColdPorts is passive. It checks that every seam is present and makes
//     no remote call, so restoring one controller never waits on a probe.
//   - Only Measure reads remote equipment. It asks the journal for the head,
//     refuses any identity other than the exact one named, and validates
//     freshness before the remote reads. The launcher pin is read and bound to
//     the identity before the origin probe is given that pin, and freshness is
//     validated again afterwards. A reading that fails any step is refused
//     rather than downgraded.
//   - A protected vacant or pending slot is reported as coldProtected without
//     any remote read. It is never a usable destination, and it is not an error.
//   - Deliver stages a usable reading for corroboration, settles it durably and
//     only then notifies installation. Notification never precedes settlement.
//
// How capacity supplies a protected adapter before a worker exists: capacity
// builds a coldPorts from its own journal and authenticated origin seams. That
// needs only the slot identity, never a worker, so the adapter exists as soon
// as the journal does. Its Measure answers coldProtected for a held slot, and
// the lifecycle in fleet_service_ports.go wraps the adapter in a coldService.
//
// These ports reuse the existing capacity journal and the authenticated origin
// exchange through the seams. Production selection is wired by a later task.

// coldHold is the journal's protection of a slot. Either hold keeps the slot
// out of use until its operation settles.
type coldHold int

const (
	coldNoHold coldHold = iota
	coldVacant
	coldPending
)

// coldHead is the journal head for the slot, read locally.
type coldHead struct {
	Identity fleetinstall.PremeasureIdentity
	Hold     coldHold
}

// coldDisposition separates three states that must not be confused. The zero
// value is unmeasured, so a reading that was never produced is never usable.
type coldDisposition int

const (
	coldUnmeasured coldDisposition = iota // not measured, or measurement refused
	coldProtected                         // vacant or pending; protected, never a destination
	coldUsable                            // measured, fresh, and correlated
)

// coldReading is the result of one Measure. Observation is meaningful only
// when Disposition is coldUsable.
type coldReading struct {
	Disposition coldDisposition
	Observation fleetinstall.PremeasureObservation
}

// coldOrigin is what the authenticated origin reports about the machine. It is
// read only after the launcher pin has been bound to the identity.
type coldOrigin struct {
	Machine     string
	KernelBoot  string
	Incarnation string
}

// coldSeams are the only remote or journal reads. Each is required; a nil seam
// refuses at construction and again at Measure, never silently.
type coldSeams struct {
	// Head reads the capacity journal head, locally.
	Head func(context.Context) (coldHead, error)
	// Fresh validates that the journal still names this generation and launch
	// operation, and reports the freshness window of that validation. Measure
	// calls it before and after the remote reads and keeps the second window.
	Fresh func(context.Context, fleetinstall.PremeasureIdentity) (fleet.Freshness, error)
	// Pin reads the verified launcher pin for the identity. Measure binds it to
	// the identity before Origin is called.
	Pin func(context.Context, fleetinstall.PremeasureIdentity) (fleetinstall.LaunchPin, error)
	// Origin probes the machine with the bound pin. It never runs with an
	// unbound pin.
	Origin func(context.Context, fleetinstall.PremeasureIdentity, fleetinstall.LaunchPin) (coldOrigin, error)
	Now    func() time.Time
}

// coldHandoff delivers a usable reading. Each stage is required.
type coldHandoff struct {
	// Stage hands the reading to the provider for corroboration.
	Stage func(context.Context, fleetinstall.PremeasureObservation) error
	// Settle is the durable write. Notify runs only after it succeeds.
	Settle func(context.Context, fleetinstall.PremeasureObservation) error
	// Notify is the availability notification to installation. It is the only
	// announcement of a usable reading, and it runs after settlement.
	Notify func(context.Context, fleetinstall.PremeasureObservation) error
}

type coldPorts struct {
	seams   coldSeams
	handoff coldHandoff
}

var (
	errColdPort        = errors.New("cold equipment port unavailable")
	errColdIncomplete  = errors.New("incomplete cold equipment binding")
	errColdGeneration  = errors.New("cold equipment binding from another generation")
	errColdIdentity    = errors.New("cold equipment binding names another slot")
	errColdProtected   = errors.New("cold equipment slot is protected, not a destination")
	errColdMeasurement = errors.New("cold equipment measurement refused")
)

// newColdPorts constructs without contacting anything. A missing seam refuses
// here, so Measure never discovers an absent port while a worker waits on it.
func newColdPorts(seams coldSeams, handoff coldHandoff) (coldPorts, error) {
	if !seams.complete() || !handoff.complete() {
		return coldPorts{}, errColdPort
	}
	return coldPorts{seams: seams, handoff: handoff}, nil
}

// Measure reads the equipment named by want. Its order is fixed: the identity
// is checked for shape, the journal head for the exact identity and hold,
// freshness before the remote reads, the pin and origin reads, freshness again,
// and finally the reading's own correlation.
func (p coldPorts) Measure(ctx context.Context, want fleetinstall.PremeasureIdentity) (coldReading, error) {
	if !p.seams.complete() {
		return coldReading{}, errColdPort
	}
	if err := ctx.Err(); err != nil {
		return coldReading{}, fmt.Errorf("measure cold equipment: %w", err)
	}
	if !want.Valid() {
		return coldReading{}, errColdIncomplete
	}
	head, err := p.seams.Head(ctx)
	if err != nil {
		return coldReading{}, fmt.Errorf("read capacity head: %w", err)
	}
	if err := coldHeadMatches(head, want); err != nil {
		return coldReading{}, err
	}
	if head.Hold != coldNoHold {
		return coldReading{Disposition: coldProtected}, nil
	}
	obs, err := p.readEquipment(ctx, want)
	if err != nil {
		return coldReading{}, err
	}
	if !obs.Usable(p.seams.Now()) {
		return coldReading{Disposition: coldUnmeasured}, errColdMeasurement
	}
	return coldReading{Disposition: coldUsable, Observation: obs}, nil
}

// coldHeadMatches refuses a journal head that names another generation or
// launch operation, and then any other difference in the exact identity.
func coldHeadMatches(head coldHead, want fleetinstall.PremeasureIdentity) error {
	if head.Identity.Generation != want.Generation || head.Identity.LaunchOperation != want.LaunchOperation {
		return errColdGeneration
	}
	if head.Identity != want {
		return errColdIdentity
	}
	return nil
}

// coldPinBinds reports whether the launcher pin names exactly the identity's
// operation, region, instance and name, and carries a key.
func coldPinBinds(pin fleetinstall.LaunchPin, want fleetinstall.PremeasureIdentity) bool {
	return pin.Operation == want.LaunchOperation && pin.Region == want.Region &&
		pin.Instance == want.Instance && pin.Name == want.Name && pin.Key != ""
}

// readEquipment performs the remote reads between two freshness validations.
// The pin is bound to the identity before the origin probe receives it. The
// reading is returned unchecked; Measure decides its usability.
func (p coldPorts) readEquipment(
	ctx context.Context,
	want fleetinstall.PremeasureIdentity,
) (fleetinstall.PremeasureObservation, error) {
	if _, err := p.seams.Fresh(ctx, want); err != nil {
		return fleetinstall.PremeasureObservation{}, fmt.Errorf("%w: %w", errColdMeasurement, err)
	}
	pin, err := p.seams.Pin(ctx, want)
	if err != nil {
		return fleetinstall.PremeasureObservation{}, fmt.Errorf("%w: launcher pin: %w", errColdMeasurement, err)
	}
	if !coldPinBinds(pin, want) {
		return fleetinstall.PremeasureObservation{}, fmt.Errorf(
			"%w: launcher pin names another target", errColdMeasurement)
	}
	origin, err := p.seams.Origin(ctx, want, pin)
	if err != nil {
		return fleetinstall.PremeasureObservation{}, fmt.Errorf("%w: origin: %w", errColdMeasurement, err)
	}
	fresh, err := p.seams.Fresh(ctx, want)
	if err != nil {
		return fleetinstall.PremeasureObservation{}, fmt.Errorf(
			"%w: generation changed during measurement: %w", errColdMeasurement, err)
	}
	return fleetinstall.PremeasureObservation{
		Identity:    want,
		Machine:     origin.Machine,
		KernelBoot:  origin.KernelBoot,
		Incarnation: origin.Incarnation,
		Pin:         pin,
		Freshness:   fresh,
	}, nil
}

// complete reports whether every seam is present. A zero value is incomplete.
func (s coldSeams) complete() bool {
	return s.Head != nil && s.Fresh != nil && s.Origin != nil && s.Pin != nil && s.Now != nil
}

// complete reports whether every handoff stage is present.
func (h coldHandoff) complete() bool {
	return h.Stage != nil && h.Settle != nil && h.Notify != nil
}

// Deliver hands a usable reading to installation. It refuses anything that is
// not usable and anything whose handoff stage is absent.
func (p coldPorts) Deliver(ctx context.Context, reading coldReading) error {
	if !p.seams.complete() || !p.handoff.complete() {
		return errColdPort
	}
	if reading.Disposition != coldUsable || !reading.Observation.Usable(p.seams.Now()) {
		return errColdMeasurement
	}
	if err := p.handoff.Stage(ctx, reading.Observation); err != nil {
		return fmt.Errorf("stage cold equipment: %w", err)
	}
	if err := p.handoff.Settle(ctx, reading.Observation); err != nil {
		return fmt.Errorf("settle cold equipment: %w", err)
	}
	return p.handoff.Notify(ctx, reading.Observation)
}
