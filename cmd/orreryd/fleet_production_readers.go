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
	"syscall"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
)

// ProductionConnections contains live service ports only. Readers are always
// constructed here, never supplied by a project or by a connected worker.
type ProductionConnections struct {
	Keeper   *fleetctl.Keeper
	Channel  func(context.Context, string) (fleetinventory.Channel, error)
	Register func(context.Context, *hostrelay.Relay, hostrelay.FixedPeer) (FixedService, error)
	Tools    func(context.Context, ControllerState, FixedService) (fleetinstall.DeploymentPorts, error)
	Spot     func(context.Context, ControllerState) (SpotInstallation, error)
	// SpotObservation reads the current private deployment and execution fence.
	SpotObservation func(context.Context, string, fleet.Authority) (*wire.Fence, fleetinstall.ServiceReader, error)
	Proof           *enginehost.ProofInstallation
}

type acceptedRelease struct {
	Runtime      fleetinstall.RuntimeRelease
	PolicySHA256 string
}

type deployedSite struct {
	Endpoint    fleetinventory.Endpoint
	Local       fleetinstall.LocalPolicy
	Measurement fleetinstall.Deployment
}

type servicePolicy struct {
	fleetinstall.PolicyDeployment
	Controller fleet.Authority
	Journal    fleetinstall.ServiceIdentity
	Sites      []deployedSite
	Paths      []fleetinventory.Path
}

type approvedOccurrence struct {
	RequestSHA256, PolicySHA256 string
	Occurrence
	Builder string
	Fence   *wire.Fence
	Route   fleet.Route
}

