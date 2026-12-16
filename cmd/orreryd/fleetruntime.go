package main

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

// OpenFleetRuntime is the unselected daemon assembly point, not an upgrade
// of an already serving legacy broker. The caller owns publication, draining
// listeners and closing the returned controller before sessions and store.
// Tests supply the same factories, judge, clock and transport barriers as the
// service. No default here opens a connection or selects a launcher.
func (h *sessionHost) OpenFleetRuntime(
	ctx context.Context, cfg enginehost.FleetCutoverConfig, peers ...hostrelay.FixedPeer,
) (*enginehost.RuledController, error) {
	if h.broker != nil {
		return nil, fleet.ErrRulingsUnavailable
	}
	if h.intervals != nil {
		cfg.Controller.Broker.Clock = h.intervals
	}
	if h.controllerHosts != nil {
		cfg.Controller.Driver.Hosts = h.controllerHosts
	}
	controller, err := enginehost.OpenFleetCutover(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open daemon fleet: %w", err)
	}
	h.broker = controller.Broker
	h.pools, h.live = controller.Managed, controller.Live
	h.steps, h.checks, h.commandRuns = controller.Steps, controller.Checks, controller.Commands
	h.warden, h.fleetWarden = controller.Watchdog, controller.Fleet
	h.fixedController = controller
	h.fixedPeers = peers
	return controller, nil
}

// The public Acquire endpoint must authenticate the caller through Shell, so cfg gets Shell when the fleet runtime is
// open. Internal producer services retain Managed and their durable work identity.
func (h *sessionHost) setShellPools(cfg *enginehost.ServeConfig) {
	if h.fixedController != nil {
		cfg.Pools = h.fixedController.Shell
		return
	}
	cfg.Pools = h.pools
}
