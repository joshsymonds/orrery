package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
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
	connection    *spotConnection
	Origin        func(context.Context, ft.SpotBinding) (*ft.OriginSSH, error)
	Provider      fleetinstall.Provider
	SSHExecutable string
	Launcher      func(context.Context, fleet.CapacityIdentity, string) (fleetinstall.LaunchPin, error)
	Deployment    func(context.Context, fleet.Authority) (ft.SpotBinding, fleet.Authority, error)
	Approval      func(context.Context, ft.SpotBinding) (fleetinstall.SpotRecord, fleetinstall.SpotApproval, error)
	Journal       func(context.Context, ft.SpotBinding) (ft.SpotSession, error)
	Authenticate  func(context.Context, *os.Process) (ft.SpotProof, error)
	// premeasure is optional. Nil leaves a launched guest unmeasured.
	premeasure *spotPremeasure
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
	provider := services.Provider
	out := SpotInstallation{Provider: provider}
	if ctx.Err() != nil || state.Store == nil || state.Getenv == nil || fleetinstall.Missing(state.Clock) ||
		state.Controller == "" || state.Controller != state.Machines.Name || !filepath.IsAbs(state.StateDir) ||
		!services.complete() {
		return out, errors.New("missing authenticated spot service")
	}
	inputs := productionFleetInputs(&fleetInstallation{capacity: capacityInputs{provider: &provider}})
	if inputs.unavailable != "" {
		return out, errors.New(inputs.unavailable)
	}
	provider.Class = inputs.source.Class
	services.Provider = provider
	bindSpotReader(&inputs, state.FleetInstallation, provider.Class, services.premeasure)
	observer := &enginehost.CapacityLauncher{
		Authority: inputs.authority,
		Class:     provider.Class,
		Hosts:     state.Hosts,
		Now:       state.Clock.Now,
		Facts:     inputs.facts,
		Guard:     inputs.guard,
		LaunchDir: filepath.Join(state.StateDir, "fleet-launches"),
	}
	service := protectedSpot{services, state, filepath.Join(state.StateDir, "fleet-spot-pins"), observer}
	if !observer.CanBind() || !service.configured() {
		return out, errors.New("protected launcher deployment unavailable")
	}
	if err := os.MkdirAll(service.root, 0700); err != nil {
		return out, fmt.Errorf("create spot pin root: %w", err)
	}
	out.Provider = provider
	out.Current = service.current
	out.Bootstrap = service.bootstrap
	out.Serve = service.serve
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
	provider := s.Provider
	history, err := s.state.Store.ReadCapacity(ctx, provider.Slot)
	if err != nil || len(history.Entries) == 0 || !s.configured() {
		return fleet.CapacitySnapshot{}, "", fleet.ErrCapacityUnavailable
	}
	head := history.Entries[len(history.Entries)-1].After
	target := head.Target
	if head.Slot != provider.Slot || head.Class != provider.Class.Name || head.Launcher != provider.Class.Launcher ||
		target.Region == "" || target.Machine.GetIncarnation() != target.Region+"/"+target.ProviderID {
		return fleet.CapacitySnapshot{}, "", fleet.ErrCapacityUnavailable
	}
	return head, target.Region, nil
}

func (s protectedSpot) binding(ctx context.Context, worker fleet.Authority) (ft.SpotBinding, error) {
	binding, origin, err := s.Deployment(ctx, worker.Snapshot())
	class := s.Provider.Class
	if err != nil || !binding.Valid() || !fleetinventory.SameBinding(binding.Worker, worker) ||
		binding.Controller.Name != s.state.Controller || origin.Controller || !origin.OriginPC || !fleetinventory.Pinned(origin) ||
		!proto.Equal(binding.Origin, origin.Machine) || !slices.Contains(class.Reach, origin.Name) ||
		binding.Host != strings.ReplaceAll(class.Address, "{name}", worker.Name) || binding.Route.Class != class.Name {
		return ft.SpotBinding{}, fleet.ErrCapacityUnavailable
	}
	if _, err = s.record(ctx, binding, origin); err != nil {
		return ft.SpotBinding{}, err
	}
	return binding.Snapshot(), nil
}

