package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

// A gate vector must be in the accepted change independently of the
// declaration. Neither a project nor the exchange supplies disclosure limits.
func (p *productionReaders) project(
	ctx context.Context,
	origin fleet.Authority,
	agreement store.FleetAgreement,
	tools fleetinstall.ToolManifest,
) (fleetinstall.Project, []fleet.Profile, error) {
	host, err := p.state.Hosts.Host(agreement.Host)
	if err != nil || !origin.OriginPC || origin.Name != agreement.Host || !p.state.originMachine(ctx, host, origin) {
		return fleetinstall.Project{}, nil, errors.New("missing approved origin")
	}
	sel := fleet.Selection{
		Repository: agreement.Repository,
		CommonDir:  filepath.Join(agreement.Repository, ".git"),
		CodeCommit: agreement.Code,
	}
	resolver := fleet.OnOrigin(host)
	resolution, err := resolver.Resolve(ctx, sel)
	var shipment store.FleetRelease
	if err == nil && resolution.Manifest == nil {
		for _, pin := range agreement.Shipments {
			if p.state.Store.VerifyFleetRelease(ctx, pin) != nil {
				continue
			}
			sel.InstalledCommit = pin.Commit
			installed, readErr := resolver.Resolve(ctx, sel)
			if readErr != nil || installed.Manifest == nil {
				continue
			}
			if shipment.Commit != "" {
				return fleetinstall.Project{}, nil, errors.New("ambiguous installation")
			}
			resolution, shipment = installed, pin
		}
	}
	if err != nil || resolution.Manifest == nil {
		return fleetinstall.Project{}, nil, errors.New("missing verified declaration")
	}
	project := fleetinstall.Project{
		Origin:            origin,
		Repository:        agreement.Repository,
		CommonDir:         sel.CommonDir,
		Source:            resolution.Source,
		DeclarationSHA256: resolution.Declaration.GetSha256(),
		Release:           shipment,
	}
	for name, profile := range resolution.Manifest.Profiles {
		profile.Toolchain.LockSHA256 = resolution.LockSHA256[filepath.Join(profile.Tree, profile.Toolchain.Lock)]
		resolution.Manifest.Profiles[name] = profile
	}
	return selectDisclosure(ctx, host, agreement, project, resolution.Manifest, tools)
}

func approvedProfiles(
	project fleetinstall.Project,
	manifest *fleet.Declaration,
	commands [][]string,
) (fleetinstall.Project, []fleet.Profile, error) {
	var profiles []fleet.Profile
	for _, argv := range commands {
		var selected string
		for name, profile := range manifest.Profiles {
			if !slices.Equal(profile.Argv, argv) {
				continue
			}
			if selected != "" {
				return fleetinstall.Project{}, nil, errors.New("ambiguous authorized profile")
			}
			selected = name
		}
		if selected == "" {
			continue
		}
		if _, e := project.Select(argv); e == nil {
			continue
		}
		profile := manifest.Profiles[selected]
		limits := fleetinstall.Limits{Outputs: fleet.Outputs{Return: fleet.DeliveryDeny, Dump: fleet.DeliveryDeny}}
		project.Rules = append(project.Rules, fleetinstall.Rule{Profile: selected, Argv: argv, Limits: limits})
		profiles = append(profiles, profile)
	}
	if len(profiles) == 0 {
		return fleetinstall.Project{}, nil, errors.New("no accepted command matches declaration")
	}
	return project, profiles, nil
}

func addCapabilities(catalog *fleet.Catalog, profile fleet.Profile) {
	add := func(dest *[]string, names ...string) {
		for _, name := range names {
			if name != "" && !slices.Contains(*dest, name) {
				*dest = append(*dest, name)
			}
		}
	}
	caps := profile.Capabilities
	add(&catalog.Platforms, caps.Platform)
	add(&catalog.Tools, caps.Tools...)
	add(&catalog.GPUs, caps.GPU)
	add(&catalog.ICDs, caps.ICD)
	add(&catalog.Forks, caps.Fork)
	add(&catalog.Entries, profile.Toolchain.Entry)
}

func addFixedPaths(policy *servicePolicy, classes []hosts.Class, origin fleet.Authority, profile fleet.Profile) {
	for _, class := range classes {
		if class.Launched() || !slices.Contains(class.Reach, origin.Name) {
			continue
		}
		for _, site := range policy.Sites {
			worker := site.Endpoint.Host
			if !worker.Worker || worker.Controller || !slices.Contains(class.Hosts, worker.Name) {
				continue
			}
			addClassRoutes(policy, class, origin, worker, profile)
		}
	}
}

