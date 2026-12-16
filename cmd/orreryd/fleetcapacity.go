package main

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

// capacityInputs is the private cutover boundary, not configuration a project,
// route, command line or model can supply. Its zero value grants no effects.
type capacityInputs struct {
	provider    *fleetinstall.Provider
	source      *spotSource
	authority   enginehost.CapacityAuthority
	facts       enginehost.CapacityObserver
	guard       enginehost.CapacityGuard
	destruction fleettransport.DestructionVerifier
	// measure reads the newest published measurement port. Nil means a launched
	// guest is observed without measurement.
	measure     func() *spotPremeasure
	unavailable string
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
	clk := h.intervals
	if clk == nil {
		clk = clock.System{}
	}
	install := enginehost.FleetInstallation{Store: st, Clock: clk, Controller: controller,
		StateDir: stateDir, Getenv: getenv, Hosts: h.controllerHosts}
	provider, err := inputs.Provider(ctx, install)
	if !restored || err != nil || provider.Protect(ctx, h.broker) != nil {
		h.setClasses(getenv)
		h.closeLaunchedClasses("capacity restoration unavailable; launched classes closed")
		logger.ErrorContext(ctx, "capacity fence unavailable; serving without launched classes")
		return
	}
	launcher := provider.Launcher
	if launcher == nil {
		logger.InfoContext(
			ctx,
			"fleet observation only: no authorized adapter after restore",
			"provider",
			inputs.unavailable,
		)
		return
	}
	pin := launcher.Authority
	if launcher.Guard == nil {
		logger.WarnContext(ctx, "fleet slot protected without full private binding; restore binding before dispatch",
			"provider", inputs.unavailable)
	}
	h.capacity = &enginehost.CapacityController{
		Authority: pin,
		Observer:  launcher,
		Provider:  launcher,
		Journal:   st,
		Barrier:   h.broker,
		Signals:   provider.Signals,
	}
	h.lost.Managed = &enginehost.CapacityIncidents{Class: pin.Class.Name, Slot: pin.Slot, Control: h.capacity,
		Manages: h.broker.ManagesMachine, Wake: h.fleetWake.Wake}
}

func (h *sessionHost) closeLaunchedClasses(reason string) {
	classes := h.broker.Status().Classes
	h.broker.SetClasses(slices.DeleteFunc(slices.Clone(classes), hosts.Class.Launched), reason)
}

// A persisted binding can require protection even when private inputs have
// disappeared. It can never supply permission. Reject a changed slot rather
// than treating the new key as an independent vacancy.
func restoreBinding(
	inputs *capacityInputs,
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
			*inputs = capacityInputs{
				unavailable: inputs.unavailable,
				measure:     inputs.measure,
				authority: enginehost.CapacityAuthority{Slot: head.Slot,
					Class: fleet.Class{Name: head.Class, Launcher: head.Launcher, Reach: class.Reach}},
			}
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
func (p *privateCapacity) publish(view enginehost.CapacityView) {
	head := view.Snapshot
	if len(view.Owners.Occupancy.Unresolved) != 0 {
		return
	}
	var instances []grants.FleetInstance
	if head.Target.Machine != nil && head.Observation.Presence == fleet.CapacityPresent {
		instances = []grants.FleetInstance{{Name: head.Target.Name, State: string(store.FleetHostLive)}}
	}
	if p.inputs.unavailable != "" {
		view.Fault = p.inputs.unavailable
	}
	p.broker.SetInstances(head.Class, instances, view.Fault)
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
