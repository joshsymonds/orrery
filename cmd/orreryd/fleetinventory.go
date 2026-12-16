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
	return verifiedServiceInventory(keeper, lookup, nil, source...)
}

// verifiedServiceInventory is serviceInventory with the controller's verified reviewed origin. A nil origin refuses
// reviewed dispatch; ordinary work is the same either way.
func verifiedServiceInventory(
	keeper *fleetctl.Keeper,
	lookup fleetinventory.Lookup,
	reviewed *reviewedOrigin,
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
		return verifiedWorkSite{site, source[0], reviewed}, nil
	}
}

// Reject a substituted occurrence before the lookup measures any worker.
type verifiedWorkSite struct {
	enginehost.FleetInventory
	source   fleettransport.BindingBuilder
	reviewed *reviewedOrigin
}

// Current takes the inventory's checked access first, so ordinary work is unchanged. Reviewed authority is added only by the
// verified origin and only for an approved reviewed original; a refusal returns no access at all.
func (s verifiedWorkSite) Current(
	ctx context.Context,
	grant fleettransport.Grant,
	route fleet.Route,
) (fleettransport.Access, error) {
	access, err := s.FleetInventory.Current(ctx, grant, route)
	if err != nil {
		return fleettransport.Access{}, fmt.Errorf("read inventory access: %w", err)
	}
	return s.reviewed.authorize(ctx, grant, route, access)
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
