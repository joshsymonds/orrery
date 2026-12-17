package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

// InstalledServices holds service readers for the lifetime of one daemon.
// The provider and SSH custody must be available together.
type InstalledServices struct {
	clients       *productionReaders
	connection    *spotConnection
	proofApproval func(context.Context, *fv.FleetRequest) (approvedOccurrence, error)
	deployments   map[string]fleetinstall.DeploymentPorts
	spotExchange  fleetinstall.ExportStream
	// current resolves the newest published snapshot when the service was
	// configured from a live handle. Nil means the service reads only its own fields.
	current       func() ControllerServices
	Work          ReleasePolicy
	Fixed         map[string]FixedService
	Runtime       fleetinstall.RuntimeReader
	Records       InstallationRecords
	Build         fleetinstall.ExportServices
	Evaluate      func(context.Context, fleetinstall.FixedBinding) (fleetinstall.IsolatedBuild, error)
	Keeper        *fleetctl.Keeper
	Provider      fleetinstall.Provider
	Spot          func(context.Context, fleet.Authority) (*fleetinstall.SpotRoute, error)
	SSHExecutable string
	PrivateRoot   string
	Proof         *enginehost.ProofInstallation
	// reviewed is the composition's late-bound reviewed authority. Nil refuses reviewed work.
	reviewed *reviewedSource
}

func (s InstalledServices) verify(ctx context.Context, commit string) (fleetinstall.Runtime, error) {
	s = s.generation()
	installed, err := s.Runtime.Verify(ctx, commit)
	if err != nil {
		return fleetinstall.Runtime{}, fmt.Errorf("verify deployed release: %w", err)
	}
	d, current, err := s.deployment(ctx)
	if err != nil || current != commit {
		return fleetinstall.Runtime{}, errors.New("deployment changed during runtime verification")
	}
	installed.Pins.Policy, installed.Pins.Capabilities, err = d.Pins()
	if err != nil {
		return fleetinstall.Runtime{}, fmt.Errorf("measure installed policy: %w", err)
	}
	return installed, nil
}

func (s InstalledServices) spotInputs() capacityInputs {
	inputs := productionFleetInputs(&fleetInstallation{capacity: capacityInputs{provider: &s.Provider}})
	if inputs.unavailable == "" && (s.Spot == nil || s.connection == nil && !filepath.IsAbs(s.SSHExecutable)) {
		inputs.unavailable = "authenticated launcher SSH custody unavailable"
	}
	return inputs
}

func (s InstalledServices) pin(
	ctx context.Context,
	host string,
	worker fleet.Authority,
) (fleettransport.SSHKey, error) {
	class := s.Provider.Class
	if s.Spot == nil || worker.LaunchedClass != class.Name ||
		host != strings.ReplaceAll(class.Address, "{name}", worker.Name) {
		return fleettransport.SSHKey{}, fleet.ErrCapacityUnavailable
	}
	route, err := s.Spot(ctx, worker)
	if err != nil || route == nil {
		return fleettransport.SSHKey{}, fleet.ErrCapacityUnavailable
	}
	key, err := route.Pin(ctx, host, worker)
	if err != nil {
		return fleettransport.SSHKey{}, fmt.Errorf("verify protected spot route: %w", err)
	}
	return key, nil
}

func (s InstalledServices) pinnedRuntime(runtime fleetinstall.Runtime) fleetinstall.VerifyRuntime {
	return func(ctx context.Context, revision string) (fleetinstall.Runtime, error) {
		current, err := s.verify(ctx, revision)
		if err != nil || current.Helper != runtime.Helper || revision != runtime.Commit ||
			!proto.Equal(current.Pins.Helper, runtime.Pins.Helper) ||
			!proto.Equal(current.Pins.Runner, runtime.Pins.Runner) {
			return fleetinstall.Runtime{}, errors.New("installed runtime changed; reopen service")
		}
		return current, nil
	}
}

func (s InstalledServices) complete() bool {
	r := s.Records
	return s.Runtime.Release != nil && s.Work.Origin != nil && s.Work.Topology != nil && r.Agreements != nil &&
		r.Catalog != nil &&
		(r.Approval != nil || r.Occurrence != nil && r.Build != nil && r.VerifiedDigest != nil)
}

