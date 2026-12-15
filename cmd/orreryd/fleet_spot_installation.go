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
	"time"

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
	out.Ready = service.ready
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

func (p *productionReaders) coldRecord(ctx context.Context, id string, site deployedSite, pins fleet.ExecutionPins) (fleetinstall.SpotRecord, error) {
	var none fleetinstall.SpotRecord
	history, err := p.state.Store.ReadFleetHistory(ctx, id)
	if err != nil || history.Request.GetRequestId() != id {
		return none, fleet.ErrStaleRuling
	}
	owner, _ := store.FleetOwner(history)
	if owner.LeaseID != "" {
		return none, fleet.ErrStaleRuling
	}
	approved, err := p.approval(ctx, history.Request)
	if err != nil {
		return none, err
	}
	origin, _, err := p.origin(ctx, approved.Checkout.Host)
	if err != nil || !proto.Equal(origin.Machine, history.Request.Origin) {
		return none, fleet.ErrStaleRuling
	}
	runtime, err := p.runtime.Verify(ctx, p.accepted.Runtime.Commit)
	if err != nil {
		return none, err
	}
	policy, err := p.policy(ctx, runtime.Commit)
	if err != nil {
		return none, err
	}
	runtime.Pins.Policy, runtime.Pins.Capabilities, err = policy.Pins()
	if err != nil || !sameExecutionPins(runtime.Pins, pins) || !sameExecutionPins(site.Measurement.Pins, pins) {
		return none, fleet.ErrStaleRuling
	}
	controller, err := p.state.Hosts.Host(p.state.Controller)
	if err != nil || !sameMachine(ctx, controller, policy.Controller) {
		return none, fleet.ErrStaleRuling
	}
	ep := site.Endpoint
	for _, path := range policy.Paths {
		r := path.Reach
		if proto.Equal(r.Origin, origin.Machine) && proto.Equal(r.Destination, ep.Host.Machine) && r.Route.Class == ep.Host.LaunchedClass && path.Address == p.spot.Provider.Class.Address {
			b := ft.SpotBinding{Worker: ep.Host, Origin: origin.Machine, Controller: policy.Controller, Host: ep.SSHHost, DestinationService: site.Measurement.Expected.ServiceIdentity, ControlService: policy.Journal, Route: r.Route}
			return fleetinstall.SpotRecord{Deployment: site.Measurement, Release: p.accepted.Runtime, RequestSHA256: approved.RequestSHA256, Origin: origin, Binding: b}, nil
		}
	}
	return none, fleet.ErrCapacityUnavailable
}

type readinessChannel struct {
	*fleetinstall.MeasuredService
	status fleet.OwnerStatus
	now    func() time.Time
}

func (c readinessChannel) Owner(ctx context.Context) (fleet.OwnerStatus, error) {
	w, ok := c.Peer()
	if !ok || ctx.Err() != nil || !fleetinventory.SameBinding(w, c.status.Authority) || c.status.Installed.Check(c.status, c.now(), ft.ProtocolVersion) != nil {
		return fleet.OwnerStatus{}, fleet.ErrCapacityUnavailable
	}
	return c.status, nil
}

func (s protectedSpot) ready(ctx context.Context, load func(context.Context) (fleetinstall.SpotRecord, error)) (fleetinstall.RouteBinding, error) {
	var none fleetinstall.RouteBinding
	read := func(call context.Context) (fleetinstall.SpotRecord, error) {
		r, err := load(call)
		if err != nil || r.Claim != nil || r.Binding.Fence != nil || len(r.Binding.Verifier) != 0 || !slices.Contains(s.Provider.Class.Reach, r.Origin.Name) || r.Binding.Controller.Name != s.state.Controller || r.Binding.Host != strings.ReplaceAll(s.Provider.Class.Address, "{name}", r.Binding.Worker.Name) {
			return fleetinstall.SpotRecord{}, fleet.ErrCapacityUnavailable
		}
		head, region, err := s.head(call)
		if err != nil {
			return fleetinstall.SpotRecord{}, err
		}
		r.Launch, err = s.Launcher(call, head.Target, region)
		r.Binding.HostKey = r.Launch.Key
		return r, err
	}
	record, err := read(ctx)
	if err != nil {
		return none, err
	}
	b := record.Binding
	a := fleetinstall.SpotAuthority{Root: s.root, Now: s.state.Clock.Now, Current: s.head, ObserveCapacity: s.observer.ObserveCapacity, Launcher: s.Launcher, Deployment: func(call context.Context) (ft.SpotBinding, error) {
		live, err := read(call)
		if err != nil || !reflect.DeepEqual(live, record) {
			return ft.SpotBinding{}, fleet.ErrStaleRuling
		}
		return live.Binding, nil
	}}
	pin := func(call context.Context, host string, w fleet.Authority) (ft.SSHKey, error) {
		if host != b.Host || !fleetinventory.SameBinding(w, b.Worker) {
			return ft.SSHKey{}, fleet.ErrCapacityUnavailable
		}
		return a.ReadinessPin(call, b)
	}
	status, err := record.Provision(ctx, ft.SpotSSH{Executable: s.SSHExecutable, SpotPin: pin})
	d := record.Deployment
	if err != nil || d.Pins.Check(status, s.state.Clock.Now(), ft.ProtocolVersion) != nil || !sameExecutionPins(d.Pins, status.Installed) {
		return none, fleet.ErrCapacityUnavailable
	}
	peer := func() (fleet.Authority, bool) { _, err := pin(ctx, b.Host, b.Worker); return b.Worker, err == nil }
	ssh := ft.SSHOwner{Host: b.Host, Executable: s.SSHExecutable, SpotPin: pin, AuthenticatedPeer: peer}
	reader := fleetinstall.ServiceReader{Root: s.root, Controller: s.state.Controller, Now: s.state.Clock.Now, Deployment: func(string) (fleetinstall.Deployment, error) { return d, nil }, Authenticate: func() (fleetinstall.ServicePeer, bool) { _, ok := peer(); return d.Expected, ok }, Observe: ssh.SpotProbe, ServiceRead: ssh.SpotProbe}
	measured, err := reader.Bind(ctx, b.Worker.Name)
	if err != nil {
		return none, err
	}
	ep, _, err := reader.Endpoint(ctx, b.Worker.Name)
	if err != nil || !fleetinventory.SameBinding(ep.Host, b.Worker) {
		return none, fleet.ErrStaleRuling
	}
	ep.Channel = readinessChannel{measured, status, s.state.Clock.Now}
	return fleetinstall.RouteBinding{Endpoint: ep, Pins: d.Pins}, nil
}
