package main

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
)

// Capacity builds the cold ports for one protected slot from the capacity
// journal. The journal is the only source of the slot's identity and hold.
// Pin and Origin are supplied by the caller, independently of the journal, so
// the journal never answers for the remote machine.
//
// Derivation is conservative. The slot itself is named by the binding and the
// journal revision, so a vacant or pending slot is protected without any guest
// target. Only a head whose occupancy is proven empty is vacant. Only a verified
// guest, whose launch operation and provider observation agree, is measurable.
// Anything else that still has a reservation, open placement, uncertain effects,
// a shutdown, an unknown budget or an unproven absence is held as pending. A
// partial guest identity is never used as a destination or measurement key.

// coldBinding names the one slot and launcher that cold ports may read. It is
// configuration held by the caller, never a worker or a remote answer.
type coldBinding struct {
	Slot     fleet.CapacitySlot
	Class    string
	Launcher string
}

// coldRemote supplies the two remote reads. Both are required. They are not
// derived from the journal.
type coldRemote struct {
	Pin    func(context.Context, fleetinstall.PremeasureIdentity) (fleetinstall.LaunchPin, error)
	Origin func(context.Context, fleetinstall.PremeasureIdentity, fleetinstall.LaunchPin) (coldOrigin, error)
}

// coldJournalState is one derivation of the slot at its journal head.
// target is the journal's own target. It names the machine the journal has
// bound, and a reading of that guest must agree with it.
type coldJournalState struct {
	head      coldHead
	freshness fleet.Freshness
	target    fleet.CapacityIdentity
}

// derive reads the head of the slot from the journal history and sorts it into
// exactly one hold. A vacant or pending slot needs no complete guest identity,
// so the slot is protected even when no target exists. Only a verified guest
// with a complete identity may be measured (coldNoHold). An empty history, or a
// head bound to another slot, class or launcher, is refused. Empty history
// alone never authorizes anything.
func (b coldBinding) derive(history fleet.CapacityHistory) (coldJournalState, error) {
	n := len(history.Entries)
	if n == 0 {
		return coldJournalState{}, errColdIncomplete
	}
	head := history.Entries[n-1].After
	if head.Slot != b.Slot || head.Class != b.Class || head.Launcher != b.Launcher {
		return coldJournalState{}, errColdIdentity
	}
	slot := fleetinstall.PremeasureIdentity{
		Slot:            string(b.Slot),
		Class:           b.Class,
		Launcher:        b.Launcher,
		JournalRevision: head.Revision,
	}
	named := head.Target
	if launcherNamed(head) {
		named = head.Observation.Target
	}
	guest, complete := guestIdentity(slot, named)
	state := coldJournalState{target: head.Target}
	if head.Observation != nil {
		state.freshness = head.Observation.Provider.Freshness
	}
	switch {
	case complete && coldVerifiedGuest(history, head, named):
		state.head = coldHead{Identity: guest, Hold: coldNoHold}
	case coldProvablyVacant(history, head):
		state.head = coldHead{Identity: slot, Hold: coldVacant}
	default:
		identity := slot
		if complete {
			identity = guest
		}
		state.head = coldHead{Identity: identity, Hold: coldPending}
	}
	return state, nil
}

// guestIdentity names the guest in the slot's target. It is complete only when
// every field of the exact identity is present, so a partial target is never
// used as a destination or a measurement key.
func guestIdentity(
	slot fleetinstall.PremeasureIdentity,
	target fleet.CapacityIdentity,
) (fleetinstall.PremeasureIdentity, bool) {
	id := slot
	id.Generation = target.Generation
	id.LaunchOperation = target.LaunchID
	id.Region = target.Region
	id.Instance = target.ProviderID
	id.Name = target.Name
	return id, id.Valid()
}

// launcherNamed reports whether the pending launch's own observation names the
// guest. The journal holds the launch's generation and name, but no provider
// identity or machine yet, because the store records those only after ownership.
// The observation carries the launcher's ready identity for the same launch.
func launcherNamed(head fleet.CapacitySnapshot) bool {
	obs, t := head.Observation, head.Target
	return obs != nil && head.Pending != nil && head.Pending.Action == fleet.CapacityLaunch &&
		t.Generation != 0 && t.LaunchID != "" && head.Pending.OperationID == t.LaunchID &&
		t.ProviderID == "" && t.Machine == nil && obs.Target.Generation == t.Generation &&
		obs.Target.LaunchID == t.LaunchID && obs.Target.Name == t.Name
}