func (s InstalledServices) bindClients(cfg *enginehost.FleetCutoverConfig, verify fleetinstall.VerifyRuntime) {
	if s.clients != nil {
		cfg.Clients = s.clients.clientPorts(verify)
	}
}

// Configure builds passive factories. OpenFleetRuntime still owns recovery and publication.
func (s InstalledServices) Configure(ctx context.Context, cfg *enginehost.FleetCutoverConfig) error {
	// The newest snapshot must be complete too: a withdrawn runtime or origin
	// there fails closed here instead of panicking, and is never replaced by
	// the configured authority.
	if cfg == nil || cfg.Controller.Broker.Store == nil || fleetinstall.Missing(cfg.Controller.Broker.Clock) ||
		!s.complete() || !s.generation().complete() {
		return errors.New("missing private service or work authority")
	}
	if s.deployments == nil && (s.Evaluate == nil || s.Records.Approval != nil) {
		s.deployments = make(map[string]fleetinstall.DeploymentPorts)
	}
	s.Work.Store = cfg.Controller.Broker.Store
	s.Work.operation = s.Runtime.DeploymentOperation
	s.Work.Deployment = s.deployment
	s.Work.Job = s.job
	s.Work.Origin = s.origin
	s.Work.Topology = s.topology
	s.Work.Ceiling = s.ceiling
	s = s.bindPublish()
	s.Work.Intent = fleettransport.ManagedIntent(s.PrivateRoot)
	_, commit, err := s.deployment(ctx)
	if err != nil {
		return fmt.Errorf("read service deployment: %w", err)
	}
	runtime, err := s.verify(ctx, commit)
	if err != nil {
		return err
	}
	verify := s.pinnedRuntime(runtime)
	in, err := deriveInstallation(
		s.Work.Derive,
		verify,
		installedExports{s, verify},
		s.spotInputs(),
		cfg.Controller.Broker.Clock.Now,
	)
	if err != nil {
		return fmt.Errorf("derive fleet services: %w", err)
	}
	routes, ok := in.owner.(*fleetinstall.Routes)
	if !ok {
		return errors.New("missing checked fleet routes")
	}
	exec := s.executorConfig(runtime, routes, in.capacity.unavailable == "")
	// The provider reads the published measurement when it observes, not now.
	in.capacity.measure = s.premeasure
	cfg.Owner = routes
	s.bindClients(cfg, verify)
	// The reviewed source is late-bound: its callbacks ask the composer installed after startup. Work reads it per use and
	// refuses until it is installed, and the adapters keep ports that delegate once it is.
	cfg.Reviewed = s.reviewed.ports(in.origins)
	origin := s.verifiedReviewedOrigin(in.source)
	cfg.Factories = enginehost.FleetFactories{
		Provider:  in.capacity.Provider,
		Inventory: verifiedServiceInventory(s.Keeper, in.lookup, origin, in.source),
		Work: enginehost.FleetWorkFactoryReviewed(
			func() enginehost.ReviewedPorts { return s.reviewed.readyPorts(in.origins) }, in.origins, in.source,
		),
		Completion: enginehost.FleetCompletionFactory(),
		Transport:  enginehost.FleetTransportFactory(exec),
	}
	s.bindJournal(cfg)
	if s.Proof != nil {
		BindFleetProof(cfg, *s.Proof)
	}
	return nil
}

// executorConfig is the transport's executor over the installed runtime and routes. Its spot pin is set only when the
// spot capacity is available, and its work only when the proof services are installed.
func (s InstalledServices) executorConfig(
	runtime fleetinstall.Runtime, routes *fleetinstall.Routes, spotAvailable bool,
) fleettransport.ExecutorConfig {
	exec := fleettransport.ExecutorConfig{
		PrivateRoot:      s.PrivateRoot,
		Stage:            s.stageTools,
		HelperExecutable: runtime.Helper,
		SSHExecutable:    s.SSHExecutable,
		BootstrapBusy:    routes,
	}
	if spotAvailable {
		exec.SpotPin = s.pin
	}
	if s.Proof != nil {
		exec.Work = s.Proof.Work
	}
	return exec
}

// FixedService pairs the relay registration with measurements from that service.
type FixedService struct {
	Peer   hostrelay.FixedPeer
	Reader fleetinstall.ServiceReader
	// Route is the protected remote route retained at registration for a scoped registered worker. Nil for any other service.
	Route *ServiceRoute
}