func addClassRoutes(policy *servicePolicy, class hosts.Class, origin, worker fleet.Authority, profile fleet.Profile) {
	for _, route := range profile.Routes {
		if route.Class != class.Name {
			continue
		}
		reach := fleet.Reach{Route: route, Origin: origin.Machine, Destination: worker.Machine}
		if !slices.ContainsFunc(policy.Paths, func(p fleetinventory.Path) bool { return p.Reach == reach }) {
			policy.Paths = append(policy.Paths, fleetinventory.Path{Reach: reach, Address: class.Address})
		}
	}
}

// A named resource outside a pool remains subject to the machine binding.
// A pool member may not be reassigned by a conflicting binding.
func poolResourcesMatch(host fleet.Authority, pools []fleet.Pool) bool {
	for _, pool := range pools {
		if pool.Host == host.Name {
			continue
		}
		for _, name := range host.Resources {
			if slices.Contains(pool.Members, name) {
				return false
			}
		}
	}
	return true
}

type fixedRegistration struct {
	local hostrelay.InstallLocal
	ready atomic.Bool
}

func (p *productionReaders) controller(
	ctx context.Context,
) (fleet.Authority, fleetinstall.ServiceIdentity, fleetinstall.RuntimeRelease, error) {
	var authority fleet.Authority
	var journal fleetinstall.ServiceIdentity
	release, err := p.connections.Release(ctx)
	if err != nil {
		return authority, journal, release, fmt.Errorf("controller release: %w", err)
	}
	runtime := p.runtime
	runtime.Release = p.connections.Release
	if _, err = runtime.Verify(ctx, release.Commit); err != nil {
		return authority, journal, release, fmt.Errorf("controller executable: %w", err)
	}
	endpoint, err := p.state.Relay.JournalEndpoint(ctx, p.state.Controller)
	if err != nil {
		return authority, journal, release, fmt.Errorf("controller listener: %w", err)
	}
	host, err := p.state.Hosts.Host(endpoint.Name)
	if err != nil || fleetinstall.Missing(host) {
		return authority, journal, release, fleetinstall.ErrApprovalAbsent
	}
	machine, boot, identityErr := p.state.machineIdentity(ctx, host)
	journal = fleetinstall.ServiceIdentity{
		Protocol:  fleetinstall.FixedJournal,
		Principal: endpoint.Principal,
		Revision:  p.generation.Generation,
	}
	authority = fleet.Authority{
		Name:       endpoint.Name,
		Controller: true,
		BootID:     boot,
		Mapping:    release.DescriptorSHA256,
		Machine:    &fv.FleetMachine{MachineId: machine, Incarnation: endpoint.Principal},
	}
	if identityErr != nil || !fleetinventory.Pinned(authority) {
		return authority, journal, release, fleetinstall.ErrApprovalAbsent
	}
	return authority, journal, release, nil
}

// fixedSite measures one fixed peer. It returns its registration as a private
// answer; only assembleSites records it.
func (p *productionReaders) fixedSite(
	ctx context.Context,
	machine hosts.Host,
	release fleetinstall.RuntimeRelease,
	pins fleet.ExecutionPins,
) (deployedSite, *fixedRegistration, error) {
	var site deployedSite
	pair, err := p.state.Relay.InstallationPair(ctx, p.state.Controller, machine.Name)
	if err != nil || pair.Worker.Address != machine.Address {
		return site, nil, fleetinstall.ErrApprovalPeer
	}
	host, err := p.state.Hosts.Host(machine.Name)
	if err != nil || fleetinstall.Missing(host) {
		return site, nil, fleetinstall.ErrApprovalAbsent
	}
	if _, local := host.(*hostexec.Local); local {
		return site, nil, fleetinstall.ErrApprovalPeer
	}
	dep := fleetinstall.FixedEquipment(machine.Name, pair.Worker.Principal, release, pins)
	measured, err := dep.EquipmentBinding(ctx, p.state.Clock.Now, p.state.probeCommand(host))
	if err != nil || !p.state.originMachine(ctx, host, measured) {
		return site, nil, fleetinstall.ErrApprovalStale
	}
	site.Endpoint = fleetinventory.Endpoint{
		Host:    measured,
		Address: machine.Address,
		Node:    true,
		MaxAge:  dep.MaxAge,
		Tools:   slices.Clone(dep.Tools),
		Helper:  pins.Helper,
	}
	if !p.configured(site.Endpoint) {
		return site, nil, fleetinstall.ErrApprovalPeer
	}
	site.Measurement = dep
	pair.Observe = p.controller
	return site, &fixedRegistration{local: pair}, nil
}