// coldVerifiedGuest reports whether the head names one guest whose launch
// operation, generation and provider observation agree, and nothing is open or
// uncertain against the slot. The guest is named by target, the journal target
// or, for a pending launch, the launcher-named observation. A guest whose machine
// is not yet bound needs no ownership: measuring it is what names the machine. A
// bound guest still needs ownership. The launcher pin is independent of the
// journal and is checked by Measure before any reading is usable. A verified
// guest is only measured; the slot stays protected from work.
func coldVerifiedGuest(history fleet.CapacityHistory, head fleet.CapacitySnapshot, target fleet.CapacityIdentity) bool {
	return coldVerifiedHead(head, target) &&
		coldVerifiedObservation(head.Observation, target) &&
		coldVerifiedOccupancy(history, head.Observation, target)
}

// coldVerifiedHead refuses a head that is not settled on the guest: an open
// intervention, placement, drain or fence, an unlaunched pending state, or a
// bound target whose machine and ownership are not verified.
func coldVerifiedHead(head fleet.CapacitySnapshot, target fleet.CapacityIdentity) bool {
	obs := head.Observation
	if obs == nil || head.Intervention != "" || head.EffectUncertain ||
		head.PlacementOpen || head.Draining || len(head.Fenced) != 0 {
		return false
	}
	if head.Pending != nil && !launcherNamed(head) {
		return false
	}
	if target.Machine != nil {
		if target.Machine.GetMachineId() == "" || target.Machine.GetIncarnation() == "" || !obs.OwnershipVerified {
			return false
		}
	}
	return true
}

// coldVerifiedObservation refuses an observation that does not show the guest
// present under its own operation, authenticated, with exactly the one provider
// instance the target names and no other occupant.
func coldVerifiedObservation(obs *fleet.CapacityObservation, target fleet.CapacityIdentity) bool {
	if obs.SafetyShutdown || obs.Presence != fleet.CapacityPresent ||
		obs.CoveredOperation != target.LaunchID || !sameCapacityTarget(obs.Target, target) {
		return false
	}
	if obs.Provider.ListFailed || obs.Provider.Uncertain || !obs.Provider.Freshness.Authenticated {
		return false
	}
	return coldVerifiedInstance(obs, target)
}

// coldVerifiedInstance refuses a provider listing that is not exactly the one
// spot instance the target names, or that shows any other occupant.
func coldVerifiedInstance(obs *fleet.CapacityObservation, target fleet.CapacityIdentity) bool {
	if len(obs.Provider.Instances) != 1 {
		return false
	}
	instance := obs.Provider.Instances[0]
	if instance.ID != target.ProviderID || instance.Pending || instance.Uncertain || !instance.Spot ||
		instance.Machine.GetMachineId() != target.Machine.GetMachineId() ||
		instance.Machine.GetIncarnation() != target.Machine.GetIncarnation() {
		return false
	}
	for _, occupant := range obs.Occupants {
		if occupant != target.ProviderID {
			return false
		}
	}
	return true
}

// coldVerifiedOccupancy refuses a history that is not complete, or that holds a
// use or an unresolved reservation the target does not own. An unbound target
// may keep only its own external instance.
func coldVerifiedOccupancy(
	history fleet.CapacityHistory,
	obs *fleet.CapacityObservation,
	target fleet.CapacityIdentity,
) bool {
	if !history.Occupancy.Complete {
		return false
	}
	for _, reservation := range history.Occupancy.Unresolved {
		if target.Machine != nil || !unboundInstance(reservation, obs, target) {
			return false
		}
	}
	for _, use := range history.Occupancy.Uses {
		if !sameCapacityTarget(use.Target, target) {
			return false
		}
	}
	return true
}

// unboundInstance reports whether an unresolved reservation is only the named
// guest's own instance, which the store keeps as external until ownership is
// verified. Only an unbound target can be matched this way: the instance is the
// one the launcher observation names, and reading it grants no work.
func unboundInstance(
	reservation fleet.CapacityReservation,
	obs *fleet.CapacityObservation,
	target fleet.CapacityIdentity,
) bool {
	return target.ProviderID != "" && reservation.State == "external" &&
		reservation.Name == target.ProviderID && reservation.Class == obs.Provider.Class
}

// sameCapacityTarget compares the fields that name one guest exactly.
func sameCapacityTarget(a, b fleet.CapacityIdentity) bool {
	return a.Generation == b.Generation && a.LaunchID == b.LaunchID && a.ProviderID == b.ProviderID &&
		a.Region == b.Region && a.Name == b.Name && a.Machine.GetMachineId() == b.Machine.GetMachineId() &&
		a.Machine.GetIncarnation() == b.Machine.GetIncarnation()
}