func (s protectedSpot) current(ctx context.Context, worker fleet.Authority) (*fleetinstall.SpotRoute, error) {
	binding, err := s.binding(ctx, worker)
	if err != nil {
		return nil, err
	}
	authority := fleetinstall.SpotAuthority{
		Origin:          s.Origin,
		Root:            s.root,
		Now:             s.state.Clock.Now,
		Current:         s.head,
		ObserveCapacity: s.observer.ObserveCapacity,
		Launcher:        s.Launcher,
		Deployment: func(ctx context.Context) (ft.SpotBinding, error) {
			live, err := s.binding(ctx, binding.Worker)
			if err != nil || live.SessionID() != binding.SessionID() {
				return ft.SpotBinding{}, fleet.ErrCapacityUnavailable
			}
			return live, nil
		},
	}
	// For an established origin stream, the controller's session proof
	// independently reopens the slot, launcher key, grant and installation.
	// Only a new SSH connection needs to publish the dial files again.
	if s.connection != nil {
		authority.AuthenticateOrigin = s.connection.authenticate
	}
	route, err := authority.Bind(ctx, binding)
	if err != nil {
		return nil, fmt.Errorf("bind spot route: %w", err)
	}
	return route, nil
}

func (s protectedSpot) exchange(
	ctx context.Context,
	in ft.Execution,
	ep ft.Endpoint,
	send func(io.ReadWriter) error,
) error {
	binding, err := s.binding(ctx, ep.Worker)
	if err != nil || send == nil || ep.Local || ep.SSHHost != binding.Host || in.Route != binding.Route ||
		!proto.Equal(in.Grant.Request.GetOrigin(), binding.Origin) || !binding.Authorizes(in) {
		return fleet.ErrCapacityUnavailable
	}
	route, err := s.current(ctx, ep.Worker)
	if err != nil {
		return err
	}
	check := func() bool {
		pin, err := route.Pin(ctx, binding.Host, binding.Worker)
		return err == nil && pin.Session == binding.SessionID()
	}
	if !check() {
		return fleet.ErrCapacityUnavailable
	}
	err = s.client(route, binding).SendSpotExport(ctx, func(stream io.ReadWriter) error {
		if !check() {
			return fleet.ErrCapacityUnavailable
		}
		return send(stream)
	})
	if err != nil {
		return fmt.Errorf("transfer spot export: %w", err)
	}
	return nil
}

// spotDeployment joins a live attempt to the original occurrence and
// authenticated machines. The builder's historical fence is never a grant.
func (p *productionReaders) spotDeployment(
	ctx context.Context,
	binding ft.SpotBinding,
) (fleetinstall.Deployment, error) {
	var none fleetinstall.Deployment
	history, err := p.state.Store.ReadFleetHistory(ctx, binding.Fence.RequestId)
	if err != nil || !proto.Equal(history.Request.GetOrigin(), binding.Origin) {
		return none, fleet.ErrStaleRuling
	}
	owner, _ := store.FleetOwner(history)
	if !ft.MatchesGrant(binding.Fence, ft.GrantAt(history, owner)) {
		return none, fleet.ErrStaleRuling
	}
	intent, err := ft.ManagedIntent(filepath.Join(p.state.StateDir, "fleet"))(ctx, binding.Fence)
	if err != nil || intent.Route != binding.Route || !proto.Equal(intent.Grant.Request, history.Request) {
		return none, fleet.ErrStaleRuling
	}
	approval, err := p.approval(ctx, history.Request)
	if err != nil {
		return none, err
	}
	origin, _, err := p.origin(ctx, approval.Checkout.Host)
	if err != nil || !proto.Equal(origin.Machine, binding.Origin) ||
		!slices.Contains(p.spot.Provider.Class.Reach, origin.Name) {
		return none, fleet.ErrCapacityUnavailable
	}
	return p.spotSite(ctx, binding)
}

