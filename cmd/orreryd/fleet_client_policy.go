package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/store"
)

// ClientConnections belongs to the negotiated relay session. Current must
// verify the consumed assertion on that same live session and return the
// kernel peer's current cwd and the node's own configuration directory.
type ClientConnections struct {
	service   *clientService
	Lifecycle *enginehost.ClientLifecycle
	Consume   hostrelay.ConsumeClient
	Current   func(context.Context, hostrelay.ClientAssertion) (cwd, config string, err error)
	Custody   grants.ClientCustody
}

type clientPolicy struct {
	*productionReaders
	verify fleetinstall.VerifyRuntime
}

func (entry *productionReaders) clientPorts(verify fleetinstall.VerifyRuntime) enginehost.FleetClientPorts {
	client := clientPolicy{entry, verify}
	links := entry.connections.Clients
	if links.service != nil {
		links.Consume = links.service.consume(links.Consume)
	}
	if reclaim := links.Custody.Reclaim; reclaim != nil {
		links.Custody.Reclaim = func(ctx context.Context, admission fleet.ClientAdmission, grant grants.ClientGrant) error {
			if admission.GrantID == "" || grant.Lease != admission.Lease ||
				admission.GrantID != grant.Use.Attempt.GrantID {
				return fleet.ErrStaleRuling
			}
			if err := client.reclaim(ctx, admission, grant.Use); err != nil {
				return err
			}
			return reclaim(ctx, admission, grant)
		}
	}
	return enginehost.FleetClientPorts{
		Controller: entry.state.Controller,
		Consume:    links.Consume,
		Custody:    links.Custody,
		Lifecycle:  links.Lifecycle,
		Authorize:  client.authorize,
		Authority: fleet.ClientAuthority{
			Bind: func(ctx context.Context, admission fleet.ClientAdmission, binding fleet.Binding) (fleet.Binder, error) {
				binder := clientBinder{client, admission, binding.RequestID}
				if _, err := binder.bound(ctx, binding); err != nil {
					return nil, err
				}
				return binder, nil
			},
			Inventory:  client.inventory,
			CheckLocal: (fleet.Constraints{}).PackClient,
			BeforeUse:  client.beforeUse,
		},
	}
}

func (client clientPolicy) reclaim(ctx context.Context, admission fleet.ClientAdmission, use fleet.Use) error {
	msg := new(v1.AcquireRequest)
	if proto.Unmarshal([]byte(admission.Body), msg) != nil {
		return fleet.ErrStaleRuling
	}
	history, err := client.state.Store.ReadFleetHistory(ctx, use.Attempt.RequestID)
	if err != nil || history.Request.GetArrived() == nil {
		return fleet.ErrStaleRuling
	}
	in, err := client.authorize(ctx, clientAssertion(admission), msg)
	if err != nil {
		return err
	}
	in.Prior = history.Request.Prior
	binding, err := in.ClientBinding(msg, use.Attempt.RequestID, history.Request.Arrived.AsTime())
	if err != nil {
		return fmt.Errorf("restore client binding: %w", err)
	}
	if admission.AfterStop {
		state, readErr := client.state.Store.RestoreFleet(ctx)
		if readErr != nil {
			return fmt.Errorf("read prior client: %w", readErr)
		}
		prior, priorErr := grants.InterruptedClient(state, admission)
		if priorErr != nil ||
			!hostrelay.ClientAttempt(prior).Matches(hostrelay.ClientAttempt{Lease: admission.Lease, Use: use}) {
			return fleet.ErrStaleRuling
		}
		version, inventoryErr := client.inventory(ctx, admission, binding, client.state.Clock.Now())
		if inventoryErr != nil || len(version.Routes) == 0 {
			return fleet.ErrStaleRuling
		}
		return nil
	}
	return client.beforeUse(ctx, admission, binding, use)
}

func clientAssertion(admission fleet.ClientAdmission) hostrelay.ClientAssertion {
	return hostrelay.ClientAssertion{
		Peer:       admission.Lease.Process,
		ID:         admission.Assertion,
		Connection: admission.Connection,
		Request: hostrelay.ClientRequest{
			Work:      admission.Lease.Work,
			GrantID:   admission.GrantID,
			AfterStop: admission.AfterStop,
		},
	}
}

type clientWork struct {
	msg        *v1.AcquireRequest
	inputs     enginehost.FleetInputs
	resolution fleet.Resolution
	endpoint   fleetinventory.Endpoint
	policy     servicePolicy
	profile    fleet.Profile
	outputs    fleet.Outputs
	request    *fv.FleetRequest
}