// ServiceRoute is the remote route (address, SSH target, node and local) that installed policy gave a scoped registered worker.
type ServiceRoute struct {
	Address, SSHHost string
	Node, Local      bool
}

func (s InstalledServices) topology(ctx context.Context, id string) ([]fleetinventory.Path, []PolicyEndpoint, error) {
	s = s.generation()
	paths, sites, err := s.Work.Topology(ctx, id)
	if err != nil {
		return nil, nil, fmt.Errorf("read service topology: %w", err)
	}
	for i := range sites {
		site := &sites[i]
		host := site.Route.Endpoint.Host
		if !host.Worker || host.LaunchedClass != "" {
			continue
		}
		service, ok := s.fixed()[host.Name]
		if !ok || service.bind(ctx, site) != nil {
			return nil, nil, errors.New("fixed service authentication or measurement changed")
		}
	}
	return paths, sites, nil
}

func (s FixedService) current(ctx context.Context, site *PolicyEndpoint) error {
	expected := s.Peer.Binding
	ep := site.Route.Endpoint
	if s.Peer.Current == nil || !expected.Valid() || !fleetinventory.SameBinding(expected.Worker, ep.Host) ||
		s.Reader.Controller != expected.Controller.Name || s.Reader.Runtime == nil || fleetinstall.Missing(ep.Channel) {
		return fleet.ErrStaleRuling
	}
	current, err := s.Peer.Current(ctx)
	if err != nil || !expected.Matches(current) {
		return fleet.ErrStaleRuling
	}
	pins, err := s.Reader.Runtime(ctx)
	if err != nil || !sameExecutionPins(pins, site.Route.Pins) {
		return fleet.ErrStaleRuling
	}
	return nil
}

func (s FixedService) bind(ctx context.Context, site *PolicyEndpoint) error {
	if err := s.current(ctx, site); err != nil {
		return err
	}
	expected := s.Peer.Binding
	ep := site.Route.Endpoint
	measured, owner, err := s.Reader.Endpoint(ctx, ep.Host.Name)
	if err != nil || owner != expected.Owner || !fleetinventory.SameBinding(measured.Host, ep.Host) ||
		measured.Node != ep.Node || !proto.Equal(measured.Helper, site.Route.Pins.Helper) {
		return fleet.ErrStaleRuling
	}
	if err := s.locate(&measured, ep); err != nil {
		return err
	}
	tools, err := approvedTools(ep.Tools, measured.Tools)
	if err != nil {
		return err
	}
	measured.Tools = tools
	peer, ok := ep.Channel.Peer()
	if !ok || !fleetinventory.SameBinding(peer, measured.Host) {
		return fleet.ErrStaleRuling
	}
	measured.Channel = ep.Channel
	site.Local.Devices = measured.Policy.Devices
	site.Route.Endpoint = measured
	site.Route.Expected = expected.Owner
	site.Route.Authenticate = func() (fleetinstall.ServiceIdentity, bool) {
		live, ok := s.Reader.Authenticate()
		return live.ServiceIdentity, ok && live.Name == ep.Host.Name && live.ServiceIdentity == expected.Owner
	}
	return nil
}

// locate reconciles the measured endpoint with the site's route. A service without a retained route must measure exactly the
// route it was given. A scoped registered worker is measured by its local FixedEquipment reading, so its endpoint takes the
// remote route only when the site carries the route retained at registration and the reading is that worker's own local
// equipment. A reading that names any other address, or a site that drifts to a local route, refuses.
func (s FixedService) locate(measured *fleetinventory.Endpoint, ep fleetinventory.Endpoint) error {
	if s.Route == nil {
		if measured.Address != ep.Address || measured.SSHHost != ep.SSHHost || measured.Local != ep.Local {
			return fleet.ErrStaleRuling
		}
		return nil
	}
	if !s.Route.matches(ep) || !measured.Local || measured.SSHHost != "" || measured.Address != ep.Host.Name {
		return fleet.ErrStaleRuling
	}
	measured.Address, measured.SSHHost, measured.Local = ep.Address, ep.SSHHost, ep.Local
	return nil
}