type productionReaders struct {
	state       ControllerState
	connections ProductionConnections
	root        string
	accepted    acceptedRelease
	runtime     fleetinstall.RuntimeReader
	tools       map[string]fleetinstall.DeploymentPorts
	fixed       map[string]FixedService
	spot        SpotInstallation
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

func (p *productionReaders) approval(ctx context.Context, req *fv.FleetRequest) (approvedOccurrence, error) {
	var approved approvedOccurrence
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil || ctx.Err() != nil || req.GetRequestId() == "" {
		return approved, fleet.ErrStaleRuling
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	_, err = protectedRecord(p.root, "work-"+digest+".json", &approved)
	if err != nil || approved.RequestSHA256 != digest || approved.PolicySHA256 != p.accepted.PolicySHA256 ||
		approved.Source.BaseCommit != approved.Checkout.Comparison {
		return approvedOccurrence{}, errors.New("missing or changed occurrence approval")
	}
	return approved, nil
}

func (p *productionReaders) occurrence(ctx context.Context, req *fv.FleetRequest) (Occurrence, error) {
	approved, err := p.approval(ctx, req)
	return approved.Occurrence, err
}

func (p *productionReaders) buildRequest(
	ctx context.Context,
	req *fv.FleetRequest,
	runtime fleetinstall.Runtime,
	binding fleet.Binding,
) (fleetinstall.BuildRequest, fleetinstall.DeploymentPorts, error) {
	var empty fleetinstall.BuildRequest
	approved, err := p.approval(ctx, req)
	if err != nil {
		return empty, fleetinstall.DeploymentPorts{}, err
	}
	ports, ok := p.tools[approved.Builder]
	if !ok {
		return empty, fleetinstall.DeploymentPorts{}, errors.New("fixed tool readiness unavailable")
	}
	if approved.Fence.GetRequestId() != req.RequestId || approved.Fence.GetAttemptId() == "" ||
		!proto.Equal(approved.Fence.GetMachine(), ports.Builder.Worker.Machine) {
		return empty, fleetinstall.DeploymentPorts{}, errors.New("missing authorized build fence")
	}
	current, err := ports.Current(ctx)
	if err != nil || !ports.Builder.Matches(current) {
		return empty, fleetinstall.DeploymentPorts{}, errors.New("fixed tool identity changed")
	}
	scope, err := fleetinstall.NewBuildScope(req, binding, runtime, current)
	if err != nil {
		return empty, fleetinstall.DeploymentPorts{}, fmt.Errorf("bind fixed tool read: %w", err)
	}
	return fleetinstall.BuildRequest{Scope: scope, Fence: approved.Fence, Route: approved.Route}, ports, nil
}

func (p *productionReaders) evidence(
	ctx context.Context,
	req *fv.FleetRequest,
	runtime fleetinstall.Runtime,
	binding fleet.Binding,
) (fleetinstall.BuildEvidence, error) {
	var empty fleetinstall.BuildEvidence
	expected, ports, err := p.buildRequest(ctx, req, runtime, binding)
	if err != nil {
		return empty, err
	}
	ready, err := ports.Read(ctx, expected.Scope)
	if err != nil {
		return empty, fmt.Errorf("read fixed tools: %w", err)
	}
	if ready.Cold || ready.Receipt == nil {
		return empty, errors.New("fixed tools need authorized preparation")
	}
	digest, err := ports.Protected(ctx, expected)
	if err != nil {
		return empty, fmt.Errorf("read protected production receipt: %w", err)
	}
	if err = ready.Receipt.Verify(expected, binding, digest); err != nil {
		return empty, fmt.Errorf("verify fixed production: %w", err)
	}
	return ready.Receipt.Evidence, nil
}

func (p *productionReaders) configured(ep fleetinventory.Endpoint) bool {
	file, err := hosts.Load(p.state.Getenv)
	host := hosts.Host{Name: ep.Host.Name, Address: ep.Address}
	return err == nil && file.Name == p.state.Controller && host.Name != file.Name &&
		slices.Contains(file.Hosts, host) && slices.Contains(p.state.Machines.Hosts, host)
}

func (p *productionReaders) channel(ctx context.Context, ep *fleetinventory.Endpoint) error {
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
		if !sameMachine(ctx, host, ep.Host) {
			break
		}
		return ep.Host, host, nil
	}
	return fleet.Authority{}, nil, errors.New("origin connection identity unavailable")
}

func sameMachine(ctx context.Context, host hostexec.Host, expected fleet.Authority) bool {
	if fleetinstall.Missing(host) {
		return false
	}
	machine, machineErr := host.ReadFile(ctx, "/etc/machine-id")
	boot, bootErr := host.ReadFile(ctx, "/proc/sys/kernel/random/boot_id")
	return machineErr == nil && bootErr == nil &&
		strings.TrimSpace(string(machine)) == expected.Machine.GetMachineId() &&
		strings.TrimSpace(string(boot)) == expected.BootID
}

func (policy servicePolicy) binding(site deployedSite) fleetinstall.FixedBinding {
	return fleetinstall.FixedBinding{Controller: policy.Controller.Snapshot(), Journal: policy.Journal,
		Worker: site.Endpoint.Host.Snapshot(), Owner: site.Measurement.Expected.ServiceIdentity}
}

func (p *productionReaders) peer(binding fleetinstall.FixedBinding) hostrelay.FixedPeer {
	return hostrelay.FixedPeer{Binding: binding, Current: func(ctx context.Context) (fleetinstall.FixedBinding, error) {
		if _, err := p.runtime.Verify(ctx, p.accepted.Runtime.Commit); err != nil {
			return fleetinstall.FixedBinding{}, fmt.Errorf("verify fixed deployment: %w", err)
		}
		policy, err := p.policy(ctx, p.accepted.Runtime.Commit)
		if err != nil {
			return fleetinstall.FixedBinding{}, err
		}
		controller, err := p.state.Hosts.Host(p.state.Controller)
		if err != nil || !sameMachine(ctx, controller, policy.Controller) {
			return fleetinstall.FixedBinding{}, errors.New("controller machine changed")
		}
		for _, site := range policy.Sites {
			current := policy.binding(site)
			if binding.Matches(current) && p.channel(ctx, &site.Endpoint) == nil {
				return current, nil
			}
		}
		return fleetinstall.FixedBinding{}, fleet.ErrStaleRuling
	}}
}

func (p *productionReaders) register(
	ctx context.Context,
	relay *hostrelay.Relay,
	peer hostrelay.FixedPeer,
) (FixedService, error) {
	if p.connections.Register == nil || p.connections.Channel == nil {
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
	return service, nil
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
	history, err := p.state.Store.ReadFleetHistory(ctx, id)
	if err != nil || history.Request.GetRequestId() != id {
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
			if proto.Equal(site.Endpoint.Host.Machine, history.Request.Origin) {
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
		Runtime:     p.runtime,
		Keeper:      p.connections.Keeper,
		Proof:       p.connections.Proof,
		PrivateRoot: filepath.Join(state.StateDir, "fleet"),
		Work:        ReleasePolicy{Store: state.Store, Origin: p.origin, Topology: p.topology},
		Records: InstallationRecords{
			Agreements:   p.agreements,
			Catalog:      p.catalog,
			Occurrence:   p.occurrence,
			Receipt:      p.evidence,
			PrepareBuild: p.prepareBuild,
		},
		Fixed: make(map[string]FixedService),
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
	return productionController(ctx, state, connections, os.Executable)
}

func productionController(
	ctx context.Context,
	state ControllerState,
	connections ProductionConnections,
	executable func() (string, error),
) (ControllerServices, error) {
	if !filepath.IsAbs(state.StateDir) || state.Getenv == nil || fleetinstall.Missing(state.Hosts) {
		return ControllerServices{}, errors.New("missing daemon home or host resolver")
	}
	readers := &productionReaders{
		state:       state,
		connections: connections,
		root:        filepath.Join(state.StateDir, "fleet-authority"),
	}
	if _, err := protectedRecord(readers.root, "release.json", &readers.accepted); err != nil {
		return ControllerServices{}, fmt.Errorf("read verified fleet release: %w", err)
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
	out, err := NewControllerServices(
		ctx,
		state,
		ControllerSources{
			Readers:  readers.readers,
			Register: readers.register,
			Tools:    connections.Tools,
			Spot:     connections.Spot,
		},
	)
	if err != nil {
		return ControllerServices{}, err
	}
	readers.tools, readers.fixed = out.Tools, out.Fixed
	if connections.Channel == nil {
		out.Unavailable["origin"] = errors.New("missing authenticated origin channels")
	}
	if connections.Keeper == nil {
		out.Unavailable["heartbeat"] = errors.New("missing fixed host heartbeat keeper")
	}
	if out.Spot != nil && connections.SpotObservation == nil {
		out.Unavailable["spot/measurement"] = errors.New("missing protected spot measurements")
		out.Spot = nil
	}
	readers.spot = SpotInstallation{
		Provider:      out.Provider,
		Current:       out.Spot,
		SSHExecutable: out.SSHExecutable,
		Exchange:      out.SpotExchange,
	}
	return out, nil
}
