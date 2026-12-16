package main

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
)

// ControllerState comes from the ordinary daemon before managed publication.
type ControllerState struct {
	enginehost.FleetInstallation
	Machines hosts.File
	Relay    *hostrelay.Relay
	// Reviewed is the late-bound reviewed authority of the composition. Nil refuses reviewed work.
	Reviewed *reviewedSource
}

// SpotInstallation owns a single protected slot. Current reopens custody
// against live provider ownership for every use, including reconnect.
type SpotInstallation struct {
	Bootstrap     func(context.Context, fleet.Authority) error
	Serve         func(context.Context, fleet.Authority) error
	Ready         func(context.Context, func(context.Context) (fleetinstall.SpotRecord, error)) (fleetinstall.RouteBinding, error)
	Provider      fleetinstall.Provider
	Current       func(context.Context, fleet.Authority) (*fleetinstall.SpotRoute, error)
	SSHExecutable string
	Exchange      fleetinstall.ExportStream
}

// ControllerSources are construction seams for service-owned readers.
// Register binds purpose-specific clients on the existing relay. Journal
// reads remain under sessionHost.serveFixed after controller recovery.
type ControllerSources struct {
	Readers  func(context.Context, ControllerState) (InstalledServices, error)
	Register func(context.Context, *hostrelay.Relay, hostrelay.FixedPeer) (FixedService, error)
	Tools    func(context.Context, ControllerState, FixedService) (fleetinstall.DeploymentPorts, error)
	Spot     func(context.Context, ControllerState) (SpotInstallation, error)
}

type ControllerServices struct {
	InstalledServices
	Tools         map[string]fleetinstall.DeploymentPorts
	SpotExchange  fleetinstall.ExportStream
	spotBootstrap func(context.Context, fleet.Authority) error
	spotServe     func(context.Context, fleet.Authority) error
	spotReady     func(context.Context, func(context.Context) (fleetinstall.SpotRecord, error)) (fleetinstall.RouteBinding, error)
	Unavailable   map[string]error
	// measure is the measurement-only port of the newest connection. It reads a
	// launched guest before ownership and carries no transfer.
	measure *spotPremeasure
	// live is the handle of the snapshots this value belongs to. Nil means the
	// value is its own only snapshot.
	live *controllerLive
}

// NewControllerServices constructs passive adapters only. Route-specific
// failures stay visible without suppressing other routes or relay traffic.
func NewControllerServices(
	ctx context.Context,
	state ControllerState,
	sources ControllerSources,
) (ControllerServices, error) {
	if err := ctx.Err(); err != nil {
		return ControllerServices{}, fmt.Errorf("construct services: %w", err)
	}
	if state.Store == nil || fleetinstall.Missing(state.Clock) || state.Controller == "" ||
		state.Controller != state.Machines.Name || sources.Readers == nil {
		return ControllerServices{}, errors.New("missing daemon installation readers")
	}
	base, err := sources.Readers(ctx, state)
	if err != nil {
		return ControllerServices{}, fmt.Errorf("read controller installation: %w", err)
	}
	if !base.complete() || base.Runtime.Deployment == nil || base.Evaluate != nil {
		return ControllerServices{}, errors.New("incomplete release authority or controller evaluator")
	}
	out := ControllerServices{
		InstalledServices: base,
		Tools:             make(map[string]fleetinstall.DeploymentPorts),
		Unavailable:       make(map[string]error),
	}
	out.Fixed = make(map[string]FixedService)
	out.register(ctx, state, sources, base.Fixed)
	spot, spotErr := sources.spot(ctx, state)
	out.Provider, out.Spot, out.SSHExecutable, out.SpotExchange = spot.Provider, spot.Current, spot.SSHExecutable, spot.Exchange
	out.spotReady = spot.Ready
	out.spotBootstrap, out.spotServe = spot.Bootstrap, spot.Serve
	if spotErr != nil {
		out.Unavailable["spot"] = spotErr
	}
	if err := ctx.Err(); err != nil {
		return ControllerServices{}, fmt.Errorf("construct services: %w", err)
	}
	return out, nil
}

// Current returns the newest published snapshot. A value's own fields are the
// snapshot it was returned as, so a caller reads a coherent generation.
func (out ControllerServices) Current() ControllerServices {
	if out.live == nil {
		return out
	}
	return out.live.load()
}

// Settled closes once the first background discovery pass has published its
// snapshot. It stays open if the constructor's context ends first.
func (out ControllerServices) Settled() <-chan struct{} {
	if out.live == nil {
		settled := make(chan struct{})
		close(settled)
		return settled
	}
	return out.live.settled
}

func (sources ControllerSources) tools(
	ctx context.Context,
	state ControllerState,
	fixed FixedService,
	release fleetinstall.RuntimeReader,
) (fleetinstall.DeploymentPorts, error) {
	if sources.Tools == nil {
		return fleetinstall.DeploymentPorts{}, errors.New("missing fixed tool service")
	}
	ports, err := sources.Tools(ctx, state, fixed)
	if err != nil {
		return fleetinstall.DeploymentPorts{}, fmt.Errorf("open fixed tools: %w", err)
	}
	if !fixed.Peer.Binding.Matches(ports.Builder) {
		return fleetinstall.DeploymentPorts{}, errors.New("changed fixed builder")
	}
	if ports.Read == nil && ports.Protected == nil && ports.Produce == nil {
		client := state.Relay.BuildClient(fixed.Peer, release)
		ports.Read, ports.Produce, ports.Protected = client.Read, client.Produce, client.Protected
		if ports.Stage == nil {
			ports.Stage = client.Stage
		}
	}
	deployment, err := fleetinstall.NewDeployment(ports)
	if err != nil {
		return fleetinstall.DeploymentPorts{}, fmt.Errorf("bind fixed tools: %w", err)
	}
	return deployment, nil
}

