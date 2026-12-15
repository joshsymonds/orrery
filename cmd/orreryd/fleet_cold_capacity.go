package main

import (
	"context"
	"fmt"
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
type coldJournalState struct {
	head      coldHead
	freshness fleet.Freshness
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
	guest, complete := guestIdentity(slot, head.Target)
	state := coldJournalState{}
	if head.Observation != nil {
		state.freshness = head.Observation.Provider.Freshness
	}
	switch {
	case complete && coldVerifiedGuest(history, head):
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
func guestIdentity(slot fleetinstall.PremeasureIdentity, target fleet.CapacityIdentity) (fleetinstall.PremeasureIdentity, bool) {
	id := slot
	id.Generation = target.Generation
	id.LaunchOperation = target.LaunchID
	id.Region = target.Region
	id.Instance = target.ProviderID
	id.Name = target.Name
	return id, id.Valid()
}

// coldVerifiedGuest reports whether the head names one guest whose launch
// operation, generation and provider observation agree, and nothing is pending,
// open or uncertain against the slot. The launcher pin is independent of the
// journal and is checked by Measure before any reading is usable. A verified
// guest is only measured; the slot stays protected from work.
func coldVerifiedGuest(history fleet.CapacityHistory, head fleet.CapacitySnapshot) bool {
	obs := head.Observation
	target := head.Target
	if obs == nil || head.Pending != nil || head.Intervention != "" || head.EffectUncertain ||
		head.PlacementOpen || head.Draining || len(head.Fenced) != 0 {
		return false
	}
	if target.Machine.GetMachineId() == "" || target.Machine.GetIncarnation() == "" {
		return false
	}
	if obs.SafetyShutdown || obs.Presence != fleet.CapacityPresent || !obs.OwnershipVerified ||
		obs.CoveredOperation != target.LaunchID || !sameCapacityTarget(obs.Target, target) {
		return false
	}
	if obs.Provider.ListFailed || obs.Provider.Uncertain || !obs.Provider.Freshness.Authenticated {
		return false
	}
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
	if !history.Occupancy.Complete || len(history.Occupancy.Unresolved) != 0 {
		return false
	}
	for _, use := range history.Occupancy.Uses {
		if !sameCapacityTarget(use.Target, target) {
			return false
		}
	}
	return true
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
	obs := head.Observation
	if head.Pending != nil || head.Intervention != "" || head.EffectUncertain || head.PlacementOpen ||
		head.Target.Machine != nil || len(head.Fenced) != 0 {
		return false
	}
	if !history.Occupancy.Complete || len(history.Occupancy.Uses) != 0 || len(history.Occupancy.Unresolved) != 0 {
		return false
	}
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
	read := func(ctx context.Context) (coldJournalState, error) {
		history, err := journal.ReadCapacity(ctx, binding.Slot)
		if err != nil {
			return coldJournalState{}, fmt.Errorf("read capacity journal: %w", err)
		}
		return binding.derive(history)
	}
	seams := coldSeams{
		Head: func(ctx context.Context) (coldHead, error) {
			state, err := read(ctx)
			return state.head, err
		},
		Fresh: func(ctx context.Context, want fleetinstall.PremeasureIdentity) (fleet.Freshness, error) {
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
		},
		Pin:    remote.Pin,
		Origin: remote.Origin,
		Now:    now,
	}
	return newColdPorts(seams, handoff)
}