// No managed job, transfer approval or builder is consulted. A project
// entry, when present, is authoritative even if its selection fails.
func (client clientPolicy) project(
	ctx context.Context,
	deployment fleetinstall.PolicyDeployment,
	machine fleet.Authority,
	msg *v1.AcquireRequest,
) (fleetinstall.Project, fleetinstall.Rule, error) {
	repo := msg.Project
	if !slices.ContainsFunc(
		deployment.Projects,
		func(entry fleetinstall.Project) bool {
			return entry.Repository == repo && entry.Origin.Name == machine.Name
		},
	) {
		// Resolve below must prove absence of both declaration sources.
		return fleetinstall.Project{
			Repository: repo,
			CommonDir:  filepath.Join(repo, ".git"),
			Source:     fv.FleetSource_FLEET_SOURCE_LEGACY_ORIGIN_ONLY,
		}, fleetinstall.Rule{}, nil
	}
	entry, err := deployment.Project(machine, repo)
	if err != nil {
		return entry, fleetinstall.Rule{}, fmt.Errorf("client project: %w", err)
	}
	if entry.Release.Commit != "" {
		if err := client.state.Store.VerifyFleetRelease(ctx, entry.Release); err != nil {
			return entry, fleetinstall.Rule{}, fmt.Errorf("verify client release: %w", err)
		}
	}
	rule, err := entry.Select(msg.Command)
	if err != nil {
		return entry, rule, fmt.Errorf("select client profile: %w", err)
	}
	return entry, rule, nil
}

func (client clientPolicy) valid(assertion hostrelay.ClientAssertion, msg *v1.AcquireRequest) bool {
	current := client.connections.Clients.Current
	peer := assertion.Peer
	selector, err := hostrelay.SelectClient(msg, assertion.Request.AfterStop)
	return err == nil && selector == assertion.Request && assertion.Connection != "" && assertion.ID != "" &&
		current != nil &&
		peer.Host != client.state.Controller &&
		peer.PID == int(msg.ClientPid) &&
		peer.Start > 0 &&
		filepath.IsAbs(msg.Project)
}

func (client clientPolicy) read(
	ctx context.Context,
	assertion hostrelay.ClientAssertion,
	msg *v1.AcquireRequest,
) (clientWork, error) {
	work := clientWork{msg: msg}
	current := client.connections.Clients.Current
	peer := assertion.Peer
	if !client.valid(assertion, msg) {
		return work, fleet.ErrStaleRuling
	}
	cwd, config, err := current(ctx, assertion)
	if err != nil {
		return work, fleet.ErrStaleRuling
	}
	base, err := client.clientSite(ctx, peer, &work)
	if err != nil {
		return work, err
	}
	machine := base.Authority
	project, rule, err := client.project(ctx, work.policy.PolicyDeployment, machine, msg)
	if err != nil {
		return work, err
	}
	origin := authorizedOrigin(machine, project, base.Policy, base.Capabilities, base.Runner)
	origin.Host = base.Host
	work.inputs, err = origin.ClientInputs(ctx, peer, cwd, config, msg)
	if err != nil {
		return work, fmt.Errorf("client checkout: %w", err)
	}
	if err := work.resolve(ctx, origin, project, rule, msg); err != nil {
		return work, err
	}
	end, dir, err := current(ctx, assertion)
	if err != nil || end != cwd || dir != config || ctx.Err() != nil {
		return work, fleet.ErrStaleRuling
	}
	return work, nil
}

func matchesClientMachine(machine fleet.Authority, peer fleet.ClientProcess) bool {
	return !machine.Controller && machine.LaunchedClass == "" && machine.BootID == peer.BootID &&
		machine.Machine.GetMachineId() == peer.MachineID && machine.Machine.GetIncarnation() == peer.Incarnation
}