// deploymentPolicy assembles the policy from the peer answers it is given, and
// from the accepted work. Spot capacity is discovered only when final is set, so
// a partial publication never launches it.
func (p *productionReaders) deploymentPolicy(
	ctx context.Context,
	release fleetinstall.RuntimeRelease,
	policy servicePolicy,
	pins fleet.ExecutionPins,
	_ []fleet.Pool,
	classes []hosts.Class,
	answers []peerDiscovery,
	final bool,
) (servicePolicy, map[string]error, error) {
	work, failures, err := p.state.Store.FleetAgreements(ctx)
	if err != nil {
		return policy, nil, fmt.Errorf("accepted fleet work: %w", err)
	}
	reader := p.runtime
	reader.Release = p.connections.Release
	restrictions, err := reader.ServiceDefaults(ctx, release)
	if err != nil {
		return policy, nil, fmt.Errorf("service restrictions: %w", err)
	}
	tools, err := deploymentTools(ctx, reader, release, &restrictions)
	if err != nil {
		return policy, nil, err
	}
	origins := assembleSites(&policy, answers, p.registrations, failures)
	projects := p.verifiedProjects(ctx, work, origins, failures, tools)
	if final {
		p.discoverSite(ctx, &policy, classes, projects, release, pins, restrictions, failures)
	}
	for _, verified := range projects {
		project, profiles := verified.project, verified.profiles
		for i := range project.Rules {
			if project.Rules[i].Transfer == nil && profiles[i].Toolchain.Entry == restrictions.Tool.Entry &&
				profiles[i].Toolchain.LockSHA256 == restrictions.Tool.LockSHA256 {
				project.Rules[i].Limits.Tools = slices.Clone(restrictions.Limits.Tools)
			}
		}
		policy.Projects = append(policy.Projects, project)
		for _, profile := range profiles {
			addToolchain(&policy, profile, restrictions)
			addCapabilities(&policy.Catalog, profile)
			addFixedPaths(&policy, classes, project.Origin, profile)
		}
	}
	pins.Policy, pins.Capabilities, err = policy.Pins()
	if err != nil {
		return policy, nil, fmt.Errorf("derive deployment components: %w", err)
	}
	for i := range policy.Sites {
		if policy.Sites[i].Endpoint.Host.Worker {
			policy.Sites[i].Measurement.Pins = pins
			policy.Sites[i].Local = restrictions
		}
	}
	return policy, failures, nil
}

func deploymentTools(
	ctx context.Context,
	reader fleetinstall.RuntimeReader,
	release fleetinstall.RuntimeRelease,
	restrictions *fleetinstall.LocalPolicy,
) (fleetinstall.ToolManifest, error) {
	var tools fleetinstall.ToolManifest
	var err error
	if restrictions.Tool.Entry != "" {
		tools, err = reader.ReleasedTools(
			ctx,
			release.Commit,
			&fv.FleetPins{ToolEntry: restrictions.Tool.Entry, LockSha256: restrictions.Tool.LockSHA256},
		)
		if err != nil {
			return tools, fmt.Errorf("read release disclosure: %w", err)
		}
		if len(tools.Transfer) > 0 {
			section, decodeErr := fleetinstall.DecodeTransfer(tools.Transfer)
			if decodeErr != nil {
				return tools, fmt.Errorf("decode release disclosure: %w", decodeErr)
			}
			restrictions.Transfers = section.Rules
		}
	}
	return tools, nil
}

// controllerGeneration is the controller-only part of a generation: the begun
// generation, the verified controller and the release it runs.
type controllerGeneration struct {
	previous fleetinstall.DeploymentID
	policy   servicePolicy
	release  fleetinstall.RuntimeRelease
	pins     fleet.ExecutionPins
}

