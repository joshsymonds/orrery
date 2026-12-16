package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/store"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
)

// Only recover the existing controlled slot. A configured class or a
// matching name in the launcher listing cannot create a reservation.
type spotConnection struct {
	mu        sync.Mutex
	attempt   func(context.Context) (ft.Intent, fi.Work, fi.ApprovalPorts, error)
	serve     func(context.Context, *ft.SpotSigner, ft.SpotSession) error
	signer    *ft.SpotSigner
	candidate fleet.Candidate
	origins   map[string]*ft.OriginSSH
	// authorities are the origins the class reaches, by name, as the project
	// policy states them. They authenticate equipment exchanges, never a guest.
	authorities map[string]fleet.Authority
	// witness keeps each launched guest's first machine and boot for this
	// process, so a reconnect that differs is refused.
	witness  *coldWitness
	worker   fleet.Authority
	readers  *productionReaders
	state    ControllerState
	provider fi.Provider
	target   fleet.CapacityIdentity
	launcher hostexec.Host
}

func (state ControllerState) ownedSlot(ctx context.Context) (fleet.CapacitySnapshot, error) {
	histories, err := state.Store.ReclaimCapacity(ctx)
	if err != nil || len(histories) != 1 || len(histories[0].Entries) == 0 ||
		len(histories[0].Occupancy.Unresolved) != 0 {
		return fleet.CapacitySnapshot{}, errors.New("spot discovery requires one resolved controlled capacity journal")
	}
	entries := histories[0].Entries
	head := entries[len(entries)-1].After
	t := head.Target
	if head.Slot != histories[0].Slot || head.EffectUncertain || head.Pending != nil || head.Intervention != "" ||
		t.Machine.GetMachineId() == "" || t.Region == "" || t.ProviderID == "" || t.Machine.GetIncarnation() != t.Region+"/"+t.ProviderID ||
		slices.ContainsFunc(head.Fenced, func(old fleet.CapacityIdentity) bool {
			return old.ProviderID == t.ProviderID || proto.Equal(t.Machine, old.Machine)
		}) {
		return fleet.CapacitySnapshot{}, fleet.ErrCapacityUnavailable
	}
	return head, nil
}

// Node commands require an absolute service-owned working directory.
type launcherHost struct {
	hostexec.Host
	dir string
}

func (h launcherHost) Command(ctx context.Context, call hostexec.CommandCall) ([]byte, error) {
	if call.Dir == "" {
		call.Dir = h.dir
	}
	out, err := h.Host.Command(ctx, call)
	if err != nil {
		return out, fmt.Errorf("launcher command: %w", err)
	}
	return out, nil
}

func (state ControllerState) discoverSpot(ctx context.Context, classes []hosts.Class) (*spotConnection, error) {
	head, err := state.ownedSlot(ctx)
	if err != nil {
		return nil, err
	}
	class, ok := classNamed(classes, head.Class)
	if !ok || !enginehost.OperationLauncher(class) || class.Most != 1 || class.Launcher != head.Launcher ||
		class.Launcher == state.Controller || !strings.HasSuffix(class.Address, "@{name}") {
		return nil, errors.New("spot discovery requires the matching single-slot private launcher class")
	}
	host, err := state.Hosts.Host(class.Launcher)
	if err != nil || fi.Missing(host) {
		return nil, errors.New("spot discovery requires authenticated launcher command reach")
	}
	if _, local := host.(*hostexec.Local); local {
		return nil, fleet.ErrCapacityUnavailable
	}
	launcher := launcherHost{host, state.StateDir}
	source := spotAuthority{
		Host:       launcher,
		Now:        state.Clock.Now,
		spotSource: spotSource{Class: class, MaxAge: time.Minute},
	}
	sample, _, err := source.sample(ctx)
	limit, parseErr := strconv.ParseFloat(sample.Limit, 64)
	if err != nil || parseErr != nil || !(limit > 0) || math.IsInf(limit, 0) {
		return nil, errors.New("spot discovery requires the launcher's existing monthly USD budget observation")
	}
	conn := &spotConnection{state: state, target: head.Target, launcher: launcher, provider: fi.Provider{
		Slot: head.Slot, Class: class, MaxAge: source.MaxAge, BudgetUSD: limit,
	}}
	// The journal machine is only a constraint for the first ownership read.
	// The pinned guest must measure the same machine before publication.
	worker := fleet.Authority{
		Name:          head.Target.Name,
		Machine:       head.Target.Machine,
		Worker:        true,
		LaunchedClass: class.Name,
	}
	conn.provider.Inventory = conn.inventory(worker)
	return conn, nil
}