func (p *productionReaders) spotSite(ctx context.Context, binding ft.SpotBinding) (fleetinstall.Deployment, error) {
	var none fleetinstall.Deployment
	policy, err := p.policy(ctx, p.accepted.Runtime.Commit)
	if err != nil || !fleetinventory.SameBinding(policy.Controller, binding.Controller) {
		return none, fleet.ErrCapacityUnavailable
	}
	controller, err := p.state.Hosts.Host(p.state.Controller)
	if err != nil || !p.state.originMachine(ctx, controller, binding.Controller) {
		return none, fleet.ErrCapacityUnavailable
	}
	for _, site := range policy.Sites {
		ep := site.Endpoint
		if p.spotConfigured(ep) && fleetinventory.SameBinding(ep.Host, binding.Worker) && ep.SSHHost == binding.Host &&
			site.Measurement.Expected.ServiceIdentity == binding.DestinationService {
			return site.Measurement, nil
		}
	}
	return none, fleet.ErrCapacityUnavailable
}

func (p *productionReaders) observeSpot(
	ctx context.Context,
	id string,
	worker fleet.Authority,
) (*wire.Fence, fleetinstall.ServiceReader, error) {
	var none fleetinstall.ServiceReader
	route, err := p.spot.Current(ctx, worker)
	if err != nil || route == nil {
		return nil, none, fleet.ErrCapacityUnavailable
	}
	binding, err := route.Binding(ctx)
	if err != nil || binding.Fence.RequestId != id || !fleetinventory.SameBinding(binding.Worker, worker) {
		return nil, none, fleet.ErrStaleRuling
	}
	deployment, err := p.spotDeployment(ctx, binding)
	if err != nil {
		return nil, none, err
	}
	if p.spot.Bootstrap != nil {
		if connectErr := p.sessions.connect(ctx, p.spot, binding, route); connectErr != nil {
			return nil, none, connectErr
		}
	}
	reader := fleetinstall.ServiceReader{
		Root: p.root, Controller: p.state.Controller, Now: p.state.Clock.Now,
		Deployment: func(name string) (fleetinstall.Deployment, error) {
			if name != binding.Worker.Name {
				return fleetinstall.Deployment{}, fleet.ErrCapacityUnavailable
			}
			return p.spotDeployment(ctx, binding)
		},
		Authenticate: func() (fleetinstall.ServicePeer, bool) {
			_, err := route.Pin(ctx, binding.Host, binding.Worker)
			return deployment.Expected, err == nil
		},
		Runtime: func(call context.Context) (fleet.ExecutionPins, error) {
			release, err := p.runtime.Verify(call, p.accepted.Runtime.Commit)
			if err != nil {
				return fleet.ExecutionPins{}, fmt.Errorf("read current runtime: %w", err)
			}
			policy, err := p.policy(call, release.Commit)
			if err != nil {
				return fleet.ExecutionPins{}, fmt.Errorf("read current runtime: %w", err)
			}
			release.Pins.Policy, release.Pins.Capabilities, err = policy.Pins()
			if err != nil {
				return fleet.ExecutionPins{}, fmt.Errorf("read component pins: %w", err)
			}
			return release.Pins, nil
		},
	}
	return proto.CloneOf(binding.Fence), reader, nil
}

