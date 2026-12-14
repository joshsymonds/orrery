package main

import (
	"errors"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
)

// fleetInstallation contains service dependencies, never request data.
// Lookup supplies fresh authenticated channels, reach and local policy.
// Owner routes only to the checked endpoint of the current grant.
type fleetInstallation struct {
	origins  enginehost.FleetOrigins
	lookup   fleetinventory.Lookup
	owner    fleettransport.OwnerHandoff
	source   fleettransport.BindingBuilder
	capacity capacityInputs
	proof    *enginehost.ProofInstallation
}

// bindInstallation checks wiring only. Consumers must restore broker and
// intent custody before publication and revalidate every binding at use.
func bindInstallation(in fleetInstallation) (*fleetInstallation, error) {
	if in.origins == nil || in.lookup == nil || in.source == nil || fleetinstall.Missing(in.owner) {
		return nil, errors.New("missing fleet origin, inventory, source or owner authority")
	}
	in.capacity = productionFleetInputs(&in)
	if in.capacity.unavailable != "" {
		return nil, errors.New("incomplete protected fleet provider: " + in.capacity.unavailable)
	}
	return &in, nil
}