func (conn *spotConnection) inventory(worker fleet.Authority) fleetinventory.Reader {
	return fleetinventory.Reader{Getenv: conn.state.Getenv, Trust: fleetinventory.Trust{
		Bindings: []fleet.Authority{
			worker.Snapshot(),
		},
		BudgetsUSD: map[string]float64{conn.provider.Class.Name: conn.provider.BudgetUSD},
	}}
}

func (conn *spotConnection) observe(ctx context.Context) (fleet.CapacitySnapshot, fleet.CapacityObservation, error) {
	head, err := conn.state.ownedSlot(ctx)
	reader := conn.provider
	var none fleet.CapacityObservation
	service := protectedSpot{state: conn.state, SpotServices: SpotServices{Provider: reader}}
	if err != nil || head.Slot != reader.Slot || head.Class != reader.Class.Name ||
		head.Launcher != reader.Class.Launcher || !sameSpotTarget(head.Target, conn.target) || !service.configured() {
		return head, none, fleet.ErrCapacityUnavailable
	}
	authority := &spotAuthority{
		Host:       conn.launcher,
		Now:        conn.state.Clock.Now,
		Journal:    conn.state.Store,
		spotSource: spotSource{Class: reader.Class, MaxAge: reader.MaxAge},
		slot:       reader.Slot,
		inventory:  reader.Inventory,
		budget:     reader.BudgetUSD,
	}
	observer := enginehost.CapacityLauncher{
		Authority: enginehost.CapacityAuthority{Slot: reader.Slot, Class: reader.Bounds(), Inventory: reader.Inventory},
		Class:     reader.Class,
		Hosts:     hostexec.Map{reader.Class.Launcher: conn.launcher},
		Now:       conn.state.Clock.Now,
		Facts:     authority,
		Guard:     reader.Guard,
		LaunchDir: conn.state.StateDir,
	}
	obs, err := observer.ObserveCapacity(ctx, head)
	if err != nil || !fi.OwnedSpot(head, obs, conn.state.Clock.Now()) || len(obs.Occupants) != 1 ||
		obs.Occupants[0] != head.Target.Machine.Incarnation || obs.Provider.BudgetRemaining == nil || !(*obs.Provider.BudgetRemaining > 0) ||
		!slices.Contains(obs.AuthorizedActions, fleet.CapacityReuse) {
		return head, none, errors.New("spot use requires fresh owned singleton, launcher coverage and remaining budget")
	}
	return head, obs, nil
}

func (conn *spotConnection) pin(
	ctx context.Context,
	target fleet.CapacityIdentity,
	region string,
) (fi.LaunchPin, error) {
	if !sameSpotTarget(conn.target, target) || region != target.Region {
		return fi.LaunchPin{}, fleet.ErrCapacityUnavailable
	}
	head, obs, err := conn.observe(ctx)
	if err != nil {
		return fi.LaunchPin{}, err
	}
	pin, err := fi.ReadLauncherPin(ctx, conn.launcher, conn.state.StateDir, target, region)
	if err != nil {
		return fi.LaunchPin{}, errors.New(
			"spot SSH requires the matching protected launcher operation and known_hosts key",
		)
	}
	current, readErr := conn.state.ownedSlot(ctx)
	if readErr != nil || current.Revision != head.Revision || !fi.OwnedSpot(current, obs, conn.state.Clock.Now()) {
		return fi.LaunchPin{}, fleet.ErrCapacityUnavailable
	}
	return pin, nil
}

func sameSpotTarget(a, binding fleet.CapacityIdentity) bool {
	return a.LaunchID == binding.LaunchID && a.Generation == binding.Generation && a.ProviderID == binding.ProviderID &&
		a.Region == binding.Region &&
		a.Name == binding.Name &&
		proto.Equal(a.Machine, binding.Machine)
}

func (conn *spotConnection) originSSH(origin fleet.Authority, login string) *ft.OriginSSH {
	return &ft.OriginSSH{Open: func(ctx context.Context, req ft.SSHRequest) (io.ReadWriteCloser, error) {
		if req.Host != login || !slices.Contains(conn.provider.Class.Reach, origin.Name) || conn.state.Relay == nil {
			return nil, fi.ErrApprovalPeer
		}
		host, err := conn.state.Hosts.Host(origin.Name)
		if err != nil || fi.Missing(host) || !conn.state.originMachine(ctx, host, origin) {
			return nil, fi.ErrApprovalPeer
		}
		pin, err := conn.pin(ctx, conn.target, conn.target.Region)
		if err != nil || pin.Key != req.Key {
			return nil, fi.ErrApprovalStale
		}
		return conn.state.Relay.OpenSpot(ctx, conn.state.Controller, origin.Name, host, conn.state.StateDir, req)
	}}
}