// approvedTools carries the chains that addToolchain approved on the site's tools onto the measured tools. A site pin
// with a chain is approved, and it reaches the live tool only where the live tool has the same name and digest. An
// approved pin with a blank name or a digest that is not SHA-256 hex, or one that the live reading lacks or reads at
// another digest, refuses. A tool with several distinct approved chains is measured once per chain, so each reaches it.
// A live pin's own chain is never kept: a chain comes only from the approval, so the measured tools carry no chain the
// site did not approve.
func approvedTools(site, live []fleetinventory.ToolPin) ([]fleetinventory.ToolPin, error) {
	for _, approved := range site {
		if approved.Chain == (fleet.Toolchain{}) {
			continue
		}
		if approved.Name == "" || !approvedDigest(approved.SHA256) {
			return nil, fleet.ErrStaleRuling
		}
		if !slices.ContainsFunc(live, func(pin fleetinventory.ToolPin) bool {
			return pin.Name == approved.Name && pin.SHA256 == approved.SHA256
		}) {
			return nil, fleet.ErrStaleRuling
		}
	}
	tools := make([]fleetinventory.ToolPin, 0, len(live))
	for _, pin := range live {
		pin.Chain = fleet.Toolchain{}
		chains := approvedChains(site, pin)
		if len(chains) == 0 {
			tools = append(tools, pin)
			continue
		}
		for _, chain := range chains {
			measured := pin
			measured.Chain = chain
			tools = append(tools, measured)
		}
	}
	return tools, nil
}

// approvedChains returns the distinct chains the site approved for the live tool's name and digest, in site order.
func approvedChains(site []fleetinventory.ToolPin, live fleetinventory.ToolPin) []fleet.Toolchain {
	var chains []fleet.Toolchain
	for _, approved := range site {
		if approved.Chain == (fleet.Toolchain{}) || approved.Name != live.Name || approved.SHA256 != live.SHA256 {
			continue
		}
		if !slices.Contains(chains, approved.Chain) {
			chains = append(chains, approved.Chain)
		}
	}
	return chains
}

// approvedDigest reports whether text is a SHA-256 digest in hex, the form a probe reports a tool's digest in.
func approvedDigest(text string) bool {
	digest, err := hex.DecodeString(text)
	return err == nil && len(digest) == sha256.Size
}

// matches reports whether the site's endpoint is exactly the route retained at registration, and that route is remote.
func (r *ServiceRoute) matches(ep fleetinventory.Endpoint) bool {
	return r != nil && !ep.Local && ep.SSHHost != "" && r.Address == ep.Address && r.SSHHost == ep.SSHHost &&
		r.Node == ep.Node && r.Local == ep.Local
}

func sameExecutionPins(a, b fleet.ExecutionPins) bool {
	return proto.Equal(a.Helper, b.Helper) && proto.Equal(a.Runner, b.Runner) && proto.Equal(a.Policy, b.Policy) &&
		proto.Equal(a.Capabilities, b.Capabilities)
}

// Occurrence retains only the private parts of authorized work absent from
// FleetRequest. Limits grants paths independently of the builder.
type Occurrence = fleetinstall.Occurrence

// InstallationRecords are read under service custody. Agreements and the
// capability catalog are independent of the selected repository.
type InstallationRecords struct {
	Approval       func(context.Context, *fv.FleetRequest) (approvedOccurrence, error)
	Agreements     func(context.Context, string) ([]fleetinstall.Project, error)
	Catalog        func(context.Context, string) (fleet.Catalog, error)
	Occurrence     func(context.Context, *fv.FleetRequest) (Occurrence, error)
	Build          func(context.Context, *fv.FleetRequest, fleetinstall.Runtime) (fleetinstall.BuildEvidence, error)
	VerifiedDigest func(context.Context, *fv.FleetRequest, fleetinstall.Runtime) (string, error)
}

func (s InstalledServices) deployment(ctx context.Context) (fleetinstall.PolicyDeployment, string, error) {
	s = s.generation()
	var deployment fleetinstall.PolicyDeployment
	release, err := s.Runtime.Release(ctx)
	if err != nil || release.Commit == "" {
		return deployment, "", errors.New("missing deployed release")
	}
	deployment.Projects, err = s.Records.Agreements(ctx, release.Commit)
	if err != nil {
		return deployment, "", fmt.Errorf("read authorized projects: %w", err)
	}
	deployment.Catalog, err = s.Records.Catalog(ctx, release.Commit)
	if err != nil {
		return deployment, "", fmt.Errorf("read installed capabilities: %w", err)
	}
	return deployment, release.Commit, nil
}

