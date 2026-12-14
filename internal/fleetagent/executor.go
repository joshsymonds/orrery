package fleetagent

import (
	"context"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Executor reads the local installation and recovered owner on each beat.
// It must not dial or start a worker, or use the node's shared credential.
type Executor func(context.Context) (fleet.Authority, fleet.ExecutionPins, fleet.OwnerStatus, error)

func (cfg Config) features(ctx context.Context) *fleetv1.FleetFeatures {
	reader := fleet.ReadOnly{}.Advertise()
	if cfg.Executor == nil || cfg.Now == nil {
		return reader
	}
	host, pins, owner, err := cfg.Executor(ctx)
	if err != nil || host.Name != cfg.Host || host.LaunchedClass != "" ||
		!fleetinventory.SameBinding(
			host,
			owner.Authority,
		) || pins.Check(owner, cfg.Now(), fleettransport.ProtocolVersion) != nil {
		return reader
	}
	return fleet.Active{}.Advertise()
}