// beginController starts a generation and reads the verified controller. It
// reaches no peer.
func (p *productionReaders) beginController(ctx context.Context) (controllerGeneration, error) {
	var gen controllerGeneration
	if p.state.Store == nil || fleetinstall.Missing(p.state.Clock) {
		return gen, fleetinstall.ErrApprovalAbsent
	}
	p.registrations = make(map[string]*fixedRegistration)
	previous, err := p.beginInstallation(ctx)
	if err != nil {
		return gen, err
	}
	controller, journal, release, err := p.controller(ctx)
	if err != nil {
		return gen, err
	}
	reader := p.runtime
	reader.Release = p.connections.Release
	installed, err := reader.Verify(ctx, release.Commit)
	if err != nil {
		return gen, fmt.Errorf("verify installed release: %w", err)
	}
	gen = controllerGeneration{
		previous: previous,
		policy:   servicePolicy{Controller: controller, Journal: journal},
		release:  release,
		pins:     installed.Pins,
	}
	return gen, nil
}

// publishControllerOnly publishes the verified controller with no peer, spot
// or project. Discovery of those is a separate pass, so this reaches no peer.
func (p *productionReaders) publishControllerOnly(ctx context.Context) error {
	gen, err := p.beginController(ctx)
	if err != nil {
		return err
	}
	return p.publishPolicy(ctx, gen.previous, gen.release, gen.policy)
}

// discoveryInputs reads the pools and classes that a discovery pass probes with.
func (p *productionReaders) discoveryInputs(ctx context.Context) ([]fleet.Pool, []hosts.Class, error) {
	inventory, err := (fleetinventory.Reader{Getenv: p.state.Getenv}).ReadInventory(ctx, fleet.Facts{})
	if err != nil {
		return nil, nil, fmt.Errorf("installation topology: %w", err)
	}
	classes, err := hosts.LoadClasses(p.state.Getenv, p.state.Machines)
	if err != nil {
		return nil, nil, fmt.Errorf("installation classes: %w", err)
	}
	return inventory.Pools, classes, nil
}

// publishRound publishes the generation that gen begins, built from the peer
// answers given. It publishes no spot capacity unless final is set. It does not
// register the peers; the caller does, once it can name the reader to commit with.
func (p *productionReaders) publishRound(
	ctx context.Context,
	gen controllerGeneration,
	pools []fleet.Pool,
	classes []hosts.Class,
	answers []peerDiscovery,
	final bool,
) (map[string]error, error) {
	policy, failures, err := p.deploymentPolicy(ctx, gen.release, gen.policy, gen.pins, pools, classes, answers, final)
	if err != nil {
		return nil, err
	}
	if err := p.publishPolicy(ctx, gen.previous, gen.release, policy); err != nil {
		return nil, err
	}
	return failures, nil
}

// publishController runs the full discovery pass and publishes the resulting
// generation, then registers its fixed peers. It waits for every peer.
func (p *productionReaders) publishController(ctx context.Context) (map[string]error, error) {
	gen, err := p.beginController(ctx)
	if err != nil {
		return nil, err
	}
	pools, classes, err := p.discoveryInputs(ctx)
	if err != nil {
		return nil, err
	}
	targets := relevantPeers(p.state.Machines.Hosts, p.state.Controller, classes)
	answers := collectPeers(ctx, targets, func(call context.Context, machine hosts.Host) peerDiscovery {
		return p.probePeer(call, machine, gen.release, gen.pins, pools, classes)
	})
	failures, err := p.publishRound(ctx, gen, pools, classes, answers, true)
	if err != nil {
		return nil, err
	}
	p.registerVerified(ctx, func() *productionReaders { return p }, make(map[string]error), failures)
	return failures, nil
}

// publishPolicy writes policy as the installed generation and makes it the one
// this reader serves.
func (p *productionReaders) publishPolicy(
	ctx context.Context,
	previous fleetinstall.DeploymentID,
	release fleetinstall.RuntimeRelease,
	policy servicePolicy,
) error {
	id, err := p.policyGeneration(&policy, release, previous)
	if err != nil {
		return err
	}
	sources := fleetinstall.StartupSources{
		Release:    p.connections.Release,
		Deployment: func(context.Context) (fleetinstall.DeploymentID, error) { return id, nil },
	}
	if p.connections.Deployment != nil {
		sources.Deployment = p.connections.Deployment
	}
	p.authority = sources
	publisher := fleetinstall.Publication{Root: p.root, Sources: sources, Running: p.runtime.Deployment}
	p.accepted = acceptedRelease{Runtime: release, PolicySHA256: id.PolicySHA256}
	if err = publisher.Controller(ctx, id, p.accepted, fleetinstall.ServicePolicy(policy)); err != nil {
		return fmt.Errorf("publish installation: %w", err)
	}
	p.generation = id
	p.connections.Deployment = func(call context.Context) (fleetinstall.DeploymentID, error) {
		if _, readErr := p.release(call); readErr != nil {
			return fleetinstall.DeploymentID{}, readErr
		}
		return id, nil
	}
	return nil
}