func (conn *spotConnection) origin(ctx context.Context, binding ft.SpotBinding) (*ft.OriginSSH, error) {
	if conn.readers == nil {
		return nil, fi.ErrApprovalPeer
	}
	policy, err := conn.readers.policy(ctx, conn.readers.accepted.Runtime.Commit)
	if err != nil || !fleetinventory.SameBinding(binding.Worker, conn.worker) {
		return nil, fi.ErrApprovalPeer
	}
	for _, site := range policy.Sites {
		expected := site.Endpoint.Host
		if proto.Equal(expected.Machine, binding.Origin) && conn.origins[expected.Name] != nil {
			live, _, err := conn.readers.origin(ctx, expected.Name)
			if err == nil && fleetinventory.SameBinding(live, expected) {
				return conn.origins[expected.Name], nil
			}
		}
	}
	return nil, fi.ErrApprovalPeer
}

func (reader *productionReaders) publishSpot(
	ctx context.Context,
	policy *servicePolicy,
	classes []hosts.Class,
	projects []verifiedProject,
	release fi.RuntimeRelease,
	pins fleet.ExecutionPins,
	local fi.LocalPolicy,
) error {
	conn, err := reader.state.discoverSpot(ctx, classes)
	if err != nil {
		// Ownership is refused, but a launched guest may still need measuring
		// to reach it. The measuring connection never transfers.
		if pre, preErr := reader.state.measuringSpot(ctx, classes, projects, local); preErr == nil {
			reader.measuring = pre
		}
		return err
	}
	class := conn.provider.Class
	if slices.ContainsFunc(policy.Sites, func(site deployedSite) bool {
		work := site.Endpoint.Host
		return work.Name == conn.target.Name || work.Machine.GetMachineId() == conn.target.Machine.MachineId
	}) || conn.target.Machine.MachineId == policy.Controller.Machine.GetMachineId() {
		return fi.ErrApprovalPeer
	}
	login := strings.ReplaceAll(class.Address, "{name}", conn.target.Name)
	profiles, first := conn.selectProfiles(projects, login, local)
	if first == nil {
		return errors.New(
			"spot discovery requires an approved origin, class route and release-backed attempt toolchain",
		)
	}
	pin, err := conn.pin(ctx, conn.target, conn.target.Region)
	if err != nil {
		return err
	}
	root := filepath.Join(conn.state.StateDir, "fleet-spot-pins")
	key, err := pin.DiscoveryKey(root, conn.target, first)
	if err != nil {
		return fmt.Errorf("spot discovery pin: %w", err)
	}
	worker := fleet.Authority{
		Name:          conn.target.Name,
		Worker:        true,
		Machine:       conn.target.Machine,
		LaunchedClass: class.Name,
	}
	ssh := ft.SSHOwner{
		Host:              login,
		AuthenticatedPeer: func() (fleet.Authority, bool) { return worker, ctx.Err() == nil },
		SpotPin: func(_ context.Context, host string, work fleet.Authority) (ft.SSHKey, error) {
			if host != login || !proto.Equal(work.Machine, conn.target.Machine) {
				return ft.SSHKey{}, fi.ErrApprovalPeer
			}
			return key, nil
		},
	}
	dep := fi.Deployment{
		Scoped:   true,
		Eligible: true,
		Pins:     pins,
		MaxAge:   conn.provider.MaxAge,
		Expected: fi.ServicePeer{
			Name:        conn.target.Name,
			Address:     conn.target.Name,
			SSHHost:     login,
			Class:       class.Name,
			Incarnation: conn.target.Machine.Incarnation,
			Worker:      true,
			ServiceIdentity: ft.ServiceIdentity{
				Principal: fmt.Sprintf("%x", sha256.Sum256([]byte(pin.Key))),
				Process:   "orrery-fleet-owner-bootstrap",
				Revision:  release.DescriptorSHA256,
			},
		},
	}
	ep, err := dep.SpotEquipment(ctx, conn.state.Clock.Now, ssh.SpotProbe, profiles, local)
	if err != nil || !proto.Equal(ep.Host.Machine, conn.target.Machine) || !fleetinventory.Pinned(ep.Host) {
		return errors.New("spot discovery requires matching machine and boot from strict origin SSH probes")
	}
	conn.worker = ep.Host.Snapshot()
	conn.provider.Inventory = conn.inventory(conn.worker)
	conn.readers = reader
	conn.attempt = conn.installedAttempt
	reader.connection = conn
	policy.Sites = append(policy.Sites, deployedSite{Endpoint: ep, Measurement: dep})
	conn.addPaths(policy, projects, ep)
	return nil
}