func (client clientPolicy) clientSite(
	ctx context.Context,
	peer fleet.ClientProcess,
	work *clientWork,
) (enginehost.FleetOrigin, error) {
	commit := client.accepted.Runtime.Commit
	runtime, err := client.verify(ctx, commit)
	if err != nil {
		return enginehost.FleetOrigin{}, fmt.Errorf("verify client runtime: %w", err)
	}
	work.policy, err = client.policy(ctx, commit)
	if err != nil {
		return enginehost.FleetOrigin{}, err
	}
	policy, catalog, err := work.policy.Pins()
	if err != nil || !proto.Equal(policy, runtime.Pins.Policy) || !proto.Equal(catalog, runtime.Pins.Capabilities) {
		return enginehost.FleetOrigin{}, fleet.ErrStaleRuling
	}
	machine, host, err := client.origin(ctx, peer.Host)
	if err != nil || !matchesClientMachine(machine, peer) {
		return enginehost.FleetOrigin{}, fleet.ErrStaleRuling
	}
	for _, site := range work.policy.Sites {
		if fleetinventory.SameBinding(machine, site.Endpoint.Host) {
			work.endpoint = site.Endpoint
		}
	}
	if err := client.channel(ctx, &work.endpoint); err != nil {
		return enginehost.FleetOrigin{}, err
	}
	return enginehost.FleetOrigin{
		Authority:    machine,
		Host:         host,
		Policy:       policy,
		Capabilities: catalog,
		Runner:       runtime.Pins.Runner,
	}, nil
}

func (work *clientWork) resolve(
	ctx context.Context,
	origin enginehost.FleetOrigin,
	project fleetinstall.Project,
	rule fleetinstall.Rule,
	msg *v1.AcquireRequest,
) error {
	sel := work.inputs.Selection
	resolved, err := fleet.OnOrigin(origin.Host).Resolve(ctx, sel)
	if err != nil {
		return fmt.Errorf("client source: %w", err)
	}
	if resolved.Declaration.GetSha256() != project.DeclarationSHA256 {
		return fleet.ErrStaleRuling
	}
	work.resolution = resolved
	work.outputs = rule.Limits.Outputs
	if resolved.Manifest == nil {
		work.profile = rule.Diagnostic
		if len(project.Rules) == 0 {
			work.outputs = fleet.Outputs{Return: fleet.DeliveryDeny, Dump: fleet.DeliveryDeny}
			work.profile = fleet.Profile{Argv: msg.Command, Locality: fleet.LocalityOrigin, Outputs: work.outputs}
		}
		inputs := work.profile.Inputs
		if work.profile.Locality != fleet.LocalityOrigin || !slices.Equal(work.profile.Argv, msg.Command) ||
			len(inputs.Portable)+len(inputs.SiteBound) > 0 || work.profile.Outputs.Return == fleet.DeliveryReturn {
			return fleet.ErrStaleRuling
		}
	} else {
		profile, ok := resolved.Manifest.Profiles[rule.Profile]
		if !ok || !slices.Equal(profile.Argv, msg.Command) {
			return fleet.ErrStaleRuling
		}
		profile.Toolchain.LockSHA256 = resolved.LockSHA256[filepath.Join(profile.Tree, profile.Toolchain.Lock)]
		work.profile = profile
	}
	if err = origin.ClientWorkspace(ctx, work.inputs, work.profile); err != nil {
		return fmt.Errorf("verify client workspace: %w", err)
	}
	return nil
}

func (client clientPolicy) authorize(
	ctx context.Context,
	assertion hostrelay.ClientAssertion,
	msg *v1.AcquireRequest,
) (enginehost.FleetInputs, error) {
	work, err := client.read(ctx, assertion, msg)
	return work.inputs, err
}

type clientBinder struct {
	clientPolicy
	admission fleet.ClientAdmission
	requestID string
}

func (work *clientWork) matches(binding fleet.Binding) bool {
	expected, err := work.inputs.ClientBinding(work.msg, binding.RequestID, binding.Arrived)
	if err != nil || binding.Provenance == nil {
		return false
	}
	// History and derived sizing annotations come from the broker. The
	// durable request comparison below checks them again after submission.
	expected.Prior = binding.Prior
	// BindApprovedProfile recomputes both fields before comparing the journal.
	expected.Provenance.Sizing = binding.Provenance.Sizing
	expected.Provenance.SizingSources = binding.Provenance.SizingSources
	return sameInstalledBinding(expected, binding)
}

func (client clientBinder) bound(ctx context.Context, binding fleet.Binding) (clientWork, error) {
	admission := client.admission
	msg := new(v1.AcquireRequest)
	if client.requestID != binding.RequestID || !admission.Lease.Valid() ||
		proto.Unmarshal([]byte(admission.Body), msg) != nil {
		return clientWork{}, fleet.ErrStaleRuling
	}
	assertion := clientAssertion(admission)
	work, err := client.read(ctx, assertion, msg)
	if err != nil {
		return work, fmt.Errorf("revalidate client: %w", err)
	}
	if admission.Lease.Directory != binding.Checkout.Directory || !work.matches(binding) {
		return work, fmt.Errorf("changed client binding: %w", fleet.ErrStaleRuling)
	}
	work.request, _, err = work.resolution.BindApprovedProfile(binding)
	if err != nil {
		return work, fmt.Errorf("bind client: %w", err)
	}
	if work.request.Pins.Profile == "" {
		work.request.Minimum = work.profile.Minimum.Wire()
	}
	prior, err := client.state.Store.ReadFleetHistory(ctx, binding.RequestID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return work, fmt.Errorf("client history: %w", err)
	}
	if err == nil && !proto.Equal(prior.Request, work.request) {
		return work, fmt.Errorf("changed client request: %w", fleet.ErrStaleRuling)
	}
	return work, nil
}

