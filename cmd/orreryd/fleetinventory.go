package main

import (
	"context"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
)

// serviceInventory is the Inventory factory for OpenFleetRuntime. Keep the
// actual daemon environment and installation lookup, not a startup snapshot.
func serviceInventory(
	keeper *fleetctl.Keeper,
	lookup fleetinventory.Lookup,
	source ...fleettransport.BindingBuilder,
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
		if len(source) == 0 {
			return site, nil
		}
		if len(source) != 1 || source[0] == nil {
			return nil, enginehost.ErrFleetRoute
		}
		return verifiedWorkSite{site, source[0]}, nil
	}
}

// Reject a substituted occurrence before the lookup measures any worker.
type verifiedWorkSite struct {
	enginehost.FleetInventory
	source fleettransport.BindingBuilder
}

func (s verifiedWorkSite) Inventory(
	ctx context.Context,
	binding fleet.Binding,
	at time.Time,
) (fleet.InventoryVersion, error) {
	builder, err := s.source(ctx, binding)
	if err != nil {
		return fleet.InventoryVersion{}, fmt.Errorf("%w: verify installed work: %w", fleet.ErrStaleRuling, err)
	}
	if builder == nil {
		return fleet.InventoryVersion{}, fleet.ErrStaleRuling
	}
	version, err := s.FleetInventory.Inventory(ctx, binding, at)
	if err != nil {
		return fleet.InventoryVersion{}, fmt.Errorf("read authorized inventory: %w", err)
	}
	return version, nil
}
