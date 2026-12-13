package main

import (
	"context"
	"log/slog"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

// capacityInputs is the private cutover boundary, not configuration a project,
// route, command line or model can supply. Its zero value grants no effects.
type capacityInputs struct {
	legacyClasses bool
	authority     enginehost.CapacityAuthority
	facts         enginehost.CapacityObserver
	guard         enginehost.CapacityGuard
}

// Until R9, retain the shipped private class adapter. Cutover replaces this
// selection with the managed inputs; it never infers it from missing authority.
func productionFleetInputs() capacityInputs {
	return capacityInputs{legacyClasses: true}
}

// Even a partial managed input (including any class or inventory field
// without a slot) rules out the pre-cutover adapter.
func (inputs *capacityInputs) legacyOnly() bool {
	return inputs.legacyClasses && reflect.ValueOf(inputs.authority).IsZero() &&
		inputs.facts == nil && inputs.guard == nil
}

func (h *sessionHost) fleetNow() time.Time {
	if h.intervals != nil {
		return h.intervals.Now()
	}
	return time.Now()
}

// startFleet runs before any consumer receives Pools. Restore grants first,
// then latch the slot before readoption or any listing can place new work.
// FleetWarden.Resume subsequently recovers holders, reconciles and arms looks
// while broker wakes are still buffered.
func (h *sessionHost) startFleet(ctx context.Context, controller string, st *store.Store, stateDir string,
	getenv func(string) string, inputs capacityInputs, logger *slog.Logger,
) {
	h.legacyFleet = false
	restored := h.startBroker(ctx, controller, st, logger)
	h.setClasses(getenv)
	status := h.broker.Status()
	classes := status.Classes
	histories, err := st.ReclaimCapacity(ctx)
	head, ok := inputs.restoreBinding(histories, classes)
	if err != nil || !ok {
		// An unreadable journal may own any launched class. Do not give a
		// names-only reconciler one of those classes while serving control.
		const reason = "capacity restoration unavailable; launched classes closed"
		logger.ErrorContext(ctx, reason)
		h.closeLaunchedClasses(reason)
		return
	}
	pin := inputs.authority
	if pin.Slot == "" {
		h.legacyFleet = restored && inputs.legacyOnly() && status.ClassesErr == "" &&
			slices.ContainsFunc(classes, hosts.Class.Launched)
		if !h.legacyFleet {
			logger.InfoContext(ctx, "fleet observation only: no authorized adapter after restore")
		}
		return
	}
	if pin.Inventory == nil || inputs.facts == nil || inputs.guard == nil {
		logger.WarnContext(ctx, "fleet slot protected without full private binding; restore binding before dispatch")
	}
	class, _ := classNamed(classes, pin.Class.Name)
	launcher := &enginehost.CapacityLauncher{Authority: pin, Class: class, Hosts: h.controllerHosts,
		LaunchDir: filepath.Join(stateDir, "fleet-launches"), Now: h.fleetNow, Facts: inputs.facts, Guard: inputs.guard}
	h.capacity = &enginehost.CapacityController{
		Authority: pin,
		Observer:  launcher,
		Provider:  launcher,
		Journal:   st,
		Barrier:   h.broker,
		Signals:   enginehost.CapacitySignals{Now: h.fleetNow, Publish: h.publishCapacity},
	}
	h.lost.Managed = &enginehost.CapacityIncidents{Class: pin.Class.Name, Slot: pin.Slot, Control: h.capacity,
		Manages: h.broker.ManagesMachine, Wake: h.fleetWake.Wake}
	if _, err = h.broker.CloseCapacity(head); err != nil {
		h.pools = nil
		logger.ErrorContext(ctx, "capacity fence unavailable; serving without pools")
	}
}

func (h *sessionHost) closeLaunchedClasses(reason string) {
	classes := h.broker.Status().Classes
	h.broker.SetClasses(slices.DeleteFunc(slices.Clone(classes), hosts.Class.Launched), reason)
}

// A persisted binding can require protection even when private inputs have
// disappeared. It can never supply permission. Reject a changed slot rather
// than treating the new key as an independent vacancy.
func (inputs *capacityInputs) restoreBinding(
	histories []fleet.CapacityHistory,
	classes []hosts.Class,
) (fleet.CapacitySnapshot, bool) {
	pin := &inputs.authority
	head := fleet.CapacitySnapshot{Slot: pin.Slot, Class: pin.Class.Name, Launcher: pin.Class.Launcher}
	for _, history := range histories {
		if history.Slot == "" {
			continue
		}
		head = history.Entries[len(history.Entries)-1].After
		if pin.Slot == "" {
			class, _ := classNamed(classes, head.Class)
			*inputs = capacityInputs{authority: enginehost.CapacityAuthority{Slot: head.Slot,
				Class: fleet.Class{Name: head.Class, Launcher: head.Launcher, Reach: class.Reach}}}
		}
		if pin.Slot != head.Slot || pin.Class.Name != head.Class || pin.Class.Launcher != head.Launcher {
			return head, false
		}
	}
	return head, pin.Slot == "" || (pin.Class.Name != "" && pin.Class.Launcher != "")
}

// A managed listing never upserts legacy hosts. Project only the confirmed
// route; SetInstances cannot confer a permit. Preserve legacy reservations
// on the board until their separate recovery is complete.
func (h *sessionHost) publishCapacity(view enginehost.CapacityView) {
	head := view.Snapshot
	if len(view.Owners.Occupancy.Unresolved) != 0 {
		return
	}
	var instances []grants.FleetInstance
	if head.Target.Machine != nil && head.Observation.Presence == fleet.CapacityPresent {
		instances = []grants.FleetInstance{{Name: head.Target.Name, State: string(store.FleetHostLive)}}
	}
	h.broker.SetInstances(head.Class, instances, view.Fault)
}

func (h *sessionHost) listCapacity(ctx context.Context, logger *slog.Logger) {
	pin := h.capacity.Authority
	view, err := h.capacity.View(ctx, enginehost.CapacityCheck{Slot: pin.Slot})
	if err != nil {
		logger.WarnContext(ctx, "capacity listing unavailable")
		h.broker.SetInstances(pin.Class.Name, nil, "capacity listing unavailable")
	}
	if err != nil || !view.Snapshot.PlacementOpen || len(view.Snapshot.Wakes) > 0 {
		h.fleetWake.Wake(ctx, grants.FleetWake{Reasons: []grants.FleetWakeReason{"capacity list changed"}})
	}
}