// registerVerified registers each fixed peer of this reader that outcomes does not
// yet name, and records each registration's result there. A peer is registered
// when its first verified answer is published, so its installation is usable while
// another peer is still silent. A registration that already succeeded in the pass
// is kept: the relay holds it, and it commits through latest. A registration that
// was refused is tried again with the peer's next answer, since the relay holds
// nothing for that name. Every failed registration is recorded in failures.
func (p *productionReaders) registerVerified(
	ctx context.Context,
	latest func() *productionReaders,
	outcomes map[string]error,
	failures map[string]error,
) {
	for name, registration := range p.registrations {
		if err, done := outcomes[name]; !done || err != nil {
			outcomes[name] = p.registerInstallation(ctx, name, registration, latest)
		}
		if err := outcomes[name]; err != nil {
			failures["fixed/"+name] = err
		}
	}
}

func (p *productionReaders) commitment(
	ctx context.Context,
	binding fleetinstall.FixedBinding,
) (fleetinstall.DeploymentCommitment, error) {
	var commitment fleetinstall.DeploymentCommitment
	policy, err := p.policy(ctx, p.generation.Commit)
	if err != nil {
		return commitment, err
	}
	for _, site := range policy.Sites {
		if !policy.binding(site).Matches(binding) || !p.configured(site.Endpoint) {
			continue
		}
		host, lookupErr := p.state.Hosts.Host(binding.Worker.Name)
		if lookupErr != nil || !p.state.originMachine(ctx, host, binding.Worker) {
			return commitment, fleetinstall.ErrApprovalPeer
		}
		measured, readErr := site.Measurement.EquipmentBinding(ctx, p.state.Clock.Now, p.state.probeCommand(host))
		if readErr != nil || !fleetinventory.SameBinding(measured, binding.Worker) {
			return commitment, fleetinstall.ErrApprovalStale
		}
		work, catalog, pinErr := policy.Pins()
		if pinErr != nil || !proto.Equal(work, site.Measurement.Pins.Policy) ||
			!proto.Equal(catalog, site.Measurement.Pins.Capabilities) {
			return commitment, fleetinstall.ErrApprovalStale
		}
		commitment = fleetinstall.DeploymentCommitment{
			Protocol:     fleetinstall.DeploymentProtocol,
			Deployment:   p.generation,
			WorkPolicy:   work,
			Capabilities: catalog,
			Destination:  binding.Worker.Snapshot().Machine,
		}
		if _, err = commitment.Canonical(); err != nil {
			return commitment, fmt.Errorf("deployment commitment: %w", err)
		}
		return commitment, nil
	}
	return commitment, fleetinstall.ErrApprovalPeer
}

func (p *productionReaders) registerInstallation(
	ctx context.Context,
	name string,
	registration *fixedRegistration,
	latest func() *productionReaders,
) error {
	current := func(call context.Context, binding fleetinstall.FixedBinding) (fleetinstall.DeploymentCommitment, error) {
		if binding.Worker.Name != name {
			return fleetinstall.DeploymentCommitment{}, fleetinstall.ErrApprovalPeer
		}
		return latest().commitment(call, binding)
	}
	complete := func(call context.Context, binding fleetinstall.FixedBinding, c hostrelay.InstallCommit, agreement hostrelay.InstallAck) error {
		commitment, err := current(call, binding)
		if err != nil || commitment.Deployment != c.Commitment.Deployment ||
			agreement.Challenge != c.Measurement.Challenge ||
			agreement.Challenge.Deployment != commitment.Deployment ||
			agreement.TranscriptSHA256 == "" {
			return fleetinstall.ErrApprovalStale
		}
		registration.ready.Store(true)
		return nil
	}
	// The worker reads the controller's identity through Observe. It is the
	// reader that commits that must answer, not the one that probed the peer.
	local := registration.local
	local.Observe = func(call context.Context) (fleet.Authority, fleetinstall.ServiceIdentity, fleetinstall.RuntimeRelease, error) {
		return latest().controller(call)
	}
	if err := p.state.Relay.RegisterInstallation(
		ctx,
		hostrelay.InstallController{InstallLocal: local, Current: current, Complete: complete},
	); err != nil {
		return fmt.Errorf("register installation: %w", err)
	}
	return nil
}

