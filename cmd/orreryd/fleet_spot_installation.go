package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

// SpotServices joins the launcher and origin service connections. Deployment
// reads the live public signer binding and the authenticated origin together.
// The private signing key stays with the controller's journal service.
type SpotServices struct {
	Provider      fleetinstall.Provider
	SSHExecutable string
	Launcher      func(context.Context, fleet.CapacityIdentity, string) (fleetinstall.LaunchPin, error)
	Deployment    func(context.Context, fleet.Authority) (ft.SpotBinding, fleet.Authority, error)
	Export        func(context.Context, ft.SpotBinding, ft.Execution, func(io.ReadWriter) error) error
}

type protectedSpot struct {
	SpotServices
	state    ControllerState
	root     string
	observer *enginehost.CapacityLauncher
}

// NewSpotInstallation is passive. Even when custody cannot open, retain
// the slot identity so Protect can recover the outstanding reservation.
func NewSpotInstallation(ctx context.Context, state ControllerState, services SpotServices) (SpotInstallation, error) {
	p := services.Provider
	out := SpotInstallation{Provider: p}
	if ctx.Err() != nil || state.Store == nil || state.Getenv == nil || fleetinstall.Missing(state.Clock) ||
		state.Controller == "" || state.Controller != state.Machines.Name || !filepath.IsAbs(state.StateDir) ||
		!filepath.IsAbs(services.SSHExecutable) || services.Launcher == nil || services.Deployment == nil || services.Export == nil {
		return out, errors.New("missing authenticated spot service")
	}
	inputs := productionFleetInputs(&fleetInstallation{capacity: capacityInputs{provider: &p}})
	if inputs.unavailable != "" {
		return out, errors.New(inputs.unavailable)
	}
	p.Class = inputs.source.Class
	services.Provider = p
	bindSpotReader(&inputs, state.FleetInstallation, p.Class)
	observer := &enginehost.CapacityLauncher{Authority: inputs.authority, Class: p.Class, Hosts: state.Hosts, Now: state.Clock.Now,
		Facts: inputs.facts, Guard: inputs.guard, LaunchDir: filepath.Join(state.StateDir, "fleet-launches")}
	service := protectedSpot{services, state, filepath.Join(state.StateDir, "fleet-spot-pins"), observer}
	if !observer.CanBind() || !service.configured() {
		return out, errors.New("protected launcher deployment unavailable")
	}
	if err := os.MkdirAll(service.root, 0700); err != nil {
		return out, err
	}
	out.Provider = p
	out.Current = service.current
	out.Exchange = service.exchange
	out.SSHExecutable = services.SSHExecutable
	return out, nil
}

func (s protectedSpot) configured() bool {
	file, err := hosts.Load(s.state.Getenv)
	if err != nil || !reflect.DeepEqual(file, s.state.Machines) {
		return false
	}
	classes, err := hosts.LoadClasses(s.state.Getenv, file)
	current, found := classNamed(classes, s.Provider.Class.Name)
	return err == nil && found && reflect.DeepEqual(current, s.Provider.Class)
}

func (s protectedSpot) head(ctx context.Context) (fleet.CapacitySnapshot, string, error) {
	p := s.Provider
	history, err := s.state.Store.ReadCapacity(ctx, p.Slot)
	if err != nil || len(history.Entries) == 0 || !s.configured() {
		return fleet.CapacitySnapshot{}, "", fleet.ErrCapacityUnavailable
	}
	head := history.Entries[len(history.Entries)-1].After
	target := head.Target
	if head.Slot != p.Slot || head.Class != p.Class.Name || head.Launcher != p.Class.Launcher ||
		target.Region == "" || target.Machine.GetIncarnation() != target.Region+"/"+target.ProviderID {
		return fleet.CapacitySnapshot{}, "", fleet.ErrCapacityUnavailable
	}
	return head, target.Region, nil
}

func (s protectedSpot) binding(ctx context.Context, w fleet.Authority) (ft.SpotBinding, error) {
	b, origin, err := s.Deployment(ctx, w.Snapshot())
	class := s.Provider.Class
	if err != nil || !b.Valid() || !fleetinventory.SameBinding(b.Worker, w) ||
		b.Controller.Name != s.state.Controller || origin.Controller || !origin.OriginPC || !fleetinventory.Pinned(origin) ||
		!proto.Equal(b.Origin, origin.Machine) || !slices.Contains(class.Reach, origin.Name) ||
		b.Host != strings.ReplaceAll(class.Address, "{name}", w.Name) || b.Route.Class != class.Name {
		return ft.SpotBinding{}, fleet.ErrCapacityUnavailable
	}
	return b.Snapshot(), nil
}

func (s protectedSpot) current(ctx context.Context, w fleet.Authority) (*fleetinstall.SpotRoute, error) {
	b, err := s.binding(ctx, w)
	if err != nil {
		return nil, err
	}
	authority := fleetinstall.SpotAuthority{Root: s.root, Now: s.state.Clock.Now, Current: s.head, ObserveCapacity: s.observer.ObserveCapacity,
		Launcher: s.Launcher, Deployment: func(ctx context.Context) (ft.SpotBinding, error) {
			live, err := s.binding(ctx, b.Worker)
			if err != nil || live.SessionID() != b.SessionID() {
				return ft.SpotBinding{}, fleet.ErrCapacityUnavailable
			}
			return live, nil
		}}
	return authority.Bind(ctx, b)
}

