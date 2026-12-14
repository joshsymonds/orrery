package main

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
)

// serviceInventory is the Inventory factory for OpenFleetRuntime. Keep the
// actual daemon environment and installation lookup, not a startup snapshot.
func serviceInventory(
	keeper *fleetctl.Keeper,
	lookup fleetinventory.Lookup,
) func(context.Context, enginehost.FleetInstallation, enginehost.FleetProvider) (enginehost.FleetSite, error) {
	return func(_ context.Context, in enginehost.FleetInstallation, provider enginehost.FleetProvider) (enginehost.FleetSite, error) {
		var heartbeat func(context.Context, string) (fleet.Peer, error)
		if keeper != nil {
			heartbeat = keeper.FleetPeer
		}
		site, err := enginehost.NewFleetInventory(in, provider, lookup, heartbeat)
		if err != nil {
			return nil, fmt.Errorf("open private service inventory: %w", err)
		}
		return site, nil
	}
}