func (r InstallationRecords) evidence(
	ctx context.Context,
	req *fv.FleetRequest,
	runtime fleetinstall.Runtime,
	binding fleet.Binding,
) (fleetinstall.BuildEvidence, error) {
	evidence, err := r.Build(ctx, proto.CloneOf(req), runtime)
	if err != nil {
		return evidence, fmt.Errorf("read eligible build: %w", err)
	}
	digest, err := r.VerifiedDigest(ctx, proto.CloneOf(req), runtime)
	if err != nil {
		return evidence, fmt.Errorf("read independent build receipt: %w", err)
	}
	if err = evidence.Verify(req, runtime, binding, digest); err != nil {
		return evidence, fmt.Errorf("verify build receipt: %w", err)
	}
	return evidence, nil
}

func (s InstalledServices) job(ctx context.Context, id string) (fleetinstall.Job, error) {
	s = s.generation()
	history, err := s.Work.Store.ReadFleetHistory(ctx, id)
	if errors.Is(err, sql.ErrNoRows) && s.proofApproval != nil {
		if prepared := enginehost.ProofInventoryRequest(ctx, id); prepared != nil {
			s.Records.Approval = s.proofApproval
			return s.resolveJob(ctx, prepared, history)
		}
	}
	if err != nil || id == "" || history.Request.GetRequestId() != id {
		return fleetinstall.Job{}, fleet.ErrStaleRuling
	}
	return s.resolveJob(ctx, history.Request, history)
}

func (s InstalledServices) resolveJob(
	ctx context.Context,
	req *fv.FleetRequest,
	history fleet.History,
) (fleetinstall.Job, error) {
	var job fleetinstall.Job
	var err error
	if len(req.Keys) == 0 || req.Pins == nil {
		return job, fleet.ErrStaleRuling
	}
	var approved approvedOccurrence
	if s.Records.Approval != nil {
		approved, err = s.Records.Approval(ctx, proto.CloneOf(req))
	} else {
		approved.Occurrence, err = s.Records.Occurrence(ctx, proto.CloneOf(req))
	}
	occurrence := approved.Occurrence
	if err != nil {
		return job, fmt.Errorf("read authorized occurrence: %w", err)
	}
	reader := releaseReader{ReleasePolicy: s.Work, runtime: s.verify}
	origin, err := reader.read(ctx, occurrence.Checkout.Host, req.Keys[0].GetRepository())
	if err != nil {
		return job, err
	}
	job = occurrenceJob(req, occurrence, origin)
	binding := job.Binding
	work, err := origin.deployment.Resolve(ctx, origin.Authority, job, origin.git, req)
	if err != nil {
		return fleetinstall.Job{}, fmt.Errorf("verify occurrence: %w", err)
	}
	if s.Records.Approval != nil {
		source, readErr := enginehost.FleetOccurrenceSource(ctx, origin.Host, binding, work.Profile)
		if readErr != nil {
			return fleetinstall.Job{}, fmt.Errorf("reopen approved source: %w", readErr)
		}
		source.Gate = job.Source.Gate
		job.Source = source
		work.Source = source
	}
	if work.Rule.Profile == "" {
		return job, nil
	}
	if s.deployments != nil {
		return s.readTools(ctx, work, origin, approved, history)
	}
	return s.legacyJob(ctx, work, origin, occurrence.Limits)
}

func (s InstalledServices) legacyJob(
	ctx context.Context,
	work fleetinstall.Work,
	origin releasedOrigin,
	limits fleetinstall.Limits,
) (fleetinstall.Job, error) {
	job, req, binding := work.Job, work.Request, work.Binding
	evidence, err := s.Records.evidence(ctx, req, origin.runtime, binding)
	if err != nil {
		return fleetinstall.Job{}, err
	}
	if !s.currentBuilder(ctx, evidence.Builder) {
		return fleetinstall.Job{}, fleet.ErrStaleRuling
	}
	job.BuildDigest, err = evidence.Digest(req, origin.runtime, binding)
	if err != nil {
		return fleetinstall.Job{}, fmt.Errorf("bind verified evidence: %w", err)
	}
	job.ClosureSHA256 = evidence.ClosureSHA256
	job.Scope, err = work.ScopeFor(ctx, origin.git, limits, evidence.Members)
	if err != nil {
		return fleetinstall.Job{}, fmt.Errorf("pin work scope: %w", err)
	}
	return job, nil
}