// coldProvablyVacant reports whether the head proves an empty, unguarded slot.
// Each condition is a refusal, not a score, so a single doubt keeps the slot
// occupied. A vacant hold is still protected: the ports never make it a
// destination.
func coldProvablyVacant(history fleet.CapacityHistory, head fleet.CapacitySnapshot) bool {
	return coldVacantHead(head) && coldVacantOccupancy(history) && coldVacantProvider(head.Observation)
}

// coldVacantHead refuses a head with a pending launch, an open intervention,
// placement, fence or machine binding, or an uncertain effect.
func coldVacantHead(head fleet.CapacitySnapshot) bool {
	return head.Pending == nil && head.Intervention == "" && !head.EffectUncertain && !head.PlacementOpen &&
		head.Target.Machine == nil && len(head.Fenced) == 0
}

// coldVacantOccupancy refuses a history that is not complete or that records
// any use or unresolved reservation.
func coldVacantOccupancy(history fleet.CapacityHistory) bool {
	return history.Occupancy.Complete && len(history.Occupancy.Uses) == 0 && len(history.Occupancy.Unresolved) == 0
}

// coldVacantProvider refuses an observation that is not an absent slot with no
// occupant, no provider instance, no safety shutdown, and a provider list that
// is complete, and it needs a known positive budget remaining.
func coldVacantProvider(obs *fleet.CapacityObservation) bool {
	if obs == nil || obs.Presence != fleet.CapacityAbsent || obs.SafetyShutdown ||
		len(obs.Occupants) != 0 || len(obs.Provider.Instances) != 0 ||
		obs.Provider.ListFailed || obs.Provider.Uncertain {
		return false
	}
	budget := obs.Provider.BudgetRemaining
	return budget != nil && *budget > 0
}

// newColdCapacityPorts builds cold ports whose Head and Fresh read only the
// journal and whose Pin and Origin are the caller's. Construction makes no call.
func newColdCapacityPorts(
	journal fleet.CapacityJournal,
	binding coldBinding,
	remote coldRemote,
	now func() time.Time,
	handoff coldHandoff,
) (coldPorts, error) {
	if journal == nil || binding.Slot == "" || binding.Class == "" || binding.Launcher == "" ||
		remote.Pin == nil || remote.Origin == nil {
		return coldPorts{}, errColdPort
	}
	read := coldJournalRead(journal, binding)
	witness := &coldWitness{first: map[fleetinstall.PremeasureIdentity]coldWitnessed{}}
	recheck := coldRecheck(read, witness)
	handoff.Stage = guardStage(recheck, handoff.Stage)
	handoff.Settle = guardStage(recheck, handoff.Settle)
	seams := coldSeams{
		Head: func(ctx context.Context) (coldHead, error) {
			state, err := read(ctx)
			return state.head, err
		},
		Fresh:  coldFresh(read),
		Pin:    remote.Pin,
		Origin: coldOriginSeam(read, remote, witness),
		Now:    now,
	}
	return newColdPorts(seams, handoff)
}

// coldJournalRead reads the slot's capacity journal and derives the binding's
// cold state from it.
func coldJournalRead(
	journal fleet.CapacityJournal,
	binding coldBinding,
) func(context.Context) (coldJournalState, error) {
	return func(ctx context.Context) (coldJournalState, error) {
		history, err := journal.ReadCapacity(ctx, binding.Slot)
		if err != nil {
			return coldJournalState{}, fmt.Errorf("read capacity journal: %w", err)
		}
		return binding.derive(history)
	}
}

// coldRecheck runs before any stage or settlement. It re-reads the journal, so
// a head that moved past the identity, or a machine or boot that changed since
// the first reading, refuses the reading.
func coldRecheck(
	read func(context.Context) (coldJournalState, error),
	witness *coldWitness,
) func(context.Context, fleetinstall.PremeasureObservation) error {
	return func(ctx context.Context, obs fleetinstall.PremeasureObservation) error {
		state, err := read(ctx)
		if err != nil {
			return err
		}
		if err := coldHeadMatches(state.head, obs.Identity); err != nil {
			return err
		}
		if state.head.Hold != coldNoHold {
			return errColdProtected
		}
		origin := coldOrigin{Machine: obs.Machine, KernelBoot: obs.KernelBoot, Incarnation: obs.Incarnation}
		if err := boundTo(state.target, origin); err != nil {
			return err
		}
		return witness.matches(obs.Identity, origin)
	}
}