func (p *productionReaders) fixedClient(
	ctx context.Context,
	relay *hostrelay.Relay,
	peer hostrelay.FixedPeer,
) (FixedService, error) {
	policy, err := p.policy(ctx, p.generation.Commit)
	if err != nil {
		return FixedService{}, err
	}
	client := relay.Worker(peer)
	for _, site := range policy.Sites {
		if !policy.binding(site).Matches(peer.Binding) {
			continue
		}
		reader := fleetinstall.ServiceReader{ServiceRead: client.ServiceRead, Observe: client.Command,
			Authenticate: func() (fleetinstall.ServicePeer, bool) {
				live, ok := client.Peer()
				return site.Measurement.Expected, ok && fleetinventory.SameBinding(live, peer.Binding.Worker)
			},
			Runtime: func(call context.Context) (fleet.ExecutionPins, error) {
				status, readErr := client.Owner(call)
				if readErr != nil {
					return fleet.ExecutionPins{}, fmt.Errorf("worker pins: %w", readErr)
				}
				return status.Installed, nil
			}}
		service := FixedService{Peer: peer, Reader: reader}
		if site.Measurement.Scoped {
			route, routeErr := p.registeredRoute(site.Endpoint)
			if routeErr != nil {
				return FixedService{}, routeErr
			}
			service.Route = route
		}
		return service, nil
	}
	return FixedService{}, fleetinstall.ErrApprovalAbsent
}

// registeredRoute retains a scoped worker's remote route from the installed policy when it registers. The route is validated
// against this controller's hosts configuration, and it must be remote: an unconfigured or local site refuses registration.
func (p *productionReaders) registeredRoute(ep fleetinventory.Endpoint) (*ServiceRoute, error) {
	if !p.configured(ep) || ep.Local || ep.SSHHost == "" || !ep.Node {
		return nil, fleetinstall.ErrApprovalPeer
	}
	return &ServiceRoute{Address: ep.Address, SSHHost: ep.SSHHost, Node: ep.Node, Local: ep.Local}, nil
}

// peerDiscovery is one peer's private answer. A probe writes nothing shared;
// assembleSites records answers in target order.
type peerDiscovery struct {
	index        int
	name         string
	origin       bool
	site         deployedSite
	registration *fixedRegistration
	err          error
}

func (d peerDiscovery) failureKey() string {
	if d.origin {
		return "origin/" + d.name
	}
	return "fixed/" + d.name
}

// discoverPeers probes every target concurrently. Each answer is sent as soon
// as its probe returns, tagged with its target index. The channel closes once
// every probe has finished. Ending ctx ends every probe that observes it.
func discoverPeers(
	ctx context.Context,
	targets []hosts.Host,
	probe func(context.Context, hosts.Host) peerDiscovery,
) <-chan peerDiscovery {
	answers := make(chan peerDiscovery, len(targets))
	var probes sync.WaitGroup
	for i, target := range targets {
		probes.Go(func() {
			answer := probe(ctx, target)
			answer.index = i
			answers <- answer
		})
	}
	go func() {
		probes.Wait()
		close(answers)
	}()
	return answers
}

// collectPeers waits for every probe and returns the answers in target order.
func collectPeers(
	ctx context.Context,
	targets []hosts.Host,
	probe func(context.Context, hosts.Host) peerDiscovery,
) []peerDiscovery {
	answers := make([]peerDiscovery, len(targets))
	for answer := range discoverPeers(ctx, targets, probe) {
		answers[answer.index] = answer
	}
	return answers
}

// relevantPeers lists, in machine order, the peers that carry a fixed or
// origin role. The controller is never a peer.
func relevantPeers(machines []hosts.Host, controller string, classes []hosts.Class) []hosts.Host {
	var targets []hosts.Host
	for _, machine := range machines {
		if machine.Name == controller {
			continue
		}
		fixed := slices.ContainsFunc(
			classes,
			func(c hosts.Class) bool { return !c.Launched() && slices.Contains(c.Hosts, machine.Name) },
		)
		origin := slices.ContainsFunc(
			classes,
			func(c hosts.Class) bool { return slices.Contains(c.Reach, machine.Name) },
		)
		if fixed || origin {
			targets = append(targets, machine)
		}
	}
	return targets
}