func (conn *spotConnection) addPaths(policy *servicePolicy, projects []verifiedProject, ep fleetinventory.Endpoint) {
	class := conn.provider.Class
	for _, project := range projects {
		origin := project.project.Origin
		if conn.origins[origin.Name] == nil {
			continue
		}
		for _, profile := range project.profiles {
			if slices.ContainsFunc(
				ep.Tools,
				func(tool fleetinventory.ToolPin) bool { return tool.Chain == profile.Toolchain },
			) {
				addClassRoutes(policy, class, origin, ep.Host, profile)
			}
		}
	}
}

func (conn *spotConnection) install(ctx context.Context, state ControllerState) (SpotInstallation, error) {
	// Every pin carries an authenticated origin opener. There is no local
	// fallback executable on the controller. The premeasurement reach needs the
	// original hosts, so it is built before they narrow to the launcher.
	premeasure := conn.premeasure(state)
	state.Hosts = hostexec.Map{conn.provider.Class.Launcher: conn.launcher}
	return NewSpotInstallation(ctx, state, SpotServices{
		connection: conn, premeasure: premeasure,
		Provider: conn.provider, SSHExecutable: "ssh", Launcher: conn.pin, Origin: conn.origin,
		Deployment: conn.deployment, Approval: conn.approval, Journal: conn.journal, Authenticate: conn.authenticate,
	})
}

// measuringHead returns the head of the state's one resolved controlled capacity
// journal, and refuses a journal whose slot identity is incomplete.
func (state ControllerState) measuringHead(ctx context.Context) (fleet.CapacitySnapshot, error) {
	histories, err := state.Store.ReclaimCapacity(ctx)
	if err != nil || len(histories) != 1 || len(histories[0].Entries) == 0 ||
		len(histories[0].Occupancy.Unresolved) != 0 {
		return fleet.CapacitySnapshot{}, errors.New("premeasure requires one resolved controlled capacity journal")
	}
	head := histories[0].Entries[len(histories[0].Entries)-1].After
	if head.Slot != histories[0].Slot || head.Class == "" || head.Launcher == "" {
		return fleet.CapacitySnapshot{}, errors.New("premeasure requires the journal's slot identity")
	}
	return head, nil
}

// measuringBudget reads the launcher's monthly USD budget, which must be a
// positive finite number for a measurement to be bounded.
func measuringBudget(ctx context.Context, source spotAuthority) (float64, error) {
	sample, _, err := source.sample(ctx)
	limit, parseErr := strconv.ParseFloat(sample.Limit, 64)
	if err != nil || parseErr != nil || !(limit > 0) || math.IsInf(limit, 0) {
		return 0, errors.New("premeasure requires the launcher's existing monthly USD budget observation")
	}
	return limit, nil
}

// measuringSpot is the connection a launched guest is measured through before
// its slot is owned. It takes the one controlled slot from the journal, the
// class and launcher verified against the hosts files, and the launcher's
// budget observation. It never reads ownership, so a pending launch and a
// guest with no machine yet can still be measured. It has no worker, attempt
// or serve, so no deployment, journal or origin session can open through it.
func (state ControllerState) measuringSpot(
	ctx context.Context,
	classes []hosts.Class,
	projects []verifiedProject,
	local fi.LocalPolicy,
) (*spotConnection, error) {
	if state.Relay == nil {
		return nil, errors.New("premeasure requires the controller relay")
	}
	head, err := state.measuringHead(ctx)
	if err != nil {
		return nil, err
	}
	class, ok := classNamed(classes, head.Class)
	if !ok || !enginehost.OperationLauncher(class) || class.Most != 1 || class.Launcher != head.Launcher ||
		class.Launcher == state.Controller || !strings.HasSuffix(class.Address, "@{name}") {
		return nil, errors.New("premeasure requires the matching single-slot private launcher class")
	}
	host, err := state.Hosts.Host(class.Launcher)
	if err != nil || fi.Missing(host) {
		return nil, errors.New("premeasure requires authenticated launcher command reach")
	}
	if _, isLocal := host.(*hostexec.Local); isLocal {
		return nil, fleet.ErrCapacityUnavailable
	}
	launcher := launcherHost{host, state.StateDir}
	source := spotAuthority{
		Host:       launcher,
		Now:        state.Clock.Now,
		spotSource: spotSource{Class: class, MaxAge: time.Minute},
	}
	limit, err := measuringBudget(ctx, source)
	if err != nil {
		return nil, err
	}
	conn := &spotConnection{
		state:       state,
		launcher:    launcher,
		witness:     &coldWitness{first: map[fi.PremeasureIdentity]coldWitnessed{}},
		authorities: allowedOrigins(class, projects, local),
		provider: fi.Provider{
			Slot: head.Slot, Class: class, MaxAge: source.MaxAge, BudgetUSD: limit,
		},
		// The one transfer gate. Without an attempt no evidence, deployment,
		// approval or journal session can be built before ownership.
		attempt: func(context.Context) (ft.Intent, fi.Work, fi.ApprovalPorts, error) {
			return ft.Intent{}, fi.Work{}, fi.ApprovalPorts{}, fi.ErrApprovalAbsent
		},
	}
	worker := fleet.Authority{
		Name:          head.Target.Name,
		Machine:       head.Target.Machine,
		Worker:        true,
		LaunchedClass: class.Name,
	}
	conn.provider.Inventory = conn.inventory(worker)
	return conn, nil
}