func (s protectedSpot) exchange(ctx context.Context, in ft.Execution, ep ft.Endpoint, send func(io.ReadWriter) error) error {
	b, err := s.binding(ctx, ep.Worker)
	if err != nil || send == nil || ep.Local || ep.SSHHost != b.Host || in.Route != b.Route ||
		!proto.Equal(in.Grant.Request.GetOrigin(), b.Origin) || !b.Authorizes(in) {
		return fleet.ErrCapacityUnavailable
	}
	route, err := s.current(ctx, ep.Worker)
	if err != nil {
		return err
	}
	check := func() bool {
		pin, err := route.Pin(ctx, b.Host, b.Worker)
		return err == nil && pin.Session == b.SessionID()
	}
	if !check() {
		return fleet.ErrCapacityUnavailable
	}
	return s.Export(ctx, b, in, func(stream io.ReadWriter) error {
		if !check() {
			return fleet.ErrCapacityUnavailable
		}
		return send(stream)
	})
}

// spotDeployment joins a live attempt to the original occurrence and
// authenticated machines. The builder's historical fence is never a grant.
func (p *productionReaders) spotDeployment(ctx context.Context, b ft.SpotBinding) (fleetinstall.Deployment, error) {
	var none fleetinstall.Deployment
	history, err := p.state.Store.ReadFleetHistory(ctx, b.Fence.RequestId)
	if err != nil || !proto.Equal(history.Request.GetOrigin(), b.Origin) {
		return none, fleet.ErrStaleRuling
	}
	owner, _ := store.FleetOwner(history)
	if !ft.MatchesGrant(b.Fence, ft.GrantAt(history, owner)) {
		return none, fleet.ErrStaleRuling
	}
	intent, err := ft.ManagedIntent(filepath.Join(p.state.StateDir, "fleet"))(ctx, b.Fence)
	if err != nil || intent.Route != b.Route || !proto.Equal(intent.Grant.Request, history.Request) {
		return none, fleet.ErrStaleRuling
	}
	approval, err := p.approval(ctx, history.Request)
	if err != nil {
		return none, err
	}
	origin, _, err := p.origin(ctx, approval.Checkout.Host)
	if err != nil || !proto.Equal(origin.Machine, b.Origin) || !slices.Contains(p.spot.Provider.Class.Reach, origin.Name) {
		return none, fleet.ErrCapacityUnavailable
	}
	policy, err := p.policy(ctx, p.accepted.Runtime.Commit)
	if err != nil || !fleetinventory.SameBinding(policy.Controller, b.Controller) {
		return none, fleet.ErrCapacityUnavailable
	}
	controller, err := p.state.Hosts.Host(p.state.Controller)
	if err != nil || !sameMachine(ctx, controller, b.Controller) {
		return none, fleet.ErrCapacityUnavailable
	}
	for _, site := range policy.Sites {
		ep := site.Endpoint
		if p.spotConfigured(ep) && fleetinventory.SameBinding(ep.Host, b.Worker) && ep.SSHHost == b.Host &&
			site.Measurement.Expected.ServiceIdentity == b.DestinationService {
			return site.Measurement, nil
		}
	}
	return none, fleet.ErrCapacityUnavailable
}

func (p *productionReaders) observeSpot(ctx context.Context, id string, worker fleet.Authority) (*wire.Fence, fleetinstall.ServiceReader, error) {
	var none fleetinstall.ServiceReader
	route, err := p.spot.Current(ctx, worker)
	if err != nil || route == nil {
		return nil, none, fleet.ErrCapacityUnavailable
	}
	b, err := route.Binding(ctx)
	if err != nil || b.Fence.RequestId != id || !fleetinventory.SameBinding(b.Worker, worker) {
		return nil, none, fleet.ErrStaleRuling
	}
	deployment, err := p.spotDeployment(ctx, b)
	if err != nil {
		return nil, none, err
	}
	reader := fleetinstall.ServiceReader{
		Root: p.root, Controller: p.state.Controller, Now: p.state.Clock.Now,
		Deployment: func(name string) (fleetinstall.Deployment, error) {
			if name != b.Worker.Name {
				return fleetinstall.Deployment{}, fleet.ErrCapacityUnavailable
			}
			return p.spotDeployment(ctx, b)
		},
		Authenticate: func() (fleetinstall.ServicePeer, bool) {
			_, err := route.Pin(ctx, b.Host, b.Worker)
			return deployment.Expected, err == nil
		},
		Runtime: func(call context.Context) (fleet.ExecutionPins, error) {
			release, err := p.runtime.Verify(call, p.accepted.Runtime.Commit)
			if err != nil {
				return fleet.ExecutionPins{}, err
			}
			policy, err := p.policy(call, release.Commit)
			if err != nil {
				return fleet.ExecutionPins{}, err
			}
			release.Pins.Policy, release.Pins.Capabilities, err = policy.Pins()
			return release.Pins, err
		},
	}
	return proto.CloneOf(b.Fence), reader, nil
}