func (p *productionReaders) probePeer(
	ctx context.Context,
	machine hosts.Host,
	release fleetinstall.RuntimeRelease,
	pins fleet.ExecutionPins,
	pools []fleet.Pool,
	classes []hosts.Class,
) peerDiscovery {
	if slices.ContainsFunc(
		classes,
		func(c hosts.Class) bool { return !c.Launched() && slices.Contains(c.Hosts, machine.Name) },
	) {
		site, registration, err := p.fixedSite(ctx, machine, release, pins)
		if err != nil {
			return peerDiscovery{name: machine.Name, err: err}
		}
		site.Endpoint.SSHHost = classAddress(classes, machine.Name)
		return peerDiscovery{name: machine.Name, site: site, registration: registration}
	}
	site, err := p.originSite(ctx, machine, pools, pins)
	return peerDiscovery{name: machine.Name, origin: true, site: site, err: err}
}

// assembleSites is the only writer of the policy's sites, the origin map, the
// failures and the registrations. Answers must be in target order.
func assembleSites(
	policy *servicePolicy,
	answers []peerDiscovery,
	registrations map[string]*fixedRegistration,
	failures map[string]error,
) map[string]fleet.Authority {
	origins := make(map[string]fleet.Authority)
	for _, answer := range answers {
		if answer.err != nil {
			failures[answer.failureKey()] = answer.err
			continue
		}
		if answer.origin {
			origins[answer.name] = answer.site.Endpoint.Host
			policy.Sites = append(policy.Sites, answer.site)
			continue
		}
		if answer.site.Endpoint.SSHHost == "" || !policy.binding(answer.site).Valid() {
			failures[answer.failureKey()] = fleetinstall.ErrApprovalPeer
			continue
		}
		policy.Sites = append(policy.Sites, answer.site)
		registrations[answer.name] = answer.registration
	}
	return origins
}

func (p *productionReaders) originSite(
	ctx context.Context,
	machine hosts.Host,
	pools []fleet.Pool,
	pins fleet.ExecutionPins,
) (deployedSite, error) {
	var site deployedSite
	if p.connections.Channel == nil {
		return site, fleetinstall.ErrApprovalAbsent
	}
	ch, readErr := p.connections.Channel(ctx, machine.Name)
	if readErr != nil || fleetinstall.Missing(ch) {
		return site, fleetinstall.ErrApprovalAbsent
	}
	authority, ok := ch.Peer()
	if !ok || authority.Name != machine.Name || !authority.OriginPC || authority.Worker ||
		authority.Controller ||
		!poolResourcesMatch(authority, pools) {
		return site, fleetinstall.ErrApprovalPeer
	}
	site.Endpoint = fleetinventory.Endpoint{
		Host:    authority.Snapshot(),
		Address: machine.Address,
		Node:    true,
		MaxAge:  time.Minute,
		Helper:  pins.Helper,
	}
	if err := p.channel(ctx, &site.Endpoint); err != nil {
		return site, err
	}
	site.Endpoint.Channel = nil
	return site, nil
}

func classAddress(classes []hosts.Class, name string) string {
	var target string
	for _, class := range classes {
		if class.Launched() || !slices.Contains(class.Hosts, name) {
			continue
		}
		address := strings.ReplaceAll(class.Address, "{name}", name)
		if target != "" && target != address {
			return ""
		}
		target = address
	}
	return target
}

func (p *productionReaders) policyGeneration(
	policy *servicePolicy,
	release fleetinstall.RuntimeRelease,
	previous fleetinstall.DeploymentID,
) (fleetinstall.DeploymentID, error) {
	digest, err := fleetinstall.ServicePolicy(*policy).Digest()
	if err != nil {
		return fleetinstall.DeploymentID{}, fmt.Errorf("encode installation policy: %w", err)
	}
	if previous.Generation != "" && p.connections.Deployment == nil &&
		(previous.PolicySHA256 != digest || previous.Commit != release.Commit || previous.DescriptorSHA256 != release.DescriptorSHA256) {
		policy.Journal.Revision = rand.Text()
		digest, err = fleetinstall.ServicePolicy(*policy).Digest()
		if err != nil {
			return fleetinstall.DeploymentID{}, fmt.Errorf("rotate installation: %w", err)
		}
	}
	id := fleetinstall.DeploymentID{
		Commit:           release.Commit,
		DescriptorSHA256: release.DescriptorSHA256,
		PolicySHA256:     digest,
		Generation:       policy.Journal.Revision,
	}
	return id, nil
}

func addToolchain(policy *servicePolicy, profile fleet.Profile, local fleetinstall.LocalPolicy) {
	chain := profile.Toolchain
	if chain.Entry != local.Tool.Entry || chain.LockSHA256 != local.Tool.LockSHA256 {
		return
	}
	for i := range policy.Sites {
		site := &policy.Sites[i]
		for _, pin := range site.Measurement.Tools {
			if !slices.Contains(profile.Capabilities.Tools, pin.Name) {
				continue
			}
			pin.Chain = chain
			if !slices.Contains(site.Endpoint.Tools, pin) {
				site.Endpoint.Tools = append(site.Endpoint.Tools, pin)
			}
		}
	}
}

