package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	"github.com/joshsymonds/orrery/internal/fleettransport"
)

// exerciseFence joins the independent operator fence to the destination's
// exclusion. The controller's decision and the live spot route are the only
// inputs; readiness, a lease or a target never supplies a decision.
func (p ProofServicePorts) exerciseFence(
	state ControllerState,
	services InstalledServices,
) (enginehost.ProofOperatorFence, error) {
	if fleetinstall.Missing(state.Clock) {
		return nil, fleetproof.ErrUnavailable
	}
	exclusion, err := fleettransport.NewControllerActivity(liveRoute{services: services}, p.Decision)
	if err != nil {
		return nil, fleetproof.ErrUnavailable
	}
	return ExercisePorts{Exclusion: exclusion, Operator: p.Operator, Now: state.Clock.Now}.Fence()
}

// liveRoute is the destination's exclusion over the live spot route. It keeps
// no lease or route. Each call reads the connection's worker, refuses any
// identity or boot that is not that worker, and only then resolves the route
// of the current generation for it.
type liveRoute struct {
	services InstalledServices
}

var _ fleettransport.ActivityExclusion = liveRoute{}

// worker snapshots the connection's worker under the connection's lock. It
// refuses a connection that has no launched worker of the configured class.
func (r liveRoute) worker() (fleet.Authority, error) {
	conn := r.services.connection
	if conn == nil {
		return fleet.Authority{}, fleettransport.ErrActivityRefused
	}
	conn.mu.Lock()
	worker := conn.worker.Snapshot()
	conn.mu.Unlock()
	if worker.Name == "" || worker.Machine == nil || worker.BootID == "" ||
		worker.LaunchedClass == "" || worker.LaunchedClass != r.services.Provider.Class.Name {
		return fleet.Authority{}, fleettransport.ErrActivityRefused
	}
	return worker, nil
}

// exclusion resolves the current generation's verified route for worker and
// returns the destination's exclusion over that route alone.
func (r liveRoute) exclusion(ctx context.Context, worker fleet.Authority) (fleettransport.SSHActivity, error) {
	services := r.services.generation()
	if services.Spot == nil {
		return fleettransport.SSHActivity{}, fleettransport.ErrActivityRefused
	}
	route, err := services.Spot(ctx, worker)
	if err != nil || route == nil {
		return fleettransport.SSHActivity{}, errors.Join(fleettransport.ErrActivityRefused, err)
	}
	host := strings.ReplaceAll(services.Provider.Class.Address, "{name}", worker.Name)
	return fleettransport.SSHActivity{Owner: fleettransport.SSHOwner{
		Executable: services.SSHExecutable,
		Host:       host,
		SpotPin:    route.Pin,
		AuthenticatedPeer: func() (fleet.Authority, bool) {
			return worker, true
		},
	}}, nil
}

// owns reports whether id names exactly the live instance and machine.
func owns(worker fleet.Authority, id fleettransport.ActivityIdentity) bool {
	return id.Complete() && id.InstanceID == worker.Name &&
		id.MachineID == worker.Machine.GetMachineId() &&
		id.ProviderIncarnation == worker.Machine.GetIncarnation()
}

func (r liveRoute) Acquire(
	ctx context.Context,
	want fleettransport.ActivityIdentity,
) (fleettransport.ActivityLease, error) {
	worker, err := r.worker()
	if err != nil || !owns(worker, want) {
		return fleettransport.ActivityLease{}, fleettransport.ErrActivityRefused
	}
	exclusion, err := r.exclusion(ctx, worker)
	if err != nil {
		return fleettransport.ActivityLease{}, err
	}
	lease, err := exclusion.Acquire(ctx, want)
	if err != nil {
		return fleettransport.ActivityLease{}, fmt.Errorf("acquire destination activity: %w", err)
	}
	return lease, nil
}

func (r liveRoute) Recover(
	ctx context.Context,
	want fleettransport.ActivityIdentity,
) (fleettransport.ActivityLease, bool, error) {
	worker, err := r.worker()
	if err != nil || !owns(worker, want) {
		return fleettransport.ActivityLease{}, false, fleettransport.ErrActivityRefused
	}
	exclusion, err := r.exclusion(ctx, worker)
	if err != nil {
		return fleettransport.ActivityLease{}, false, err
	}
	recovered, ok, err := exclusion.Recover(ctx, want)
	if err != nil {
		return fleettransport.ActivityLease{}, false, fmt.Errorf("recover destination activity: %w", err)
	}
	return recovered, ok, nil
}

// Read and Release act only on a lease for the live instance and its boot.
func (r liveRoute) Read(
	ctx context.Context,
	lease fleettransport.ActivityLease,
) (fleettransport.ActivityReading, error) {
	worker, err := r.worker()
	if err != nil || !owns(worker, lease.Identity) || lease.BootID != worker.BootID {
		return fleettransport.ActivityReading{}, fleettransport.ErrActivityRefused
	}
	exclusion, err := r.exclusion(ctx, worker)
	if err != nil {
		return fleettransport.ActivityReading{}, err
	}
	reading, err := exclusion.Read(ctx, lease)
	if err != nil {
		return fleettransport.ActivityReading{}, fmt.Errorf("read destination activity: %w", err)
	}
	return reading, nil
}

func (r liveRoute) Release(ctx context.Context, lease fleettransport.ActivityLease) error {
	worker, err := r.worker()
	if err != nil || !owns(worker, lease.Identity) || lease.BootID != worker.BootID {
		return fleettransport.ErrActivityRefused
	}
	exclusion, err := r.exclusion(ctx, worker)
	if err != nil {
		return err
	}
	if err := exclusion.Release(ctx, lease); err != nil {
		return fmt.Errorf("release destination activity: %w", err)
	}
	return nil
}