// allowedOrigins are the origins a verified project lets the class reach. The
// test matches selectProfiles: the origin is an equipment origin the class
// reaches, not the controller, and one of its profiles routes to the class on
// the local toolchain.
func allowedOrigins(class hosts.Class, projects []verifiedProject, local fi.LocalPolicy) map[string]fleet.Authority {
	out := make(map[string]fleet.Authority)
	for _, project := range projects {
		origin := project.project.Origin
		if !slices.Contains(class.Reach, origin.Name) || !origin.OriginPC || origin.Controller {
			continue
		}
		for _, profile := range project.profiles {
			if slices.ContainsFunc(profile.Routes, func(r fleet.Route) bool { return r.Class == class.Name }) &&
				profile.Toolchain.Entry == local.Tool.Entry && profile.Toolchain.LockSHA256 == local.Tool.LockSHA256 &&
				profile.Toolchain.Cache == fleet.CacheAttempt {
				out[origin.Name] = origin
				break
			}
		}
	}
	return out
}

// premeasure is the production reach to a launched guest before its machine is
// known. It needs the controller relay and the class's launcher, the authorized
// origin's host, and the state directory. Without them it is nil, and the guest
// stays unmeasured. The origin is resolved on each use from the verified reach,
// not from a snapshot taken at construction, so a later publication is the one
// measured through. The launcher supplies only the pin. The origin opens the
// exchange and must prove its own machine and boot first.
func (conn *spotConnection) premeasure(state ControllerState) *spotPremeasure {
	class := conn.provider.Class
	if state.Relay == nil || fi.Missing(conn.launcher) || state.StateDir == "" || fi.Missing(state.Hosts) {
		return nil
	}
	conn.mu.Lock()
	if conn.witness == nil {
		conn.witness = &coldWitness{first: map[fi.PremeasureIdentity]coldWitnessed{}}
	}
	witness := conn.witness
	conn.mu.Unlock()
	relay := state.Relay
	open := func(ctx context.Context, originHost hostexec.Host, o fleet.Authority, dir string, req ft.SSHRequest) (io.ReadWriteCloser, error) {
		return relay.OpenSpotEquipment(ctx, state.Controller, o.Name, originHost, dir, req)
	}
	return &spotPremeasure{
		Measure: func(ctx context.Context, id fi.PremeasureIdentity) (coldOrigin, error) {
			origin, host, ok := conn.measuringOrigin(state)
			if !ok {
				return coldOrigin{}, fi.ErrApprovalPeer
			}
			return guestMeasure(
				conn.launcher,
				state.StateDir,
				class.Address,
				filepath.Join(state.StateDir, "fleet-premeasure-origin"),
				origin,
				host,
				state.originMachine,
				open,
				witness,
			)(ctx, id)
		},
		Workers: func(worker fleet.Authority) fleet.InventoryReader { return conn.inventory(worker) },
	}
}

// measuringOrigin is the first verified origin the class reaches that the
// original hosts still hold, read at the moment of use.
func (conn *spotConnection) measuringOrigin(state ControllerState) (fleet.Authority, hostexec.Host, bool) {
	for _, name := range slices.Sorted(maps.Keys(conn.authorities)) {
		if !slices.Contains(conn.provider.Class.Reach, name) {
			continue
		}
		host, err := state.Hosts.Host(name)
		if err != nil || fi.Missing(host) {
			continue
		}
		return conn.authorities[name], host, true
	}
	return fleet.Authority{}, nil, false
}