// coldFresh reports the journal's freshness for an identity the head matches,
// and refuses one that is not authenticated.
func coldFresh(
	read func(context.Context) (coldJournalState, error),
) func(context.Context, fleetinstall.PremeasureIdentity) (fleet.Freshness, error) {
	return func(ctx context.Context, want fleetinstall.PremeasureIdentity) (fleet.Freshness, error) {
		state, err := read(ctx)
		if err != nil {
			return fleet.Freshness{}, err
		}
		if err := coldHeadMatches(state.head, want); err != nil {
			return fleet.Freshness{}, err
		}
		if !state.freshness.Authenticated {
			return fleet.Freshness{}, errColdMeasurement
		}
		return state.freshness, nil
	}
}

// coldOriginSeam reads the remote origin for a pin and refuses it unless the
// journal's bound machine agrees and the first reading of the guest still holds.
func coldOriginSeam(
	read func(context.Context) (coldJournalState, error),
	remote coldRemote,
	witness *coldWitness,
) func(context.Context, fleetinstall.PremeasureIdentity, fleetinstall.LaunchPin) (coldOrigin, error) {
	return func(
		ctx context.Context,
		id fleetinstall.PremeasureIdentity,
		pin fleetinstall.LaunchPin,
	) (coldOrigin, error) {
		state, err := read(ctx)
		if err != nil {
			return coldOrigin{}, err
		}
		origin, err := remote.Origin(ctx, id, pin)
		if err != nil {
			return coldOrigin{}, err
		}
		if err := boundTo(state.target, origin); err != nil {
			return coldOrigin{}, err
		}
		return origin, witness.admit(id, origin)
	}
}

// boundTo refuses a reading whose machine differs from the journal's bound
// machine. The instance is already fixed by the identity, which the pin binds.
// An unbound target has nothing to compare.
func boundTo(target fleet.CapacityIdentity, origin coldOrigin) error {
	if target.Machine == nil {
		return nil
	}
	if origin.Machine != target.Machine.GetMachineId() {
		return fmt.Errorf("%w: machine differs from the journal", errColdMeasurement)
	}
	return nil
}

// guardStage runs recheck before stage. A refused recheck stops the handoff.
func guardStage(
	recheck func(context.Context, fleetinstall.PremeasureObservation) error,
	stage func(context.Context, fleetinstall.PremeasureObservation) error,
) func(context.Context, fleetinstall.PremeasureObservation) error {
	if stage == nil {
		// A nil stage stays nil, so newColdPorts still refuses the handoff.
		return nil
	}
	return func(ctx context.Context, obs fleetinstall.PremeasureObservation) error {
		if err := recheck(ctx, obs); err != nil {
			return fmt.Errorf("recheck before handoff: %w", err)
		}
		return stage(ctx, obs)
	}
}

// coldWitnessed is the machine and boot first read for one guest, and whether
// a later reconnect has contradicted them. Once contradicted, the guest stays
// refused for this process, so neither the new nor the earlier reading is used.
type coldWitnessed struct {
	origin   coldOrigin
	conflict bool
}

// coldWitness keeps the first machine and boot read for each guest, ignoring the
// journal revision, so reconnects compare with it. It is in memory only.
type coldWitness struct {
	mu    sync.Mutex
	first map[fleetinstall.PremeasureIdentity]coldWitnessed
}

func coldGuestKey(id fleetinstall.PremeasureIdentity) fleetinstall.PremeasureIdentity {
	id.JournalRevision = 0
	return id
}

// admit records the first reading of the guest, or compares a later one with it.
func (w *coldWitness) admit(id fleetinstall.PremeasureIdentity, origin coldOrigin) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	key := coldGuestKey(id)
	prior, seen := w.first[key]
	if !seen {
		w.first[key] = coldWitnessed{origin: origin}
		return nil
	}
	if prior.conflict || prior.origin != origin {
		prior.conflict = true
		w.first[key] = prior
		return fmt.Errorf("%w: machine or boot changed across reconnects", errColdMeasurement)
	}
	return nil
}

// matches reports whether a reading agrees with the guest's first reading and
// that the guest has not been contradicted since.
func (w *coldWitness) matches(id fleetinstall.PremeasureIdentity, origin coldOrigin) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	prior, seen := w.first[coldGuestKey(id)]
	if !seen || prior.conflict || prior.origin != origin {
		return fmt.Errorf("%w: reading is not the guest's witnessed machine and boot", errColdMeasurement)
	}
	return nil
}