func (client clientBinder) Bind(ctx context.Context, binding fleet.Binding) (*fv.FleetRequest, error) {
	work, err := client.bound(ctx, binding)
	if err != nil {
		return nil, err
	}
	return work.request, nil
}

func (client clientBinder) Revalidate(ctx context.Context, binding fleet.Binding, prior *fv.FleetRequest) error {
	req, err := client.Bind(ctx, binding)
	if err != nil || !proto.Equal(req, prior) {
		return fleet.ErrStaleRuling
	}
	return nil
}

func (client clientPolicy) inventory(
	ctx context.Context,
	admission fleet.ClientAdmission,
	binding fleet.Binding,
	at time.Time,
) (fleet.InventoryVersion, error) {
	work, err := (clientBinder{client, admission, binding.RequestID}).bound(ctx, binding)
	if err != nil {
		return fleet.InventoryVersion{}, err
	}
	state, err := client.state.Store.RestoreFleet(ctx)
	if err != nil {
		return fleet.InventoryVersion{}, fmt.Errorf("client reservations: %w", err)
	}
	return client.snapshot(ctx, admission, work, state, at)
}

func (client clientPolicy) snapshot(
	ctx context.Context,
	admission fleet.ClientAdmission,
	work clientWork,
	state store.FleetRestore,
	at time.Time,
) (fleet.InventoryVersion, error) {
	var empty fleet.InventoryVersion
	machine := work.endpoint.Host
	path, err := store.Path(client.state.Getenv)
	if err != nil || filepath.Dir(path) != client.state.StateDir {
		return empty, fleet.ErrStaleRuling
	}
	trust := fleetinventory.Trust{
		Bindings:  []fleet.Authority{machine},
		Known:     work.policy.Catalog,
		Policy:    work.inputs.Policy,
		OutputCap: work.outputs,
	}
	for _, entry := range work.policy.Paths {
		if len(entry.Devices) == 0 && proto.Equal(machine.Machine, entry.Reach.Origin) &&
			proto.Equal(machine.Machine, entry.Reach.Destination) {
			trust.Routes = append(trust.Routes, entry.Reach)
		}
	}
	reader := fleetinventory.Reader{Getenv: client.state.Getenv, Store: store.NewReader(path), Trust: trust}
	inv, err := reader.ReadInventory(ctx, enginehost.ClientFacts(state, work.request.RequestId))
	if err != nil || inv.StoreUnavailable || !poolResourcesMatch(machine, inv.Pools) {
		return empty, fleet.ErrStaleRuling
	}
	now := client.state.Clock.Now
	obs, err := work.endpoint.Observer(now).Observe(ctx, machine, at)
	if err != nil {
		return empty, fmt.Errorf("observe client: %w", err)
	}
	obs.Resources = work.resources(inv, machine)
	inv.Facts.Origin = obs
	inv.Facts.Machines = []fleet.Observation{obs}
	inv.Facts.AsOf = now()
	if inv.Facts.AsOf.Before(at) {
		return empty, fleet.ErrStaleRuling
	}
	// Recheck after the probe, which may have crossed a reconnect.
	assertion := clientAssertion(admission)
	cwd, _, err := client.connections.Clients.Current(ctx, assertion)
	if err != nil || cwd != admission.Lease.Directory || ctx.Err() != nil {
		return empty, fleet.ErrStaleRuling
	}
	return work.routes(inv, admission)
}

func (work *clientWork) resources(inv fleet.Inventory, machine fleet.Authority) []string {
	var resources []string
	// Only expose members bound by both the observed node files and
	// private machine inventory. The broker selects the exact subset.
	for _, pool := range inv.Pools {
		if pool.Host == machine.Name && slices.ContainsFunc(work.msg.Pools, func(def *v1.PoolDefinition) bool {
			return def.GetName() == pool.Name && def.GetHost() == machine.Name && int(def.GetCap()) == pool.Cap &&
				slices.Equal(def.GetMembers(), pool.Members)
		}) {
			resources = append(resources, pool.Members...)
		}
	}
	return resources
}