func (conn *spotConnection) bind(serve func(context.Context, *ft.SpotSigner, ft.SpotSession) error) {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	conn.serve = serve
}

func (conn *spotConnection) liveIntent(ctx context.Context) (ft.Intent, error) {
	view, err := conn.state.Store.RestoreFleet(ctx)
	if err != nil {
		return ft.Intent{}, fi.ErrApprovalAbsent
	}
	var owner fleet.AttemptFence
	for _, h := range view.Histories {
		live, _ := store.FleetOwner(h)
		if live.LeaseID == "" || !proto.Equal(live.Machine, conn.worker.Machine) {
			continue
		}
		if owner.LeaseID != "" || live.AttemptID == "" || h.ValidateLinks() != nil {
			return ft.Intent{}, fi.ErrApprovalStale
		}
		owner = live
	}
	intent, err := ft.SpotIntent(ctx, filepath.Join(conn.state.StateDir, "fleet"), owner)
	if err != nil {
		return ft.Intent{}, fmt.Errorf("live intent: %w", err)
	}
	return intent, nil
}

func (conn *spotConnection) work(ctx context.Context, id string) (releasedOrigin, fi.Work, ReleasePolicy, error) {
	reader := conn.readers
	services, err := reader.readers(ctx, reader.state)
	if err != nil {
		return releasedOrigin{}, fi.Work{}, ReleasePolicy{}, err
	}
	services.deployments = reader.builders
	services.Fixed = reader.fixed
	services.Work.Deployment = services.deployment
	services.Work.Job = services.job
	services.Work.Intent = ft.ManagedIntent(services.PrivateRoot)
	release := releaseReader{ReleasePolicy: services.Work, runtime: services.verify}
	origin, work, err := release.work(ctx, id)
	return origin, work, services.Work, err
}

// installedAttempt joins the private executor state to the same release
// and durable occurrence used by the fixed path, without resolving topology
// recursively while servicing a journal read.
func (conn *spotConnection) installedAttempt(ctx context.Context) (ft.Intent, fi.Work, fi.ApprovalPorts, error) {
	var ports fi.ApprovalPorts
	in, err := conn.liveIntent(ctx)
	if err != nil {
		return ft.Intent{}, fi.Work{}, ports, err
	}
	fence := in.Plan.Fence
	_, work, service, err := conn.work(ctx, fence.RequestId)
	if err != nil {
		return ft.Intent{}, fi.Work{}, ports, err
	}
	ports, err = conn.readers.occurrences(conn.state).servicePorts(work, fi.FixedBinding{}, false)
	if err != nil {
		return ft.Intent{}, fi.Work{}, ports, err
	}
	ports.Intent = func(call context.Context, key ft.Key) (ft.Intent, error) {
		if key.RequestID != fence.RequestId || key.AttemptID != fence.AttemptId {
			return ft.Intent{}, fi.ErrApprovalStale
		}
		return service.currentOccurrence(call, work, fence, in.Route)
	}
	return in, work, ports, nil
}

func (conn *spotConnection) evidence(ctx context.Context) (fi.SpotRecord, fi.SpotApproval, error) {
	var record fi.SpotRecord
	var approval fi.SpotApproval
	in, work, ports, err := conn.attempt(ctx)
	fence := in.Plan.Fence
	if err != nil || !conn.matchesAttempt(in, work) {
		return record, approval, fi.ErrApprovalStale
	}
	reader := conn.readers
	policy, err := reader.policy(ctx, reader.accepted.Runtime.Commit)
	if err != nil {
		return record, approval, err
	}
	originHost, _, err := reader.origin(ctx, work.Binding.Checkout.Host)
	if err != nil || !proto.Equal(originHost.Machine, work.Request.Origin) {
		return record, approval, fi.ErrApprovalPeer
	}
	digest, err := fi.RequestSHA256(work.Request)
	if err != nil {
		return record, approval, fi.ErrApprovalStale
	}
	approved := approvedOccurrence{RequestSHA256: digest}
	runtime, err := reader.runtime.Verify(ctx, reader.accepted.Runtime.Commit)
	if err != nil {
		return record, approval, fi.ErrApprovalStale
	}
	runtime.Pins.Policy, runtime.Pins.Capabilities, err = policy.Pins()
	if err != nil {
		return record, approval, fi.ErrApprovalStale
	}
	site, source, err := conn.measuredSites(ctx, policy, originHost, runtime.Pins)
	if err != nil {
		return record, approval, err
	}
	record, err = conn.record(ctx, policy, site, originHost, approved, in)
	if err != nil {
		return record, approval, err
	}
	binding := &record.Binding
	ports.Startup = reader.authority
	ports.Binding = fi.FixedBinding{Owner: binding.DestinationService, Journal: binding.ControlService}
	now := reader.state.Clock.Now
	origin, err := source.Observer(now).Observe(ctx, originHost, now())
	if err != nil {
		return record, approval, fi.ErrApprovalStale
	}
	_, obs, err := conn.observe(ctx)
	if err != nil {
		return record, approval, err
	}
	inv := fleet.Inventory{
		Hosts:   []fleet.Authority{originHost, conn.worker, {Name: conn.provider.Class.Launcher}},
		Classes: []fleet.Class{conn.provider.Bounds()},
		Known:   policy.Catalog,
		Policy:  runtime.Pins.Policy,
		Routes: []fleet.Reach{
			{Origin: binding.Origin, Destination: conn.worker.Machine, Route: binding.Route},
		},
		OutputCap: site.Local.Limits.Outputs,
		Facts:     fleet.Facts{Origin: origin, Providers: []fleet.Provider{obs.Provider}},
	}
	candidate := fleet.Candidate{
		RequestID:   fence.RequestId,
		Origin:      binding.Origin,
		Destination: conn.worker.Machine,
		Route:       in.Route,
		Profile:     work.Profile,
		Inventory:   inv,
		DeviceIDs:   in.Grant.Lease.GetLease().GetDeviceIds(),
	}
	approval = fi.SpotApproval{
		Work:      work,
		Policy:    policy.PolicyDeployment,
		Ports:     ports,
		Local:     site.Local,
		Candidate: candidate,
	}
	return record, approval, nil
}