// priorPublished is the generation this open continues. Every pass of one open
// reads the same one, so the controller-only pass cannot change the identity
// the full pass would have kept.
func (p *productionReaders) priorPublished() (fleetinstall.DeploymentID, error) {
	if p.published != nil {
		return p.published()
	}
	id, err := fleetinstall.Published(p.root, "policy.json")
	if err != nil {
		return id, fmt.Errorf("published policy: %w", err)
	}
	return id, nil
}

func (p *productionReaders) beginInstallation(ctx context.Context) (fleetinstall.DeploymentID, error) {
	// Reuse a nonce only if independent reconstruction yields the same
	// full service policy. A pending or mixed publication always rotates.
	previous, priorErr := p.priorPublished()
	p.generation.Generation = rand.Text()
	if priorErr == nil {
		p.generation.Generation = previous.Generation
	}
	if p.connections.Deployment != nil {
		expected, readErr := p.connections.Deployment(ctx)
		if readErr != nil || expected.Generation == "" {
			return fleetinstall.DeploymentID{}, fleetinstall.ErrApprovalAbsent
		}
		p.generation.Generation = expected.Generation
	}
	return previous, nil
}

type verifiedProject struct {
	project  fleetinstall.Project
	profiles []fleet.Profile
}

// Multiple accepted changes can authorize the same repository. Keep a
// single origin binding, and refuse conflicting declaration provenance.
func (p *productionReaders) verifiedProjects(
	ctx context.Context,
	work []store.FleetAgreement,
	origins map[string]fleet.Authority,
	failures map[string]error,
	tools fleetinstall.ToolManifest,
) []verifiedProject {
	type location struct{ host, repo string }
	groups := make(map[location]*verifiedProject)
	var order []location
	for _, input := range work {
		key := location{input.Host, input.Repository}
		project, profiles, err := p.project(ctx, origins[input.Host], input, tools)
		if err != nil {
			failures["project/"+input.Repository] = err
			continue
		}
		current, seen := groups[key]
		if !seen {
			groups[key] = &verifiedProject{project, profiles}
			order = append(order, key)
			continue
		}
		if current == nil || !current.merge(project, profiles) {
			failures["project/"+input.Repository] = errors.New("contradictory installation agreements")
			groups[key] = nil
		}
	}
	var result []verifiedProject
	for _, key := range order {
		if group := groups[key]; group != nil {
			result = append(result, *group)
		}
	}
	return result
}

func (v *verifiedProject) merge(project fleetinstall.Project, profiles []fleet.Profile) bool {
	if project.Source != v.project.Source || project.DeclarationSHA256 != v.project.DeclarationSHA256 ||
		project.Release != v.project.Release {
		return false
	}
	for change, revision := range project.Revisions {
		if v.project.Revisions == nil || v.project.Revisions[change] != "" && v.project.Revisions[change] != revision {
			return false
		}
		v.project.Revisions[change] = revision
	}
	for i, rule := range project.Rules {
		pos := slices.IndexFunc(
			v.project.Rules,
			func(r fleetinstall.Rule) bool { return slices.Equal(r.Argv, rule.Argv) },
		)
		if pos >= 0 {
			if !reflect.DeepEqual(v.project.Rules[pos], rule) || !reflect.DeepEqual(v.profiles[pos], profiles[i]) {
				return false
			}
			continue
		}
		v.project.Rules = append(v.project.Rules, rule)
		v.profiles = append(v.profiles, profiles[i])
	}
	return true
}

func (p *productionReaders) discoverSite(
	ctx context.Context,
	policy *servicePolicy,
	classes []hosts.Class,
	projects []verifiedProject,
	release fleetinstall.RuntimeRelease,
	pins fleet.ExecutionPins,
	restrictions fleetinstall.LocalPolicy,
	failures map[string]error,
) {
	if p.connections.Spot == nil && p.connections.Protected == nil &&
		slices.ContainsFunc(classes, func(c hosts.Class) bool { return c.Launched() }) {
		if spotErr := p.publishSpot(ctx, policy, classes, projects, release, pins, restrictions); spotErr != nil {
			failures["spot"] = spotErr
		}
	}
}