type installedExports struct {
	service InstalledServices
	verify  fleetinstall.VerifyRuntime
}

func (e installedExports) open(ctx context.Context, binding fleet.Binding) (*fleetinstall.Exporter, error) {
	service := e.service.generation()
	if service.deployments != nil {
		return nil, errTools
	}
	reader := releaseReader{ReleasePolicy: service.Work, runtime: e.verify}
	origin, work, err := reader.work(ctx, binding.RequestID)
	if err != nil || !sameInstalledBinding(work.Binding, binding) {
		return nil, fleet.ErrStaleRuling
	}
	ports := service.Build
	ports.Runtime = e.verify
	ports.Work = fleet.LocalBinder{Resolver: origin.git}
	ports.Snapshots = origin.git
	evidence, err := service.Records.evidence(ctx, work.Request, origin.runtime, binding)
	if err != nil {
		return nil, err
	}
	if err = evidence.Verify(work.Request, origin.runtime, binding, work.BuildDigest); err != nil {
		return nil, fmt.Errorf("changed build evidence: %w", err)
	}
	ports.Inputs = func(ctx context.Context, req *fv.FleetRequest, r fleetinstall.Runtime) (fleetinstall.BuildInputs, error) {
		if !proto.Equal(req, work.Request) || evidence.Verify(req, r, binding, work.BuildDigest) != nil ||
			!service.currentBuilder(ctx, evidence.Builder) {
			return fleetinstall.BuildInputs{}, fleet.ErrStaleRuling
		}
		return evidence.Inputs, nil
	}
	if service.Evaluate == nil || !service.currentBuilder(ctx, evidence.Builder) {
		return nil, errors.New("missing authenticated build service")
	}
	evaluate, err := service.Evaluate(ctx, evidence.Builder)
	if err != nil {
		return nil, fmt.Errorf("bind eligible evaluator: %w", err)
	}
	exporter, err := evaluate.Exports(ports)
	if err != nil {
		return nil, fmt.Errorf("open isolated exporter: %w", err)
	}
	return exporter, nil
}

func (e installedExports) Prepare(
	ctx context.Context,
	binding fleet.Binding,
	release fleetinstall.Runtime,
	policy fleettransport.Policy,
) (fleetinstall.LockedExport, error) {
	exporter, err := e.open(ctx, binding)
	if err != nil {
		return fleetinstall.LockedExport{}, err
	}
	result, err := exporter.Prepare(ctx, binding, release, policy)
	if err != nil {
		return fleetinstall.LockedExport{}, fmt.Errorf("prepare locked export: %w", err)
	}
	return result, nil
}

func (e installedExports) Deliver(
	ctx context.Context,
	execution fleettransport.Execution,
	access fleettransport.Access,
	prepared fleetinstall.LockedExport,
) (fleettransport.ToolConfig, error) {
	exporter, err := e.open(ctx, execution.Binding)
	if err != nil {
		return fleettransport.ToolConfig{}, err
	}
	result, err := exporter.Deliver(ctx, execution, access, prepared)
	if err != nil {
		return fleettransport.ToolConfig{}, fmt.Errorf("deliver locked export: %w", err)
	}
	return result, nil
}

func (s InstalledServices) currentBuilder(ctx context.Context, expected fleetinstall.FixedBinding) bool {
	fixed, ok := s.fixed()[expected.Worker.Name]
	if !ok || !expected.Matches(fixed.Peer.Binding) || fixed.Peer.Current == nil {
		return false
	}
	current, err := fixed.Peer.Current(ctx)
	return err == nil && expected.Matches(current)
}

func (s InstalledServices) bindJournal(cfg *enginehost.FleetCutoverConfig) {
	if s.connection != nil {
		transport := cfg.Factories.Transport
		cfg.Factories.Transport = func(call context.Context, adapters enginehost.FleetAdapters, end grants.FleetCompletion) (enginehost.FleetTransport, error) {
			t, err := transport(call, adapters, end)
			if err == nil {
				s.connection.bind(enginehost.SpotOwnerReads(t))
			}
			return t, err
		}
	}
}