func (conn *spotConnection) deployment(
	ctx context.Context,
	worker fleet.Authority,
) (ft.SpotBinding, fleet.Authority, error) {
	if !fleetinventory.SameBinding(conn.worker, worker) {
		return ft.SpotBinding{}, fleet.Authority{}, fi.ErrApprovalPeer
	}
	record, approval, err := conn.evidence(ctx)
	if err != nil {
		return ft.SpotBinding{}, fleet.Authority{}, err
	}
	conn.mu.Lock()
	defer conn.mu.Unlock()
	if conn.serve == nil {
		return ft.SpotBinding{}, fleet.Authority{}, fi.ErrApprovalAbsent
	}
	if conn.signer != nil && proto.Equal(conn.signer.Binding().Fence, record.Binding.Fence) {
		return conn.signer.Binding(), record.Origin, nil
	}
	signer, err := fi.NewSpotJournal(ctx, record, approval)
	if err != nil {
		return ft.SpotBinding{}, fleet.Authority{}, fmt.Errorf("controller journal: %w", err)
	}
	conn.signer, conn.candidate = signer, approval.Candidate
	return signer.Binding(), record.Origin, nil
}

func (conn *spotConnection) approval(
	ctx context.Context,
	binding ft.SpotBinding,
) (fi.SpotRecord, fi.SpotApproval, error) {
	record, approval, err := conn.evidence(ctx)
	conn.mu.Lock()
	defer conn.mu.Unlock()
	if err != nil || conn.signer == nil || conn.signer.Binding().SessionID() != binding.SessionID() ||
		record.Binding.HostKey != binding.HostKey || record.Binding.Host != binding.Host ||
		!proto.Equal(record.Binding.Origin, binding.Origin) ||
		!proto.Equal(
			binding.Fence,
			record.Binding.Fence,
		) || record.Binding.Route != binding.Route || record.Binding.ControlService != binding.ControlService ||
		!fleetinventory.SameBinding(
			record.Binding.Controller,
			binding.Controller,
		) || record.Binding.DestinationService != binding.DestinationService {
		return fi.SpotRecord{}, fi.SpotApproval{}, fi.ErrApprovalStale
	}
	// The commitment includes the original sample. Independently recheck
	// current ownership and the live grant above before reproducing it.
	approval.Candidate = conn.candidate
	record.Binding = binding.Snapshot()
	return record, approval, nil
}

func (conn *spotConnection) proof(ctx context.Context, binding ft.SpotBinding) ft.SpotProof {
	return ft.SpotProof{Revoked: ctx.Done(), Current: func() (ft.SpotBinding, bool) {
		record, approval, err := conn.approval(ctx, binding)
		if err != nil {
			return ft.SpotBinding{}, false
		}
		_, err = record.Authorize(ctx, approval)
		return binding.Snapshot(), err == nil && ctx.Err() == nil
	}}
}