func (sources ControllerSources) spot(ctx context.Context, state ControllerState) (SpotInstallation, error) {
	if sources.Spot == nil {
		return SpotInstallation{}, errors.New("missing protected spot adapter")
	}
	ports, err := sources.Spot(ctx, state)
	if err != nil || ports.Current == nil || ports.Exchange == nil || ports.SSHExecutable == "" {
		return SpotInstallation{
			Provider: ports.Provider,
		}, errors.Join(
			errors.New("missing protected spot custody"),
			err,
		)
	}
	return ports, nil
}

func (state ControllerState) configured(name string, peer hostrelay.FixedPeer) bool {
	return state.Relay != nil && peer.Binding.Valid() && peer.Current != nil &&
		peer.Binding.Controller.Name == state.Controller && peer.Binding.Worker.Name == name &&
		slices.ContainsFunc(state.Machines.Hosts, func(host hosts.Host) bool { return host.Name == name })
}

func (out ControllerServices) register(
	ctx context.Context,
	state ControllerState,
	sources ControllerSources,
	fixedServices map[string]FixedService,
) {
	for name, fixed := range fixedServices {
		peer := fixed.Peer
		if sources.Register == nil || !state.configured(name, peer) {
			out.Unavailable["fixed/"+name] = errors.New("missing fixed service registration")
			continue
		}
		service, registerErr := sources.Register(ctx, state.Relay, peer)
		if registerErr != nil || service.Peer.Current == nil || !peer.Binding.Matches(service.Peer.Binding) {
			out.Unavailable["fixed/"+name] = errors.Join(errors.New("fixed registration unavailable"), registerErr)
			continue
		}
		out.Fixed[name] = service
		ports, toolErr := sources.tools(ctx, state, service, out.Runtime)
		if toolErr != nil {
			out.Unavailable["tools/"+name] = toolErr
			continue
		}
		out.Tools[name] = ports
	}
}

// coldLifecycle is the service-lifetime boundary of one protected slot. Every
// seam is required; a nil seam refuses at newColdService and never defaults.
//   - Start begins the lifetime. It returns without waiting on a remote probe.
//     Probes run only inside Refresh, so restoring a controller never waits.
//   - Refresh re-reads the journal and replaces the held generation when it has
//     moved. Fixed and spot services both reach the operational factories
//     through the coldService that Refresh leaves in place, so one factory path
//     serves both.
//   - Acquire pins one coherent generation for an attempt and returns the
//     release for that attempt. A replaced generation stays alive for every
//     attempt that still holds it: replacement never takes ownership away from
//     an in-flight attempt, which releases only its own hold.
//   - Cancel stops new acquisitions. Join waits until every held generation is
//     released or its context ends. Availability notification is the handoff's
//     Notify, which runs only after settlement.
type coldLifecycle struct {
	Start   func(context.Context) error
	Refresh func(context.Context) error
	Acquire func(context.Context, fleetinstall.PremeasureIdentity) (func(), error)
	Cancel  func()
	Join    func(context.Context) error
}

func (l coldLifecycle) complete() bool {
	return l.Start != nil && l.Refresh != nil && l.Acquire != nil && l.Cancel != nil && l.Join != nil
}

// coldService binds one cold adapter to its lifecycle. Construction is passive.
type coldService struct {
	ports     coldPorts
	lifecycle coldLifecycle
}

// newColdService refuses an absent port or lifecycle seam and otherwise makes
// no call of any kind.
func newColdService(ports coldPorts, lifecycle coldLifecycle) (coldService, error) {
	if !ports.seams.complete() || !ports.handoff.complete() || !lifecycle.complete() {
		return coldService{}, errColdPort
	}
	return coldService{ports: ports, lifecycle: lifecycle}, nil
}

// Acquire refuses an incomplete identity, a journal head that names another
// generation or slot, and a held slot (vacant or pending) before the lifecycle
// acquires anything, so ownership is never handed out for a protected slot. A
// lifecycle that returns a nil release is refused: an attempt must always be
// able to let go.
func (s coldService) Acquire(
	ctx context.Context,
	want fleetinstall.PremeasureIdentity,
) (func(), error) {
	if !s.ports.seams.complete() || !s.ports.handoff.complete() || !s.lifecycle.complete() {
		return nil, errColdPort
	}
	if !want.Valid() {
		return nil, errColdIncomplete
	}
	head, err := s.ports.seams.Head(ctx)
	if err != nil {
		return nil, fmt.Errorf("read capacity head: %w", err)
	}
	if err := coldHeadMatches(head, want); err != nil {
		return nil, err
	}
	if head.Hold != coldNoHold {
		return nil, errColdProtected
	}
	release, err := s.lifecycle.Acquire(ctx, want)
	if err != nil {
		return nil, fmt.Errorf("acquire cold generation: %w", err)
	}
	if release == nil {
		return nil, errColdPort
	}
	return release, nil
}