func (p *productionReaders) coldRecord(
	ctx context.Context,
	id string,
	site deployedSite,
	pins fleet.ExecutionPins,
) (fleetinstall.SpotRecord, error) {
	var none fleetinstall.SpotRecord
	history, err := p.state.Store.ReadFleetHistory(ctx, id)
	if err != nil || history.Request.GetRequestId() != id {
		return none, fleet.ErrStaleRuling
	}
	owner, _ := store.FleetOwner(history)
	if !p.beforeSpotIntent(ctx, owner, site.Endpoint.Host) {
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
		return none, fmt.Errorf("measure cold runtime: %w", err)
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
	if err != nil || !p.state.originMachine(ctx, controller, policy.Controller) {
		return none, fleet.ErrStaleRuling
	}
	return p.coldPath(policy, site, origin, approved)
}

func (p *productionReaders) coldPath(
	policy servicePolicy,
	site deployedSite,
	origin fleet.Authority,
	approved approvedOccurrence,
) (fleetinstall.SpotRecord, error) {
	var none fleetinstall.SpotRecord
	ep := site.Endpoint
	for _, path := range policy.Paths {
		entry := path.Reach
		if proto.Equal(entry.Origin, origin.Machine) && proto.Equal(entry.Destination, ep.Host.Machine) &&
			entry.Route.Class == ep.Host.LaunchedClass &&
			path.Address == p.spot.Provider.Class.Address {
			journal := policy.Journal
			if journal.Fixed(fleetinstall.FixedJournal) {
				journal.Protocol = ""
				journal.Process = "orreryd"
			}
			binding := ft.SpotBinding{
				Worker:             ep.Host,
				Origin:             origin.Machine,
				Controller:         policy.Controller,
				Host:               ep.SSHHost,
				DestinationService: site.Measurement.Expected.ServiceIdentity,
				ControlService:     journal,
				Route:              entry.Route,
			}
			return fleetinstall.SpotRecord{
				Deployment:    site.Measurement,
				Release:       p.accepted.Runtime,
				RequestSHA256: approved.RequestSHA256,
				Origin:        origin,
				Binding:       binding,
			}, nil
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
	worker, ok := c.Peer()
	if !ok || ctx.Err() != nil || !fleetinventory.SameBinding(worker, c.status.Authority) ||
		c.status.Installed.Check(c.status, c.now(), ft.ProtocolVersion) != nil {
		return fleet.OwnerStatus{}, fleet.ErrCapacityUnavailable
	}
	return c.status, nil
}

func (s protectedSpot) ready(
	ctx context.Context,
	load func(context.Context) (fleetinstall.SpotRecord, error),
) (fleetinstall.RouteBinding, error) {
	var none fleetinstall.RouteBinding
	read := func(call context.Context) (fleetinstall.SpotRecord, error) { return s.readReady(call, load) }
	record, err := read(ctx)
	if err != nil {
		return none, err
	}
	binding := record.Binding
	authority := fleetinstall.SpotAuthority{
		Origin:          s.Origin,
		Root:            s.root,
		Now:             s.state.Clock.Now,
		Current:         s.head,
		ObserveCapacity: s.observer.ObserveCapacity,
		Launcher:        s.Launcher,
		Deployment: func(call context.Context) (ft.SpotBinding, error) {
			live, err := read(call)
			if err != nil || !reflect.DeepEqual(live, record) {
				return ft.SpotBinding{}, fleet.ErrStaleRuling
			}
			return live.Binding, nil
		},
	}
	pin := func(call context.Context, host string, worker fleet.Authority) (ft.SSHKey, error) {
		if host != binding.Host || !fleetinventory.SameBinding(worker, binding.Worker) {
			return ft.SSHKey{}, fleet.ErrCapacityUnavailable
		}
		return authority.ReadinessPin(call, binding)
	}
	status, err := record.Provision(ctx, ft.SpotSSH{Executable: s.SSHExecutable, SpotPin: pin})
	deployment := record.Deployment
	if err != nil || deployment.Pins.Check(status, s.state.Clock.Now(), ft.ProtocolVersion) != nil ||
		!sameExecutionPins(deployment.Pins, status.Installed) {
		return none, fleet.ErrCapacityUnavailable
	}
	peer := func() (fleet.Authority, bool) {
		_, err := pin(ctx, binding.Host, binding.Worker)
		return binding.Worker, err == nil
	}
	ssh := ft.SSHOwner{Host: binding.Host, Executable: s.SSHExecutable, SpotPin: pin, AuthenticatedPeer: peer}
	reader := fleetinstall.ServiceReader{
		Root:         s.root,
		Controller:   s.state.Controller,
		Now:          s.state.Clock.Now,
		Deployment:   func(string) (fleetinstall.Deployment, error) { return deployment, nil },
		Authenticate: func() (fleetinstall.ServicePeer, bool) { _, ok := peer(); return deployment.Expected, ok },
		Observe:      ssh.SpotProbe,
		ServiceRead:  ssh.SpotProbe,
	}
	measured, err := reader.Bind(ctx, binding.Worker.Name)
	if err != nil {
		return none, fmt.Errorf("bind cold reader: %w", err)
	}
	ep, _, err := reader.Endpoint(ctx, binding.Worker.Name)
	if err != nil || !fleetinventory.SameBinding(ep.Host, binding.Worker) {
		return none, fleet.ErrStaleRuling
	}
	ep.Channel = readinessChannel{measured, status, s.state.Clock.Now}
	return fleetinstall.RouteBinding{Endpoint: ep, Pins: deployment.Pins}, nil
}

func (s protectedSpot) record(
	ctx context.Context,
	binding ft.SpotBinding,
	origin fleet.Authority,
) (fleetinstall.SpotRecord, error) {
	entry, authority, err := s.Approval(ctx, binding.Snapshot())
	if err != nil || !fleetinventory.SameBinding(entry.Origin, origin) || !binding.SignedApproval() {
		return fleetinstall.SpotRecord{}, fleet.ErrStaleRuling
	}
	head, region, err := s.head(ctx)
	if err != nil {
		return fleetinstall.SpotRecord{}, err
	}
	pin, err := s.Launcher(ctx, head.Target, region)
	if err != nil || pin != entry.Launch || pin.Operation != head.Target.LaunchID || pin.Key != binding.HostKey {
		return fleetinstall.SpotRecord{}, fleet.ErrStaleRuling
	}
	entry.Binding = binding.Snapshot()
	result, err := entry.Authorize(ctx, authority)
	if err != nil {
		return result, fmt.Errorf("check spot occurrence: %w", err)
	}
	return result, nil
}

func (s protectedSpot) client(route *fleetinstall.SpotRoute, binding ft.SpotBinding) ft.SpotSSH {
	return ft.SpotSSH{
		Executable: s.SSHExecutable,
		Binding:    binding,
		SpotPin:    route.Pin,
		Authenticate: func(ctx context.Context, p *os.Process) (ft.SpotProof, error) {
			proof, err := s.Authenticate(ctx, p)
			if err != nil || proof.Current == nil || proof.Revoked == nil {
				return ft.SpotProof{}, fleet.ErrStaleRuling
			}
			current := proof.Current
			proof.Current = func() (ft.SpotBinding, bool) {
				peer, ok := current()
				live, err := route.Binding(ctx)
				return peer, ok && err == nil && live.SessionID() == binding.SessionID()
			}
			return proof, nil
		},
	}
}

func (s protectedSpot) bootstrap(ctx context.Context, worker fleet.Authority) error {
	route, err := s.current(ctx, worker)
	if err != nil {
		return err
	}
	binding, origin, err := s.Deployment(ctx, worker)
	if err != nil {
		return err
	}
	entry, err := s.record(ctx, binding, origin)
	if err != nil {
		return err
	}
	client := s.client(route, binding)
	if _, err = entry.Provision(ctx, client); err != nil {
		return fmt.Errorf("publish guest release: %w", err)
	}
	if err = route.Bootstrap(ctx, client); err != nil {
		return fmt.Errorf("recover guest: %w", err)
	}
	return nil
}

func (s protectedSpot) serve(ctx context.Context, worker fleet.Authority) error {
	route, err := s.current(ctx, worker)
	if err != nil {
		return err
	}
	binding, err := route.Binding(ctx)
	if err != nil {
		return fmt.Errorf("recheck journal route: %w", err)
	}
	return route.Exchanges(
		s.client(route, binding),
	)(
		ctx,
		binding.ControlService,
		func(call context.Context, stream ft.EvidenceStream) error {
			journal, err := s.Journal(call, binding.Snapshot())
			if err != nil {
				return err
			}
			if relayErr := ft.RelaySpotRead(call, stream, journal); relayErr != nil {
				return fmt.Errorf("relay signed spot read: %w", relayErr)
			}
			return nil
		},
	)
}

// One journal subscription per protected slot. An existing recovered owner
// must answer for the exact session before we can reuse its socket.
type spotSessions struct {
	lifetime func() context.Context
	mu       sync.Mutex
	id       string
	cancel   context.CancelFunc
	stopped  chan error
}

func (s *spotSessions) connect(
	ctx context.Context,
	installation SpotInstallation,
	binding ft.SpotBinding,
	route *fleetinstall.SpotRoute,
) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if installation.Serve == nil || s.lifetime == nil || s.lifetime().Err() != nil || ctx.Err() != nil {
		return fleet.ErrCapacityUnavailable
	}
	if s.stopped != nil {
		select {
		case err := <-s.stopped:
			s.cancel()
			s.stopped = nil
			return errors.Join(fleet.ErrCapacityUnavailable, err)
		default:
			if s.id == binding.SessionID() {
				return nil
			}
			s.cancel()
			s.stopped = nil
		}
	}
	owner := ft.SSHOwner{
		Host:       binding.Host,
		Executable: installation.SSHExecutable,
		SpotPin:    route.Pin,
		AuthenticatedPeer: func() (fleet.Authority, bool) {
			live, err := route.Binding(ctx)
			return live.Worker, err == nil && live.SessionID() == binding.SessionID()
		},
	}
	if status, err := owner.Owner(ctx); err != nil || !status.Recovered {
		if bootstrapErr := installation.Bootstrap(ctx, binding.Worker); bootstrapErr != nil {
			return bootstrapErr
		}
	}
	child, cancel := context.WithCancel(s.lifetime())
	done := make(chan error, 1)
	s.cancel, s.id, s.stopped = cancel, binding.SessionID(), done
	go func() { done <- installation.Serve(child, binding.Worker) }()
	return nil
}

func (s SpotServices) complete() bool {
	return (filepath.IsAbs(s.SSHExecutable) || s.Origin != nil && s.SSHExecutable == "ssh") && s.Launcher != nil &&
		s.Deployment != nil &&
		s.Approval != nil &&
		s.Journal != nil &&
		s.Authenticate != nil
}

func (s protectedSpot) readReady(
	call context.Context,
	load func(context.Context) (fleetinstall.SpotRecord, error),
) (fleetinstall.SpotRecord, error) {
	entry, err := load(call)
	if err != nil || entry.Claim != nil || entry.Binding.Fence != nil || len(entry.Binding.Verifier) != 0 ||
		!slices.Contains(s.Provider.Class.Reach, entry.Origin.Name) ||
		entry.Binding.Controller.Name != s.state.Controller ||
		entry.Binding.Host != strings.ReplaceAll(s.Provider.Class.Address, "{name}", entry.Binding.Worker.Name) {
		return fleetinstall.SpotRecord{}, fleet.ErrCapacityUnavailable
	}
	head, region, err := s.head(call)
	if err != nil {
		return fleetinstall.SpotRecord{}, err
	}
	entry.Launch, err = s.Launcher(call, head.Target, region)
	entry.Binding.HostKey = entry.Launch.Key
	return entry, err
}

// The executor authorizes placement again after the grant, before it
// writes its intent. Only absence permits a readiness probe in that gap.
func (p *productionReaders) beforeSpotIntent(
	ctx context.Context,
	owner fleet.AttemptFence,
	worker fleet.Authority,
) bool {
	if owner.LeaseID == "" {
		return true
	}
	if p.connection == nil || !proto.Equal(owner.Machine, worker.Machine) {
		return false
	}
	_, err := ft.SpotIntent(ctx, filepath.Join(p.state.StateDir, "fleet"), owner)
	return errors.Is(err, os.ErrNotExist)
}
