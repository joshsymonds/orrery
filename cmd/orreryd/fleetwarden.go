package main

import (
	"context"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// fleetWakeRelay hands the grants broker's fleet wakes to the fleet warden startFleetWarden sets. Until then the wakes
// wait, and set hands them on once the warden has resumed. It is safe from any goroutine and takes only its own lock.
type fleetWakeRelay struct {
	mu      sync.Mutex
	warden  *enginehost.FleetWarden
	pending []grants.FleetWake
}

// Wake hands wake to the fleet warden, or keeps it until set makes the warden. The warden's Wake is called under the lock,
// and the warden never calls back into the relay, so the lock cannot be held against itself.
func (r *fleetWakeRelay) Wake(ctx context.Context, wake grants.FleetWake) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.warden == nil {
		r.pending = append(r.pending, wake)
		return
	}
	r.warden.Wake(ctx, wake)
}

// set makes warden the fleet warden the wakes reach, and hands it the wakes that waited, in the order they came, from ctx.
func (r *fleetWakeRelay) set(ctx context.Context, warden *enginehost.FleetWarden) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.warden = warden
	for _, wake := range r.pending {
		warden.Wake(ctx, wake)
	}
	r.pending = nil
}

// startFleetWarden builds the fleet warden over the grants broker, steps and st. It launches and retires the machines of the
// classes on their launchers, and its steps run in home, the warden's home on controller (see wardenHome). It reaches the
// owner through owner, under the name "fleet warden on <controller>" (see wardenOwner), its launches' holders are kept
// under stateDir/fleet-launches on each launcher, and its looks wait on after. It takes up the launches a previous run left (see enginehost.FleetWarden.Resume),
// a failure to do so is logged and serving goes on, and then the broker's fleet wakes that waited reach it (see
// fleetWakeRelay). Close ends it at shutdown.
func (h *sessionHost) startFleetWarden(
	ctx context.Context,
	st *store.Store,
	steps enginehost.EvidenceSteps,
	owner enginehost.WardenOwner,
	controller, stateDir string,
	home func(context.Context) (string, error),
	getenv func(string) string,
	after func(time.Duration) <-chan time.Time,
	logger *slog.Logger,
) {
	cfg := enginehost.FleetWardenConfig{
		ObserveOnly: !h.legacyFleet && h.capacity == nil, Now: h.fleetNow,
		Broker: h.broker, Steps: steps, Store: st, Hosts: h.controllerHosts, Loss: h.lost,
		Owner: owner, Home: home, Controller: controller,
		LaunchDir: filepath.Join(stateDir, "fleet-launches"), Getenv: getenv, After: after, Logger: logger,
	}
	if h.capacity != nil {
		cfg.Capacity, cfg.CapacitySlot = h.capacity, h.capacity.Authority.Slot
		cfg.ManagedClass = h.capacity.Authority.Class.Name
	}
	h.fleetWarden = enginehost.NewFleetWarden(cfg)
	if err := h.fleetWarden.Resume(ctx); err != nil {
		if h.legacyFleet {
			// Wakes are still buffered. Withdraw the launchers before even a
			// forged result can name a class with an unrecovered holder.
			h.closeLaunchedClasses("fleet holder recovery failed; launched classes closed")
		}
		logger.ErrorContext(ctx, "resume fleet launches, serving anyway", "error", err)
	} else if h.legacyFleet {
		logger.InfoContext(ctx, "fleet pre-cutover: using configured private class launchers; no managed slot")
	}
	h.fleetWake.set(ctx, h.fleetWarden)
}
