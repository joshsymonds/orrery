package main

import (
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
)

// workServices are produced together by the controller's immutable work
// authority. Lookup returns a fresh, privately owned Installation including
// disclosure policy. Resolve revalidates the same revision for custody.
type workServices struct {
	origins enginehost.FleetOrigins
	lookup  fleetinventory.Lookup
	source  fleettransport.BindingBuilder
	resolve fleetinstall.ResolveRoute
}

// deriveWork binds the authorized origin and release to runtime verification
// and locked exports. Construction attaches readers, it does not call them.
type deriveWork func(fleetinstall.VerifyRuntime, fleetinstall.Exports) (workServices, error)

// deriveInstallation is a passive assembly seam. A closed spot route must
// carry a diagnostic and cannot contribute any operational authority.
func deriveInstallation(
	work deriveWork, runtime fleetinstall.VerifyRuntime, exports fleetinstall.Exports,
	spot capacityInputs, now func() time.Time,
) (*fleetInstallation, error) {
	if work == nil || runtime == nil || fleetinstall.Missing(exports) || now == nil {
		return nil, errors.New("incomplete work derivation")
	}
	fixed, err := work(runtime, exports)
	if err != nil {
		return nil, err
	}
	routes, err := fleetinstall.NewRoutes(fixed.resolve, now)
	if err != nil {
		return nil, fmt.Errorf("bind owner routes: %w", err)
	}
	in := fleetInstallation{
		origins: fixed.origins, lookup: fixed.lookup, source: fixed.source, owner: routes, capacity: spot,
	}
	if spot.unavailable == "" {
		return bindInstallation(in)
	}
	if fixed.origins == nil || fixed.lookup == nil || fixed.source == nil {
		return nil, errors.New("missing fixed services")
	}
	// Preserve only the slot identity for the existing provider's Protect.
	in.capacity.guard = nil
	in.capacity = productionFleetInputs(&in)
	in.capacity.unavailable = spot.unavailable
	return &in, nil
}
