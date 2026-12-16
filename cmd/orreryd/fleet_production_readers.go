package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleethost"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

// ProductionConnections contains live service ports only. Readers are always
// constructed here, never supplied by a project or by a connected worker.
type ProductionConnections struct {
	ClientRelay ClientRelay
	Clients     ClientConnections
	Protected   *SpotServices
	Deployment  func(context.Context) (fleetinstall.DeploymentID, error)
	Keeper      *fleetctl.Keeper
	Channel     func(context.Context, string) (fleetinventory.Channel, error)
	Register    func(context.Context, *hostrelay.Relay, hostrelay.FixedPeer) (FixedService, error)
	Tools       func(context.Context, ControllerState, FixedService) (fleetinstall.DeploymentPorts, error)
	Spot        func(context.Context, ControllerState) (SpotInstallation, error)
	// SpotObservation reads the current private deployment and execution fence.
	SpotObservation func(context.Context, string, fleet.Authority) (*wire.Fence, fleetinstall.ServiceReader, error)
	Release         func(context.Context) (fleetinstall.RuntimeRelease, error)
	Authority       ProofInputs
	Exercise        func(context.Context, ControllerState, InstalledServices) (ProofServicePorts, error)
}

type acceptedRelease = fleetinstall.AcceptedRelease

type deployedSite = fleetinstall.DeployedSite

type servicePolicy fleetinstall.ServicePolicy

type approvedOccurrence = fleetinstall.ApprovedOccurrence

type productionReaders struct {
	connection *spotConnection
	// measuring is set when ownership refuses. It measures a launched guest
	// and never transfers (see measuringSpot).
	measuring     *spotConnection
	sessions      spotSessions
	state         ControllerState
	connections   ProductionConnections
	root          string
	accepted      acceptedRelease
	generation    fleetinstall.DeploymentID
	authority     fleetinstall.StartupSources
	registrations map[string]*fixedRegistration
	runtime       fleetinstall.RuntimeReader
	fixed         map[string]FixedService
	builders      map[string]fleetinstall.DeploymentPorts
	spot          SpotInstallation
	// published, when set, is the generation this open continues. Nil reads the
	// installed policy from disk.
	published func() (fleetinstall.DeploymentID, error)
}

