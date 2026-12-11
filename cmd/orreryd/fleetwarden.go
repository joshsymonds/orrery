package main

import (
	"context"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

// fleetAlert heads the alert a fleet warden's tell is keyed by. The alert names the controller the fleet's warden runs on.
const fleetAlert = "fleet warden on "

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

// fleetOwner is how the fleet warden tells the owner what it has seen: each tell is one notice through router.
type fleetOwner struct {
	router     enginehost.Router
	controller string
}

// Tell routes the notice of a tell about the fleet on controller, with the warden's words and the board it read (see
// fleetNotice).
func (o fleetOwner) Tell(ctx context.Context, words, board string) {
	o.router.Notify(ctx, fleetNotice(o.controller, words, board))
}

// fleetNotice is the notice of a fleet warden's tell about the fleet on controller. It is keyed as the alert "fleet warden on
// <controller>" and is firing, as wardenNotice is. Its desk body and its push summary carry the warden's words, then the
// board it read. It offers no choice, and it is never watched or judged.
func fleetNotice(controller, words, board string) route.Notice {
	title := fleetAlert + controller
	text := words + "\n" + board
	return route.Notice{
		Key:   notice.Key{Alert: title},
		State: firing,
		Desk: func(context.Context) (deskstream.Notice, error) {
			return deskstream.Notice{Title: title, Body: text}, nil
		},
		Push: func(context.Context) (push.Notification, error) {
			return push.Notification{Project: title, State: protocol.State(firing), Summary: text}, nil
		},
	}
}

// startFleetWarden builds the fleet warden over the grants broker, steps and st. It launches and retires the machines of the
// classes on their launchers, and its steps run in home, the warden's home on controller (see wardenHome). Its owner is
// router, so each tell routes one notice (see fleetOwner), its launches' holders are kept under stateDir/fleet-launches on
// each launcher, and its looks wait on after. It takes up the launches a previous run left (see enginehost.FleetWarden.Resume),
// a failure to do so is logged and serving goes on, and then the broker's fleet wakes that waited reach it (see
// fleetWakeRelay). Close ends it at shutdown.
func (h *sessionHost) startFleetWarden(
	ctx context.Context,
	st *store.Store,
	steps enginehost.EvidenceSteps,
	router enginehost.Router,
	controller, stateDir string,
	home func(context.Context) (string, error),
	getenv func(string) string,
	after func(time.Duration) <-chan time.Time,
	logger *slog.Logger,
) {
	h.fleetWarden = enginehost.NewFleetWarden(enginehost.FleetWardenConfig{
		Broker: h.broker, Steps: steps, Store: st, Hosts: h.controllerHosts, Loss: h.lost,
		Owner: fleetOwner{router: router, controller: controller}, Home: home, Controller: controller,
		LaunchDir: filepath.Join(stateDir, "fleet-launches"), Getenv: getenv, After: after, Logger: logger,
	})
	if err := h.fleetWarden.Resume(ctx); err != nil {
		logger.ErrorContext(ctx, "resume fleet launches, serving anyway", "error", err)
	}
	h.fleetWake.set(ctx, h.fleetWarden)
}
