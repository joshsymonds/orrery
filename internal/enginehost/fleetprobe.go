package enginehost

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleethost"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// FleetNodeObserver uses the existing node inbox. The controller must have
// independent, current authentication for this node; a heartbeat, a matching
// inbox name or possession of a shared fleet secret alone is not a binding.
// stateDir is the private node state directory already allowed by checkPaths,
// not a project root. Do not broaden the node's directory permissions.
func FleetNodeObserver(policy fleetinventory.ProbePolicy, host *fleethost.Host, stateDir string,
	peer func(*fleethost.Host) (fleet.Authority, bool)) fleetinventory.Remote {
	if host == nil || peer == nil || !filepath.IsAbs(stateDir) || filepath.Clean(stateDir) != stateDir ||
		stateDir == "/" {
		return policy.Node(nil)
	}
	return policy.Node(nodeProbe{host: host, peer: peer, stateDir: stateDir})
}

type nodeProbe struct {
	stateDir string
	host     *fleethost.Host
	peer     func(*fleethost.Host) (fleet.Authority, bool)
}

func (n nodeProbe) Peer() (fleet.Authority, bool) {
	binding, ok := n.peer(n.host)
	return binding, ok && binding.Name == n.host.Name()
}

func (n nodeProbe) Command(ctx context.Context, call hostexec.CommandCall) ([]byte, error) {
	call.Dir = n.stateDir
	out, err := n.host.Exec().Command(ctx, call)
	if err != nil {
		return nil, fmt.Errorf("node observation: %w", err)
	}
	return out, nil
}

// FleetProbe is bound to one route by the executor, not by a work program.
// Current supplies a fresh private Reader snapshot (including provider and
// hold facts) on each call. Never use Candidate.Inventory as authority.
// Use this same SampleSource both during execution and for destination load.
type FleetProbe struct {
	Candidate           fleet.Candidate
	Current             func(context.Context) (fleet.Inventory, error)
	Origin, Destination fleetinventory.Observer
	Now                 func() time.Time
}

type probeRoute struct {
	candidate      fleet.Candidate
	origin, worker fleet.Authority
}

func (p FleetProbe) route(ctx context.Context, previous *probeRoute) (probeRoute, error) {
	if p.Current == nil || p.Now == nil || p.Destination == nil {
		return probeRoute{}, fmt.Errorf(
			"unknown destination channel or private mapping: %w",
			fleet.ErrSignalsUnavailable,
		)
	}
	inv, err := p.Current(ctx)
	if err != nil {
		var refusal observationError
		if errors.As(err, &refusal) {
			return probeRoute{}, refusal
		}
		return probeRoute{}, errors.New("private inventory unavailable")
	}
	inv.Facts.AsOf = p.Now()
	candidate := p.Candidate
	candidate.Inventory = inv
	origin, worker, denied := (fleet.Constraints{}).ProbeRoute(candidate)
	if len(denied) != 0 {
		return probeRoute{}, fmt.Errorf("observation refused: %s", denied[0].Summary)
	}
	if !fleetinventory.Pinned(origin) || !fleetinventory.Pinned(worker) {
		return probeRoute{}, errors.New("unknown destination or origin identity")
	}
	if previous != nil &&
		(!fleetinventory.SameBinding(origin, previous.origin) || !fleetinventory.SameBinding(worker, previous.worker)) {
		return probeRoute{}, errors.New("stale mapping during observation")
	}
	return probeRoute{candidate: candidate, origin: origin, worker: worker}, nil
}

// Live returns a candidate for the ordinary R1 Constraints.Check. Neither
// the offline Reader nor Check itself has any path to a live probe.
func (p FleetProbe) Live(ctx context.Context) (fleet.Candidate, error) {
	route, err := p.route(ctx, nil)
	if err != nil {
		return fleet.Candidate{}, err
	}
	var origin fleet.Observation
	if route.origin.Name != route.worker.Name {
		if p.Origin == nil {
			return fleet.Candidate{}, errors.New("unknown origin channel")
		}
		origin, err = p.Origin.Observe(ctx, route.origin, route.candidate.Inventory.Facts.AsOf)
		if err != nil {
			return fleet.Candidate{}, fmt.Errorf("observe origin: %w", err)
		}
		route, err = p.route(ctx, &route)
		if err != nil {
			return fleet.Candidate{}, err
		}
	}
	worker, err := p.Destination.Observe(ctx, route.worker, route.candidate.Inventory.Facts.AsOf)
	if err != nil {
		return fleet.Candidate{}, fmt.Errorf("observe destination: %w", err)
	}
	route, err = p.route(ctx, &route)
	if err != nil {
		return fleet.Candidate{}, err
	}
	if route.origin.Name == route.worker.Name {
		origin = worker
	}
	facts := &route.candidate.Inventory.Facts
	facts.Origin, facts.Machines = origin, []fleet.Observation{worker}
	return route.candidate, nil
}

// ReadSample never substitutes the controller or forwarding PC, including
// when a destination stops answering or the private route is withdrawn.
func (p FleetProbe) ReadSample(ctx context.Context, host fleet.Authority) (fleet.RawSample, error) {
	route, err := p.route(ctx, nil)
	if err != nil {
		return fleet.RawSample{}, err
	}
	if !fleetinventory.SameBinding(host, route.worker) {
		return fleet.RawSample{}, errors.New("stale destination mapping")
	}
	sample, err := p.Destination.ReadSample(ctx, host)
	if err != nil {
		return fleet.RawSample{}, fmt.Errorf("sample destination: %w", err)
	}
	if _, err = p.route(ctx, &route); err != nil {
		return fleet.RawSample{}, err
	}
	return sample, nil
}

// Only fixed, controller-authored diagnostics may cross the board boundary.
type observationError struct{ error }