func (work *clientWork) routes(inv fleet.Inventory, admission fleet.ClientAdmission) (fleet.InventoryVersion, error) {
	data, err := json.Marshal(
		[]any{
			work.request.RequestId,
			admission.Lease,
			work.request.Pins,
			work.endpoint,
			work.profile,
			inv.Pools,
			inv.Classes,
			inv.Routes,
		},
	)
	if err != nil {
		return fleet.InventoryVersion{}, fmt.Errorf("encode client mapping: %w", err)
	}
	version := fmt.Sprintf("%x", sha256.Sum256(data))
	result := fleet.InventoryVersion{Inventory: inv, Version: version, Routes: make(map[string]fleet.Candidate)}
	routes := work.profile.Routes
	if len(routes) == 0 && work.resolution.Manifest == nil {
		routes = []fleet.Route{{}}
	}
	for index, route := range routes {
		key := fmt.Sprintf("client-%s-%d", version, index)
		candidate := fleet.Candidate{
			RequestID:   work.request.RequestId,
			RouteID:     key,
			Origin:      work.inputs.Origin,
			Destination: work.inputs.Origin,
			Route:       route,
			Profile:     work.profile,
			Inventory:   inv,
		}
		check, _ := (fleet.Constraints{}).PackClient(admission, candidate, nil)
		if !check.Satisfied {
			result.Findings = append(result.Findings, check.Findings...)
			continue
		}
		result.Routes[key] = candidate
	}
	return result, nil
}

func (client clientPolicy) beforeUse(
	ctx context.Context,
	admission fleet.ClientAdmission,
	binding fleet.Binding,
	use fleet.Use,
) error {
	work, err := (clientBinder{client, admission, binding.RequestID}).bound(ctx, binding)
	if err != nil {
		return err
	}
	state, err := client.state.Store.RestoreFleet(ctx)
	if err != nil {
		return fmt.Errorf("restore client reservation: %w", err)
	}
	active, err := enginehost.ClientUse(state, admission, binding, use, work.request)
	if err != nil {
		return fmt.Errorf("client custody: %w", err)
	}
	version, err := client.snapshot(ctx, admission, work, state, client.state.Clock.Now())
	if err != nil {
		return err
	}
	if !work.matchesMembers(use.Placement.Members) {
		return fleet.ErrStaleRuling
	}
	return checkClientUse(state, version, admission, binding, use, active)
}

// Reclaim cannot silently drop a need or substitute another pool.
func (work *clientWork) matchesMembers(members []fleet.Member) bool {
	counts := make(map[string]int)
	seen := make(map[string]bool)
	for _, member := range members {
		if seen[member.Name] {
			return false
		}
		seen[member.Name] = true
		counts[member.Pool]++
	}
	if len(counts) != len(work.msg.Needs) {
		return false
	}
	for _, need := range work.msg.Needs {
		if counts[need.GetPool()] != int(need.GetCount()) {
			return false
		}
	}
	return true
}

func checkClientUse(
	state store.FleetRestore,
	version fleet.InventoryVersion,
	admission fleet.ClientAdmission,
	binding fleet.Binding,
	use fleet.Use,
	active []fleet.Allocation,
) error {
	place := use.Placement
	candidate, ok := version.Routes[place.RouteID]
	if !ok {
		return fleet.ErrStaleRuling
	}
	resources := slices.Clone(candidate.Profile.Exclusive.Resources)
	for _, member := range place.Members {
		if member.Host != admission.Lease.Process.Host ||
			!slices.ContainsFunc(version.Inventory.Pools, func(entry fleet.Pool) bool {
				return entry.Host == member.Host && entry.Name == member.Pool &&
					slices.Contains(entry.Members, member.Name)
			}) {
			return fleet.ErrStaleRuling
		}
		resources = append(resources, member.Name)
	}
	candidate.Profile.Exclusive.Resources = resources
	check, charge := (fleet.Constraints{}).PackClient(admission, candidate, active)
	selection := grants.FleetSelection{
		Target:    use.Version,
		Placement: place,
		Project:   binding.Selection.Repository,
		Resources: resources,
		Hard:      check,
	}
	reclaim := admission.GrantID != "" && !admission.AfterStop
	if err := selection.CheckClientHolds(state, use, charge, reclaim); err != nil {
		return fmt.Errorf("client hold: %w", err)
	}
	return nil
}