func (conn *spotConnection) authenticate(ctx context.Context, process *os.Process) (ft.SpotProof, error) {
	binding, ok := ft.OriginSession(ctx)
	if !ok || process != nil {
		return ft.SpotProof{}, fi.ErrApprovalPeer
	}
	return conn.proof(ctx, binding), nil
}

func (conn *spotConnection) journal(ctx context.Context, binding ft.SpotBinding) (ft.SpotSession, error) {
	proof := conn.proof(ctx, binding)
	if _, ok := proof.Current(); !ok {
		return ft.SpotSession{}, fi.ErrApprovalStale
	}
	conn.mu.Lock()
	signer, serve := conn.signer, conn.serve
	conn.mu.Unlock()
	if serve == nil || signer == nil || signer.Binding().SessionID() != binding.SessionID() {
		return ft.SpotSession{}, fi.ErrApprovalAbsent
	}
	client, server := net.Pipe()
	go func() {
		if err := serve(
			ctx,
			signer,
			ft.SpotSession{ReadWriteCloser: server, Proof: proof},
		); err != nil &&
			ctx.Err() == nil {
			slog.Default().WarnContext(ctx, "restricted spot journal read refused")
		}
	}()
	return ft.SpotSession{ReadWriteCloser: client, Proof: proof}, nil
}

func (conn *spotConnection) selectProfiles(
	projects []verifiedProject,
	login string,
	local fi.LocalPolicy,
) ([]fleet.Profile, *ft.OriginSSH) {
	class := conn.provider.Class
	conn.origins = make(map[string]*ft.OriginSSH)
	conn.authorities = make(map[string]fleet.Authority)
	var profiles []fleet.Profile
	var first *ft.OriginSSH
	for _, project := range projects {
		origin := project.project.Origin
		if !slices.Contains(class.Reach, origin.Name) || !origin.OriginPC || origin.Controller {
			continue
		}
		for _, profile := range project.profiles {
			if !slices.ContainsFunc(profile.Routes, func(r fleet.Route) bool { return r.Class == class.Name }) ||
				profile.Toolchain.Entry != local.Tool.Entry || profile.Toolchain.LockSHA256 != local.Tool.LockSHA256 || profile.Toolchain.Cache != fleet.CacheAttempt {
				continue
			}
			profiles = append(profiles, profile)
			if conn.origins[origin.Name] == nil {
				conn.origins[origin.Name] = conn.originSSH(origin, login)
				conn.authorities[origin.Name] = origin
			}
			if first == nil {
				first = conn.origins[origin.Name]
			}
		}
	}
	return profiles, first
}

func (conn *spotConnection) measuredSites(
	ctx context.Context,
	policy servicePolicy,
	originHost fleet.Authority,
	pins fleet.ExecutionPins,
) (deployedSite, fleetinventory.Endpoint, error) {
	var site deployedSite
	var source fleetinventory.Endpoint
	for _, item := range policy.Sites {
		if fleetinventory.SameBinding(item.Endpoint.Host, conn.worker) {
			site = item
		}
		if fleetinventory.SameBinding(item.Endpoint.Host, originHost) {
			source = item.Endpoint
		}
	}
	if !site.Measurement.Eligible || !sameExecutionPins(site.Measurement.Pins, pins) ||
		conn.readers.channel(ctx, &source) != nil {
		return site, source, fi.ErrApprovalStale
	}
	return site, source, nil
}

func (conn *spotConnection) record(
	ctx context.Context,
	policy servicePolicy,
	site deployedSite,
	originHost fleet.Authority,
	approved approvedOccurrence,
	in ft.Intent,
) (fi.SpotRecord, error) {
	policy.Paths = slices.DeleteFunc(
		policy.Paths,
		func(path fleetinventory.Path) bool { return path.Reach.Route != in.Route },
	)
	record, err := conn.readers.coldPath(policy, site, originHost, approved)
	if err != nil {
		return record, err
	}
	record.Launch, err = conn.pin(ctx, conn.target, conn.target.Region)
	if err != nil {
		return record, err
	}
	binding := &record.Binding
	binding.HostKey = record.Launch.Key
	binding.Fence = proto.CloneOf(in.Plan.Fence)
	if _, err = conn.readers.spotSite(ctx, *binding); err != nil {
		return record, err
	}
	return record, nil
}

func (conn *spotConnection) matchesAttempt(in ft.Intent, work fi.Work) bool {
	fence := in.Plan.Fence
	return fence != nil && !in.CancelRequested && !work.Preparing && work.ClosureSHA256 != "" &&
		work.Request != nil && proto.Equal(work.Request, in.Grant.Request) && proto.Equal(fence.Machine, conn.worker.Machine)
}