func protectedRecord(root, name string, dst any) (string, error) {
	path := filepath.Join(root, name)
	for _, entry := range []string{root, path} {
		info, err := os.Lstat(entry)
		if err != nil {
			return "", errors.New("missing service record")
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || int(stat.Uid) != os.Geteuid() || info.Mode().Perm()&0077 != 0 ||
			(entry == root && !info.IsDir()) || (entry == path && !info.Mode().IsRegular()) {
			return "", errors.New("unprotected service record")
		}
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil || json.Unmarshal(data, dst) != nil {
		return "", errors.New("unreadable service record")
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func (p *productionReaders) release(ctx context.Context) (fleetinstall.RuntimeRelease, error) {
	if p.generation.Generation != "" {
		id, err := fleetinstall.Published(p.root, "policy.json")
		if err != nil || id != p.generation {
			return fleetinstall.RuntimeRelease{}, fleetinstall.ErrApprovalStale
		}
		live, readErr := p.authority.Current(ctx)
		if readErr != nil || live != id {
			return fleetinstall.RuntimeRelease{}, fleetinstall.ErrApprovalStale
		}
		source, err := p.connections.Release(ctx)
		if err != nil || source != p.accepted.Runtime || p.accepted.PolicySHA256 != id.PolicySHA256 {
			return fleetinstall.RuntimeRelease{}, fleetinstall.ErrApprovalStale
		}
	}
	var current acceptedRelease
	if _, err := protectedRecord(
		p.root,
		"release.json",
		&current,
	); err != nil || current != p.accepted ||
		ctx.Err() != nil {
		return fleetinstall.RuntimeRelease{}, errors.New("verified fleet release unavailable or changed")
	}
	return current.Runtime, nil
}

func (p *productionReaders) policy(ctx context.Context, commit string) (servicePolicy, error) {
	var policy servicePolicy
	release, err := p.release(ctx)
	if err != nil || commit != release.Commit {
		return policy, errors.New("deployed release changed")
	}
	digest, err := protectedRecord(p.root, "policy.json", &policy)
	if err != nil || digest != p.accepted.PolicySHA256 {
		return servicePolicy{}, errors.New("missing or changed release policy")
	}
	return policy, nil
}

func (p *productionReaders) agreements(ctx context.Context, commit string) ([]fleetinstall.Project, error) {
	policy, err := p.policy(ctx, commit)
	return policy.Projects, err
}

func (p *productionReaders) catalog(ctx context.Context, commit string) (fleet.Catalog, error) {
	policy, err := p.policy(ctx, commit)
	return policy.Catalog, err
}

func (p *productionReaders) occurrences(state ControllerState) occurrenceStore {
	return occurrenceStore{
		connect: func(call context.Context, name string) fleetinstall.ApprovalConnection {
			if state.Relay == nil {
				return nil
			}
			return state.Relay.Worker(p.fixed[name].Peer).Approvals(call)
		},
		readers: p,
		startup: fleetinstall.StartupSources{Release: p.release, Deployment: p.connections.Deployment},
	}
}

func (p *productionReaders) approval(ctx context.Context, req *fv.FleetRequest) (approvedOccurrence, error) {
	if p.connections.Deployment != nil {
		return p.occurrences(p.state).approval(ctx, req)
	}
	return p.privateApproval(ctx, req)
}

func (p *productionReaders) privateApproval(ctx context.Context, req *fv.FleetRequest) (approvedOccurrence, error) {
	var approved approvedOccurrence
	digest, err := fleetinstall.RequestSHA256(req)
	if err != nil || ctx.Err() != nil || req.GetRequestId() == "" {
		return approved, fleet.ErrStaleRuling
	}
	_, err = protectedRecord(p.root, "work-"+digest+".json", &approved)
	if err != nil || approved.RequestSHA256 != digest || approved.PolicySHA256 != p.accepted.PolicySHA256 ||
		approved.Source.BaseCommit != approved.Checkout.Comparison {
		return approvedOccurrence{}, errors.New("missing or changed occurrence approval")
	}
	return approved, nil
}

func (p *productionReaders) configured(ep fleetinventory.Endpoint) bool {
	file, err := hosts.Load(p.state.Getenv)
	host := hosts.Host{Name: ep.Host.Name, Address: ep.Address}
	return err == nil && file.Name == p.state.Controller && host.Name != file.Name &&
		slices.Contains(file.Hosts, host) && slices.Contains(p.state.Machines.Hosts, host)
}

func (p *productionReaders) channel(ctx context.Context, ep *fleetinventory.Endpoint) error {
	if r := p.registrations[ep.Host.Name]; r != nil {
		fixed, ok := p.fixed[ep.Host.Name]
		if !ok || !r.ready.Load() || !p.configured(*ep) {
			return fleetinstall.ErrApprovalAbsent
		}
		client := p.state.Relay.Worker(fixed.Peer)
		live, ok := client.Peer()
		if !ok || !fleetinventory.SameBinding(ep.Host, live) {
			return fleetinstall.ErrApprovalPeer
		}
		ep.Channel = client
		return nil
	}
	if p.connections.Channel == nil || !p.configured(*ep) {
		return errors.New("configured host channel unavailable")
	}
	ch, err := p.connections.Channel(ctx, ep.Host.Name)
	if err != nil || fleetinstall.Missing(ch) {
		return errors.New("authenticated host channel unavailable")
	}
	live, ok := ch.Peer()
	if !ok || !fleetinventory.SameBinding(ep.Host, live) {
		return errors.New("host mapping changed")
	}
	ep.Channel = ch
	return nil
}

func (p *productionReaders) origin(ctx context.Context, name string) (fleet.Authority, hostexec.Host, error) {
	policy, err := p.policy(ctx, p.accepted.Runtime.Commit)
	if err != nil {
		return fleet.Authority{}, nil, err
	}
	for _, site := range policy.Sites {
		ep := site.Endpoint
		if ep.Host.Name != name || !ep.Host.OriginPC {
			continue
		}
		if err := p.channel(ctx, &ep); err != nil {
			return fleet.Authority{}, nil, err
		}
		host, hostErr := p.state.Hosts.Host(name)
		if hostErr != nil || fleetinstall.Missing(host) {
			break
		}
		if _, local := host.(*hostexec.Local); local {
			break
		}
		if !p.state.originMachine(ctx, host, ep.Host) {
			break
		}
		return ep.Host, host, nil
	}
	return fleet.Authority{}, nil, errors.New("origin connection identity unavailable")
}

func (policy servicePolicy) binding(site deployedSite) fleetinstall.FixedBinding {
	return fleetinstall.FixedBinding{Controller: policy.Controller.Snapshot(), Journal: policy.Journal,
		Worker: site.Endpoint.Host.Snapshot(), Owner: site.Measurement.Expected.ServiceIdentity}
}

func (p *productionReaders) peer(binding fleetinstall.FixedBinding) hostrelay.FixedPeer {
	return hostrelay.FixedPeer{Binding: binding, Current: func(ctx context.Context) (fleetinstall.FixedBinding, error) {
		return p.currentPeer(ctx, binding)
	}}
}

func (p *productionReaders) currentPeer(
	ctx context.Context,
	binding fleetinstall.FixedBinding,
) (fleetinstall.FixedBinding, error) {
	if _, err := p.runtime.Verify(ctx, p.accepted.Runtime.Commit); err != nil {
		return fleetinstall.FixedBinding{}, fmt.Errorf("verify fixed deployment: %w", err)
	}
	policy, err := p.policy(ctx, p.accepted.Runtime.Commit)
	if err != nil {
		return fleetinstall.FixedBinding{}, err
	}
	controller, err := p.state.Hosts.Host(p.state.Controller)
	if err != nil || !p.state.originMachine(ctx, controller, policy.Controller) {
		return fleetinstall.FixedBinding{}, errors.New("controller machine changed")
	}
	for _, site := range policy.Sites {
		current := policy.binding(site)
		if !binding.Matches(current) {
			continue
		}
		if r := p.registrations[binding.Worker.Name]; r != nil {
			if !r.ready.Load() || !p.configured(site.Endpoint) {
				return fleetinstall.FixedBinding{}, fleetinstall.ErrApprovalAbsent
			}
			return current, nil
		}
		if p.channel(ctx, &site.Endpoint) == nil {
			return current, nil
		}
	}
	return fleetinstall.FixedBinding{}, fleet.ErrStaleRuling
}

func (p *productionReaders) register(
	ctx context.Context,
	relay *hostrelay.Relay,
	peer hostrelay.FixedPeer,
) (FixedService, error) {
	if p.connections.Register == nil || p.connections.Channel == nil && p.registrations == nil {
		return FixedService{}, errors.New("missing fixed observation client")
	}
	service, err := p.connections.Register(ctx, relay, peer)
	if err != nil {
		return FixedService{}, fmt.Errorf("register observation client: %w", err)
	}
	reader := &service.Reader
	if reader.Authenticate == nil || reader.Observe == nil || reader.ServiceRead == nil || reader.Runtime == nil ||
		!peer.Binding.Matches(service.Peer.Binding) {
		return FixedService{}, errors.New("missing authenticated machine readings")
	}
	service.Peer = peer
	reader.Root = p.root
	reader.Controller = p.state.Controller
	reader.Now = p.state.Clock.Now
	reader.Deployment = func(name string) (fleetinstall.Deployment, error) {
		return p.fixedDeployment(ctx, peer, name)
	}
	return service, nil
}

func (p *productionReaders) fixedDeployment(
	ctx context.Context,
	peer hostrelay.FixedPeer,
	name string,
) (fleetinstall.Deployment, error) {
	if p.registrations != nil {
		if _, err := peer.Current(ctx); err != nil {
			return fleetinstall.Deployment{}, fleet.ErrStaleRuling
		}
	}
	var policy servicePolicy
	digest, readErr := protectedRecord(p.root, "policy.json", &policy)
	if readErr == nil && digest == p.accepted.PolicySHA256 && name == peer.Binding.Worker.Name {
		for _, site := range policy.Sites {
			if site.Endpoint.Host.Name == name && policy.binding(site).Matches(peer.Binding) {
				return site.Measurement, nil
			}
		}
	}
	return fleetinstall.Deployment{}, fleet.ErrStaleRuling
}

func (p *productionReaders) endpoint(
	ctx context.Context,
	id string,
	site deployedSite,
	pins fleet.ExecutionPins,
) (PolicyEndpoint, error) {
	ep := site.Endpoint
	if ep.Host.LaunchedClass != "" {
		return p.spotEndpoint(ctx, id, site, pins)
	}
	if _, ok := p.fixed[ep.Host.Name]; ep.Host.Worker && !ok {
		return PolicyEndpoint{}, errors.New("fixed worker unavailable")
	}
	if err := p.channel(ctx, &ep); err != nil {
		return PolicyEndpoint{}, err
	}
	ep.Helper = pins.Helper
	return PolicyEndpoint{Route: fleetinstall.RouteBinding{Endpoint: ep, Pins: pins}, Local: site.Local}, nil
}

func (p *productionReaders) spotConfigured(ep fleetinventory.Endpoint) bool {
	class := p.spot.Provider.Class
	return p.spot.Current != nil && p.connections.SpotObservation != nil && ep.Host.Worker && !ep.Node && !ep.Local &&
		ep.Host.LaunchedClass == class.Name && ep.SSHHost == strings.ReplaceAll(class.Address, "{name}", ep.Host.Name)
}

func (p *productionReaders) spotEndpoint(
	ctx context.Context,
	id string,
	site deployedSite,
	pins fleet.ExecutionPins,
) (PolicyEndpoint, error) {
	ep := site.Endpoint
	if !p.spotConfigured(ep) {
		return PolicyEndpoint{}, fleet.ErrCapacityUnavailable
	}
	if p.spot.Ready != nil {
		history, err := p.state.Store.ReadFleetHistory(ctx, id)
		if err != nil {
			return PolicyEndpoint{}, fleet.ErrStaleRuling
		}
		owner, _ := store.FleetOwner(history)
		if p.beforeSpotIntent(ctx, owner, ep.Host) {
			binding, err := p.spot.Ready(
				ctx,
				func(call context.Context) (fleetinstall.SpotRecord, error) { return p.coldRecord(call, id, site, pins) },
			)
			if err != nil {
				return PolicyEndpoint{}, err
			}
			site.Local.Devices = binding.Endpoint.Policy.Devices
			return PolicyEndpoint{Route: binding, Local: site.Local}, nil
		}
	}
	fence, reader, err := p.connections.SpotObservation(ctx, id, ep.Host)
	if err != nil || fence.GetRequestId() != id || !proto.Equal(fence.GetMachine(), ep.Host.Machine) {
		return PolicyEndpoint{}, fleet.ErrStaleRuling
	}
	route, err := p.spot.Current(ctx, ep.Host)
	if err != nil || route == nil {
		return PolicyEndpoint{}, fleet.ErrCapacityUnavailable
	}
	binding, _, err := route.Resolve(
		ctx,
		fence,
		reader,
		fleettransport.ExecutorConfig{SSHExecutable: p.spot.SSHExecutable},
	)
	if err != nil || !sameExecutionPins(binding.Pins, pins) ||
		!fleetinventory.SameBinding(binding.Endpoint.Host, ep.Host) ||
		binding.Endpoint.SSHHost != ep.SSHHost {
		return PolicyEndpoint{}, fleet.ErrStaleRuling
	}
	site.Local.Devices = binding.Endpoint.Policy.Devices
	return PolicyEndpoint{Route: binding, Local: site.Local}, nil
}

func (p *productionReaders) topology(ctx context.Context, id string) ([]fleetinventory.Path, []PolicyEndpoint, error) {
	request, err := inventoryRequest(ctx, p.state.Store, id)
	if err != nil || request.GetRequestId() != id {
		return nil, nil, fleet.ErrStaleRuling
	}
	commit := p.accepted.Runtime.Commit
	policy, err := p.policy(ctx, commit)
	if err != nil {
		return nil, nil, err
	}
	runtime, err := p.runtime.Verify(ctx, commit)
	if err != nil {
		return nil, nil, fmt.Errorf("measure topology runtime: %w", err)
	}
	runtime.Pins.Policy, runtime.Pins.Capabilities, err = policy.Pins()
	if err != nil {
		return nil, nil, fmt.Errorf("measure topology policy: %w", err)
	}
	sites := make([]PolicyEndpoint, 0, len(policy.Sites))
	for _, site := range policy.Sites {
		endpoint, readErr := p.endpoint(ctx, id, site, runtime.Pins)
		if readErr != nil {
			if proto.Equal(site.Endpoint.Host.Machine, request.Origin) {
				return nil, nil, readErr
			}
			continue
		}
		sites = append(sites, endpoint)
	}
	return policy.Paths, sites, nil
}

func (p *productionReaders) readers(ctx context.Context, state ControllerState) (InstalledServices, error) {
	policy, err := p.policy(ctx, p.accepted.Runtime.Commit)
	if err != nil {
		return InstalledServices{}, err
	}
	if _, err = p.runtime.Verify(ctx, p.accepted.Runtime.Commit); err != nil {
		return InstalledServices{}, fmt.Errorf("verify running output: %w", err)
	}
	services := InstalledServices{
		clients:     p,
		Runtime:     p.runtime,
		Keeper:      p.connections.Keeper,
		PrivateRoot: filepath.Join(state.StateDir, "fleet"),
		reviewed:    state.Reviewed,
		Work:        ReleasePolicy{Store: state.Store, Origin: p.origin, Topology: p.topology, Ceiling: p.transfers},
		Records: InstallationRecords{
			Agreements: p.agreements,
			Catalog:    p.catalog,
			Approval:   p.approval,
		},
		Fixed: make(map[string]FixedService),
	}
	if p.connections.Deployment != nil {
		jobs := p.occurrences(state)
		services.Work.jobs = &jobs
		services.Work.Publish = jobs.issue
	}
	seen := make(map[string]bool)
	for _, site := range policy.Sites {
		host := site.Endpoint.Host
		if seen[host.Name] || !fleetinventory.Pinned(host) {
			return InstalledServices{}, errors.New("ambiguous or unpinned deployment site")
		}
		seen[host.Name] = true
		if host.Worker && host.LaunchedClass == "" {
			services.Fixed[host.Name] = FixedService{Peer: p.peer(policy.binding(site))}
		}
	}
	return services, nil
}

// NewProductionController binds the running unit independently of the release journal.
func NewProductionController(
	ctx context.Context,
	state ControllerState,
	connections ProductionConnections,
) (ControllerServices, error) {
	if connections.Channel == nil && state.Relay != nil {
		connections.Channel = originPort(state)
	}
	if state.Relay != nil && connections.ClientRelay == nil && connections.Clients.Consume == nil {
		clients, err := installedClients(state, nil)
		if err != nil {
			return ControllerServices{}, err
		}
		connections.Clients = clients
	}
	return productionController(ctx, state, connections, os.Executable)
}

func (connections *ProductionConnections) installClients(state ControllerState) error {
	if connections.ClientRelay == nil {
		return nil
	}
	clients, err := installedClients(state, connections.ClientRelay)
	if err != nil {
		return err
	}
	connections.Clients = clients
	return nil
}

// productionController returns the controller's services as soon as the
// controller itself is verified and published. Peer discovery runs in the
// background, and each finished pass publishes a new snapshot: Current returns
// the newest one and Settled closes once the first pass has finished. A peer
// that never answers holds only its own probe, never this constructor.
//
// Synchronous validation and the controller publication return their errors
// here. The legacy release branch has no discovery and settles at once.
func productionController(
	ctx context.Context,
	state ControllerState,
	connections ProductionConnections,
	executable func() (string, error),
) (ControllerServices, error) {
	if !filepath.IsAbs(state.StateDir) || state.Getenv == nil || fleetinstall.Missing(state.Hosts) {
		return ControllerServices{}, errors.New("missing daemon home or host resolver")
	}
	if err := connections.installClients(state); err != nil {
		return ControllerServices{}, err
	}
	readers := newProductionReaders(state, connections, executable)
	legacy := readers.legacyInstallation()
	prior, priorErr := readers.priorPublished()
	readers.published = publishedAs(prior, priorErr)
	unavailable, err := readers.openInstallation(ctx)
	if err != nil {
		return ControllerServices{}, err
	}
	first, err := readers.assemble(ctx, unavailable)
	if err != nil {
		return ControllerServices{}, err
	}
	live := newControllerLive(first)
	if legacy {
		live.idle()
		return live.load(), nil
	}
	go live.discover(ctx, func(call context.Context, emit func(ControllerServices, bool)) error {
		return discoverController(call, state, connections, executable, publishedAs(prior, priorErr), emit)
	})
	return live.load(), nil
}

// publishedAs is the published generation a pass of one open continues from.
func publishedAs(id fleetinstall.DeploymentID, err error) func() (fleetinstall.DeploymentID, error) {
	return func() (fleetinstall.DeploymentID, error) { return id, err }
}

// newProductionReaders binds a reader to the daemon state and the connections
// it was given. Each generation gets its own reader, so no map a snapshot read
// is ever written again.
func newProductionReaders(
	state ControllerState,
	connections ProductionConnections,
	executable func() (string, error),
) *productionReaders {
	readers := &productionReaders{
		state:       state,
		connections: connections,
		root:        filepath.Join(state.StateDir, "fleet-authority"),
	}
	readers.runtime = fleetinstall.RuntimeReader{
		Release: readers.release,
		Deployment: func(context.Context) (string, error) {
			path, err := executable()
			if err != nil || filepath.Base(filepath.Dir(path)) != "bin" || filepath.Base(path) != "orreryd" {
				return "", errors.New("running daemon output unavailable")
			}
			return filepath.Dir(filepath.Dir(path)), nil
		},
	}
	return readers
}

// discoverController is one background discovery pass. It probes the peers
// concurrently and publishes a generation as each verified answer arrives. Each
// publication is built on a reader of its own, from the answers so far, and is
// decided against the same published generation as the pass's first.
// Each publication registers the fixed peers whose answers it carries and that
// the relay does not yet hold for their identity, so a peer is usable as soon as
// its answer is verified. A registration commits through the newest generation,
// so it binds to no single publication. With a Keeper the pass stays up after its
// first complete publication: the Keeper's OnReady names a configured peer to
// re-probe, and that peer alone is probed again, without waiting for the silent
// probes of other peers. Without a Keeper the pass is finite and ends once every
// peer has answered. emit receives every snapshot, and the first with complete
// set holds every peer's first answer.
func discoverController(
	ctx context.Context,
	state ControllerState,
	connections ProductionConnections,
	executable func() (string, error),
	published func() (fleetinstall.DeploymentID, error),
	emit func(next ControllerServices, complete bool),
) error {
	probes := newProductionReaders(state, connections, executable)
	probes.installedDefaults()
	probes.published = published
	gen, err := probes.beginController(ctx)
	if err != nil {
		return err
	}
	pools, classes, err := probes.discoveryInputs(ctx)
	if err != nil {
		return err
	}
	targets := relevantPeers(state.Machines.Hosts, state.Controller, classes)
	// latest is the reader whose generation is in force. Each registration commits through it, so a
	// registration made under an earlier generation reads the newest one and a stale generation fails.
	var latest atomic.Pointer[productionReaders]
	// outcomes records, per fixed peer, the result of its latest registration attempt in this pass.
	outcomes := make(map[string]error)
	// ledger holds the registration the relay serves for each fixed peer, so a re-probe reuses it.
	ledger := newRegistrationLedger()
	// wakes carries the Keeper's OnReady notices for the configured peers. Without a Keeper the pass is finite.
	var wakes *peerWakes
	if connections.Keeper != nil {
		names := make([]string, 0, len(targets))
		for _, target := range targets {
			names = append(names, target.Name)
		}
		wakes = newPeerWakes(names)
		connections.Keeper.OnReady(wakes.notify)
	}
	_, err = progressivePeers(
		ctx,
		targets,
		func(call context.Context, machine hosts.Host) peerDiscovery {
			return probes.probePeer(call, machine, gen.release, gen.pins, pools, classes)
		},
		func(answers []peerDiscovery, complete bool) error {
			round := newProductionReaders(state, connections, executable)
			round.installedDefaults()
			round.published = published
			roundGen, err := round.beginController(ctx)
			if err != nil {
				return err
			}
			ledger.carry(answers)
			failures, err := round.publishRound(ctx, roundGen, pools, classes, answers, complete)
			if err != nil {
				return err
			}
			latest.Store(round)
			round.registerVerified(ctx, latest.Load, outcomes, failures)
			ledger.remember(answers, outcomes)
			snapshot, err := round.assemble(ctx, failures)
			if err != nil {
				return err
			}
			emit(snapshot, complete)
			return nil
		},
		wakes,
	)
	return err
}

// assemble builds the services one published generation supports. It returns
// fresh maps and reads only this reader's generation.
func (p *productionReaders) assemble(ctx context.Context, unavailable map[string]error) (ControllerServices, error) {
	p.sessions.lifetime = func() context.Context { return ctx }
	connections := withServiceDefaults(p, p.connections)
	out, err := NewControllerServices(
		ctx,
		p.state,
		ControllerSources{
			Readers:  p.readers,
			Register: p.register,
			Tools:    connections.Tools,
			Spot:     connections.Spot,
		},
	)
	if err != nil {
		return ControllerServices{}, err
	}
	for key, failure := range unavailable {
		out.Unavailable[key] = failure
	}
	out.connection = p.connection
	out.measure = p.measurementPort()
	p.fixed = out.Fixed
	p.builders = out.Tools
	if connections.Channel == nil {
		out.Unavailable["origin"] = errors.New("missing authenticated origin channels")
	}
	if connections.Keeper == nil {
		out.Unavailable["heartbeat"] = errors.New("missing fixed host heartbeat keeper")
	}
	if out.Spot != nil && connections.SpotObservation == nil {
		p.connections.SpotObservation = p.observeSpot
	}
	p.spot = SpotInstallation{
		Ready:     out.spotReady,
		Bootstrap: out.spotBootstrap, Serve: out.spotServe,
		Provider:      out.Provider,
		Current:       out.Spot,
		SSHExecutable: out.SSHExecutable,
		Exchange:      out.SpotExchange,
	}
	out.proofApproval = p.privateApproval
	installProof(ctx, p.state, &out, p.connections)
	return out, nil
}

func withServiceDefaults(readers *productionReaders, connections ProductionConnections) ProductionConnections {
	if connections.Tools == nil {
		connections.Tools = readers.fixedTools
	}
	if connections.Spot == nil && connections.Protected == nil {
		switch {
		case readers.connection != nil:
			connections.Spot = readers.connection.install
		case readers.measuring != nil:
			connections.Spot = readers.measuring.install
		}
	}
	if connections.Spot == nil && connections.Protected != nil {
		connections.Spot = func(call context.Context, state ControllerState) (SpotInstallation, error) {
			return NewSpotInstallation(call, state, *connections.Protected)
		}
	}
	return connections
}

// legacyInstallation reports the installation that predates generations: a
// verified release record with no generation seal and no injected release.
func (p *productionReaders) legacyInstallation() bool {
	_, sealErr := os.Lstat(filepath.Join(p.root, "generation.json"))
	_, legacyErr := os.Lstat(filepath.Join(p.root, "release.json"))
	return p.connections.Release == nil && os.IsNotExist(sealErr) && legacyErr == nil
}

// measurementPort carries only the measurement of this generation, never the
// connection. The owned connection measures when ownership holds; otherwise the
// measuring connection that ownership refusal left measures a pending guest.
func (p *productionReaders) measurementPort() *spotPremeasure {
	switch {
	case p.connection != nil:
		return p.connection.premeasure(p.state)
	case p.measuring != nil:
		return p.measuring.premeasure(p.state)
	}
	return nil
}

// installedDefaults binds the release and fixed-client seams a publishing
// reader needs when the caller supplied none.
func (p *productionReaders) installedDefaults() {
	if p.connections.Release == nil {
		p.connections.Release = fleetinstall.InstalledRelease
	}
	if p.connections.Register == nil {
		p.connections.Register = p.fixedClient
	}
}

// openInstallation publishes the verified controller and returns no failures.
// Peers are discovered after it returns, so it reaches no peer.
func (p *productionReaders) openInstallation(ctx context.Context) (map[string]error, error) {
	if p.legacyInstallation() {
		if _, err := protectedRecord(p.root, "release.json", &p.accepted); err != nil {
			return nil, fmt.Errorf("read verified fleet release: %w", err)
		}
		return map[string]error{}, nil
	}
	p.installedDefaults()
	if err := p.publishControllerOnly(ctx); err != nil {
		return nil, err
	}
	return map[string]error{}, nil
}

// A remote node's file service is confined to its roots. Use its existing
// installation probe from the service directory for machine identity.
func (s ControllerState) machineIdentity(ctx context.Context, host hostexec.Host) (string, string, error) {
	if fleetinstall.Missing(host) {
		return "", "", fleetinstall.ErrApprovalAbsent
	}
	if _, remote := host.(*fleethost.Exec); remote {
		probe := fleetinventory.ProbePolicy{Now: s.Clock.Now, MaxAge: time.Minute}
		facts, err := probe.MeasureInstallation(ctx, s.probeCommand(host), nil)
		if err != nil {
			return "", "", fmt.Errorf("measure node identity: %w", err)
		}
		return facts.Machine, facts.Boot, nil
	}
	machine, machineErr := host.ReadFile(ctx, "/etc/machine-id")
	boot, bootErr := host.ReadFile(ctx, "/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(machine)), strings.TrimSpace(string(boot)), errors.Join(machineErr, bootErr)
}

func (s ControllerState) originMachine(ctx context.Context, host hostexec.Host, expected fleet.Authority) bool {
	machine, boot, err := s.machineIdentity(ctx, host)
	return err == nil && machine != "" && boot != "" && machine == expected.Machine.GetMachineId() &&
		boot == expected.BootID
}

// probeCommand confines equipment measurements to the private service directory.
// The node rejects commands rooted at / and direct file reads under /proc and /etc.
func (s ControllerState) probeCommand(host hostexec.Host) func(context.Context, hostexec.CommandCall) ([]byte, error) {
	return func(ctx context.Context, call hostexec.CommandCall) ([]byte, error) {
		call.Dir = s.StateDir
		raw, err := host.Command(ctx, call)
		if err != nil {
			return nil, fmt.Errorf("read node equipment: %w", err)
		}
		return raw, nil
	}
}

// An origin is a source of observations only. Its inbox connection never
// supplies a worker, an owner, device rights or an execution route.
type originChannel struct {
	state     ControllerState
	authority fleet.Authority
}

func (c originChannel) Peer() (fleet.Authority, bool) {
	return c.authority.Snapshot(), fleetinventory.Pinned(c.authority)
}

func (originChannel) Owner(context.Context) (fleet.OwnerStatus, error) {
	return fleet.OwnerStatus{}, fleetinstall.ErrApprovalPeer
}

func (c originChannel) Command(ctx context.Context, call hostexec.CommandCall) ([]byte, error) {
	if !fleetinventory.ProbeRequest(call) {
		return nil, fleetinstall.ErrApprovalAbsent
	}
	current, err := c.state.originChannel(ctx, c.authority.Name)
	if err != nil {
		return nil, err
	}
	peer, ok := current.Peer()
	if !ok || !fleetinventory.SameBinding(peer, c.authority) {
		return nil, fleetinstall.ErrApprovalStale
	}
	host, err := c.state.Hosts.Host(peer.Name)
	if err != nil {
		return nil, fleetinstall.ErrApprovalPeer
	}
	return c.state.probeCommand(host)(ctx, call)
}

// originPort is the Channel port of the production connections. It binds originChannel and returns its error with a nil
// Channel, so a refused origin is a nil interface and never a typed nil.
func originPort(state ControllerState) func(context.Context, string) (fleetinventory.Channel, error) {
	return func(ctx context.Context, name string) (fleetinventory.Channel, error) {
		origin, err := state.originChannel(ctx, name)
		if err != nil {
			return nil, err
		}
		return origin, nil
	}
}

func (s ControllerState) originChannel(ctx context.Context, name string) (*originChannel, error) {
	pair, err := s.Relay.InstallationPair(ctx, s.Controller, name)
	if err != nil || name == s.Controller || pair.Worker.Principal == pair.Controller.Principal {
		return nil, fleetinstall.ErrApprovalPeer
	}
	host, err := s.Hosts.Host(name)
	if err != nil || fleetinstall.Missing(host) {
		return nil, fleetinstall.ErrApprovalAbsent
	}
	if _, local := host.(*hostexec.Local); local {
		return nil, fleetinstall.ErrApprovalPeer
	}
	probe := fleetinventory.ProbePolicy{Now: s.Clock.Now, MaxAge: time.Minute}
	facts, err := probe.MeasureInstallation(ctx, s.probeCommand(host), nil)
	if err != nil {
		return nil, fmt.Errorf("observe origin: %w", err)
	}
	fresh, err := s.Relay.InstallationPair(ctx, s.Controller, name)
	if err != nil || fresh.Worker != pair.Worker || fresh.Controller != pair.Controller {
		return nil, fleetinstall.ErrApprovalStale
	}
	authority := fleet.Authority{
		Name:     name,
		OriginPC: true,
		BootID:   facts.Boot,
		Machine:  &fv.FleetMachine{MachineId: facts.Machine, Incarnation: pair.Worker.Principal},
		Mapping: fmt.Sprintf(
			"%x",
			sha256.Sum256([]byte(pair.Worker.Principal+"\x00"+pair.Worker.Address+"\x00"+facts.Boot)),
		),
	}
	return &originChannel{state: s, authority: authority}, nil
}
