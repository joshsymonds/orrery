package main

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// ReleasePolicy reads protected deployment and occurrence state. Origin
// returns the authenticated host connection together with its measured identity.
// Topology is passive and must return privately owned data on each read.
type ReleasePolicy struct {
	jobs       *occurrenceStore
	operation  func(context.Context, string, fleetinstall.Project) (store.EpicReleaseStep, error)
	Publish    enginehost.FleetPublisher
	Store      *store.Store
	Deployment func(context.Context) (fleetinstall.PolicyDeployment, string, error)
	Origin     func(context.Context, string) (fleet.Authority, hostexec.Host, error)
	Job        func(context.Context, string) (fleetinstall.Job, error)
	Topology   func(context.Context, string) ([]fleetinventory.Path, []PolicyEndpoint, error)
	Intent     func(context.Context, *wire.Fence) (fleettransport.Intent, error)
	// Ceiling reads the transfer rules the verified installed release at commit grants. It is the only source of reviewed
	// authority for a project-source origin. Nil grants none.
	Ceiling func(context.Context, string) ([]fleetinstall.TransferRule, error)
}

// PolicyEndpoint keeps connection authentication and site limits private.
type PolicyEndpoint struct {
	Route fleetinstall.RouteBinding
	Local fleetinstall.LocalPolicy
}

type releaseReader struct {
	ReleasePolicy
	runtime fleetinstall.VerifyRuntime
	exports fleetinstall.Exports
}

type releasedOrigin struct {
	enginehost.FleetOrigin
	deployment fleetinstall.PolicyDeployment
	runtime    fleetinstall.Runtime
	git        fleet.LocalResolver
}

func (r releaseReader) read(ctx context.Context, name, repo string) (releasedOrigin, error) {
	deployment, commit, err := r.Deployment(ctx)
	if err != nil || commit == "" {
		return releasedOrigin{}, errors.New("missing deployment provenance")
	}
	authority, host, err := r.Origin(ctx, name)
	if err != nil || authority.Name != name || fleetinstall.Missing(host) {
		return releasedOrigin{}, errors.New("unauthenticated origin")
	}
	project, err := deployment.Project(authority, repo)
	if err != nil {
		return releasedOrigin{}, fmt.Errorf("resolve release project: %w", err)
	}
	if project.Release.Commit != "" {
		if err := r.Store.VerifyFleetRelease(ctx, project.Release); err != nil {
			return releasedOrigin{}, fmt.Errorf("verify installation: %w", err)
		}
	}
	runtime, policy, catalog, err := r.installedPins(ctx, deployment, commit)
	if err != nil {
		return releasedOrigin{}, err
	}
	origin := authorizedOrigin(authority, project, policy, catalog, runtime.Pins.Runner)
	if err := populateReviewed(ctx, project, commit, r.Ceiling, &origin); err != nil {
		return releasedOrigin{}, err
	}
	// Resolve verifies the running generation, complete stored step and
	// release wrapper before consulting this additional privilege.
	if r.operation != nil {
		origin.Privileged = func(step store.EpicReleaseStep) bool {
			approved, readErr := r.operation(ctx, commit, project)
			return readErr == nil && reflect.DeepEqual(approved, step) && r.shipped(ctx, project, commit)
		}
	}
	origin.Host = host
	origin.Publish = r.Publish
	return releasedOrigin{origin, deployment, runtime, fleet.OnOrigin(host)}, nil
}

// installedPins returns the runtime of the deployment's commit, with the policy
// and capability catalog the deployment pins, when both are the runtime's own.
func (r releaseReader) installedPins(
	ctx context.Context,
	deployment fleetinstall.PolicyDeployment,
	commit string,
) (fleetinstall.Runtime, *fleetv1.FleetComponent, *fleetv1.FleetComponent, error) {
	runtime, err := r.runtime(ctx, commit)
	if err != nil || runtime.Commit != commit || runtime.Pins.Runner == nil {
		return fleetinstall.Runtime{}, nil, nil, errors.New("changed installation runtime")
	}
	policy, catalog, err := deployment.Pins()
	if err != nil || !proto.Equal(policy, runtime.Pins.Policy) || !proto.Equal(catalog, runtime.Pins.Capabilities) {
		return fleetinstall.Runtime{}, nil, nil, errors.New("changed policy or capability catalog")
	}
	return runtime, policy, catalog, nil
}

// The executable identifies the release. Only the authenticated location
// that shipped it may use its deployment operation.
func (r releaseReader) shipped(ctx context.Context, project fleetinstall.Project, commit string) bool {
	agreements, _, err := r.Store.FleetAgreements(ctx)
	if err != nil {
		return false
	}
	for _, agreement := range agreements {
		if agreement.Host != project.Origin.Name || agreement.Repository != project.Repository {
			continue
		}
		for _, pin := range agreement.Shipments {
			if pin.Commit == commit && pin.Repository == project.Repository &&
				r.Store.VerifyFleetRelease(ctx, pin) == nil {
				return true
			}
		}
	}
	return false
}

// populateReviewed maps the reviewed roles of origin. An installed project maps the rules its verified release carries. Any
// other project maps only what the verified installed release grants, and an origin without that authority keeps a nil
// mapping.
func populateReviewed(
	ctx context.Context,
	project fleetinstall.Project,
	commit string,
	ceiling func(context.Context, string) ([]fleetinstall.TransferRule, error),
	origin *enginehost.FleetOrigin,
) error {
	if project.Release.Commit == "" {
		// A project-source origin takes reviewed roles only from the verified installed release, never its own rules.
		return reviewedRelease(ctx, project, commit, ceiling, origin)
	}
	// Reviewed roles exist only in the release verified above, never in an unverified project's rules.
	outputs, err := reviewedOutputs(project.Rules)
	if err != nil {
		return err
	}
	origin.ReviewedOutputs = outputs
	return nil
}

// reviewedOutputs maps each profile whose release rule declares reviewed roles to its approved outputs. The mapping is
// keyed by profile alone, so two rules for one profile must agree exactly or the origin is refused. A rule whose transfer
// names another profile, argv or report is refused as well, rather than mapped under its own profile.
func reviewedOutputs(rules []fleetinstall.Rule) (map[string][]fleettransport.ReviewedOutput, error) {
	outputs := make(map[string][]fleettransport.ReviewedOutput)
	for _, rule := range rules {
		if rule.Transfer == nil || rule.Transfer.Reviewed == nil {
			continue
		}
		if !transferAgrees(rule) {
			return nil, fmt.Errorf("reviewed transfer of %s disagrees with its rule", rule.Profile)
		}
		approved, err := rule.Transfer.ReviewedOutputs()
		if err != nil {
			return nil, fmt.Errorf("reviewed outputs of %s: %w", rule.Profile, err)
		}
		if prior, ok := outputs[rule.Profile]; ok && !reflect.DeepEqual(prior, approved) {
			return nil, fmt.Errorf("ambiguous reviewed outputs of %s", rule.Profile)
		}
		outputs[rule.Profile] = approved
	}
	return outputs, nil
}

func authorizedOrigin(
	authority fleet.Authority,
	project fleetinstall.Project,
	policy, catalog, runner *fleetv1.FleetComponent,
) enginehost.FleetOrigin {
	origin := enginehost.FleetOrigin{
		Authority:       authority,
		CommonDir:       project.CommonDir,
		InstalledCommit: project.Release.Commit,
		RequiredSource:  project.Source,
		Policy:          policy,
		Capabilities:    catalog,
		Runner:          runner,
		Reports:         make(map[string]string),
	}
	for _, rule := range project.Rules {
		origin.Reports[rule.Profile] = rule.Report
	}
	origin.Required = func(argv []string) string {
		rule, selectErr := project.Select(argv)
		if selectErr != nil {
			return ""
		}
		return rule.Profile
	}
	origin.Authorize = func(req *fleetv1.FleetRequest) error {
		rule, selectErr := project.Select(req.Argv)
		if selectErr != nil || req.Pins.Profile != rule.Profile || req.Pins.Source != project.Source ||
			req.Pins.Declaration.GetSha256() != project.DeclarationSHA256 {
			return errors.New("unauthorized vector or declaration")
		}
		return nil
	}
	return origin
}

func (r releaseReader) work(ctx context.Context, id string) (releasedOrigin, fleetinstall.Work, error) {
	job, err := r.Job(ctx, id)
	binding := job.Binding
	if err != nil {
		return releasedOrigin{}, fleetinstall.Work{}, fmt.Errorf("read work authority: %w", err)
	}
	if id == "" || binding.RequestID != id {
		return releasedOrigin{}, fleetinstall.Work{}, errors.New("missing authorized work")
	}
	originData, err := r.read(ctx, binding.Checkout.Host, binding.Selection.Repository)
	if err != nil {
		return releasedOrigin{}, fleetinstall.Work{}, err
	}
	request, err := inventoryRequest(ctx, r.Store, id)
	if err != nil || !proto.Equal(originData.Runner, binding.Runner) {
		return releasedOrigin{}, fleetinstall.Work{}, errors.New("missing request or changed runner")
	}
	if binding.Selection.RequiredProfile == "" {
		job.Binding.Selection.RequiredProfile = originData.Required(binding.Argv)
	}
	work, err := originData.deployment.Resolve(ctx, originData.Authority, job, originData.git, request)
	if err != nil {
		return releasedOrigin{}, fleetinstall.Work{}, fmt.Errorf("resolve authorized work: %w", err)
	}
	return originData, work, nil
}

func (r releaseReader) inventory(
	ctx context.Context,
	id string,
) (fleetinventory.Installation, []PolicyEndpoint, error) {
	originData, work, err := r.work(ctx, id)
	if err != nil {
		return fleetinventory.Installation{}, nil, err
	}
	paths, sites, err := r.Topology(ctx, id)
	if err != nil {
		return fleetinventory.Installation{}, nil, errors.New("missing protected topology")
	}
	if work.PreparationRoute.Name != "" && (work.Production == nil || work.Preparing) {
		paths = slices.DeleteFunc(paths, func(path fleetinventory.Path) bool {
			return path.Reach.Route != work.PreparationRoute
		})
	}
	in := fleetinventory.Installation{Request: work.Request, Resolution: work.Resolution, Pins: originData.runtime.Pins,
		Catalog: originData.deployment.Catalog, Outputs: work.Profile.Outputs, Paths: paths}
	if work.Rule.Profile == "" {
		in.OriginProfile = work.Profile
	}
	for i := range sites {
		site := &sites[i]
		ep := &site.Route.Endpoint
		if !sameExecutionPins(site.Route.Pins, in.Pins) {
			return fleetinventory.Installation{}, nil, errors.New("changed endpoint pins")
		}
		if eligiblePolicyEndpoint(ep.Host, paths, work) {
			if err := r.authorizeEndpoint(ctx, originData, work, site); err != nil {
				return fleetinventory.Installation{}, nil, err
			}
		}
		in.Endpoints = append(in.Endpoints, *ep)
	}
	return in, sites, nil
}

func (r releaseReader) authorizeEndpoint(
	ctx context.Context,
	origin releasedOrigin,
	work fleetinstall.Work,
	site *PolicyEndpoint,
) error {
	ep := &site.Route.Endpoint
	local, err := work.AtSite(ctx, origin.git, site.Local)
	if err != nil {
		return fmt.Errorf("reopen endpoint restrictions: %w", err)
	}
	policy, err := work.Policy(ep.Host, local)
	if err != nil {
		return fmt.Errorf("derive endpoint policy: %w", err)
	}
	if err := work.CheckSource(ctx, origin.git, policy); err != nil {
		return fmt.Errorf("verify source: %w", err)
	}
	if r.jobs != nil && ep.Host.LaunchedClass == "" {
		policy.Approve = func(call context.Context, in fleettransport.Intent) error {
			return r.jobs.send(call, r.ReleasePolicy, work, ep.Host, in)
		}
		policy.ApprovalDigest = func(call context.Context, fence *wire.Fence, route fleet.Route) (string, error) {
			intent, err := r.currentOccurrence(call, work, fence, route)
			if err != nil || !proto.Equal(fence.Machine, ep.Host.Machine) {
				return "", fleet.ErrStaleRuling
			}
			ports, err := r.jobs.ports(work, ep.Host, intent.Plan.Manifest.GetTool() == nil)
			if err != nil {
				return "", err
			}
			evidence, err := ports.Observe(call, work.Request.RequestId)
			if err != nil {
				return "", fmt.Errorf("observe approval: %w", err)
			}
			evidence.Route = route
			if err := fleetinstall.ProjectOccurrence(&evidence, intent.Grant, fence); err != nil {
				return "", fmt.Errorf("project occurrence: %w", err)
			}
			return evidence.Digest(fence)
		}
	}
	ep.Policy = policy
	return r.endpointReadiness(ctx, origin, work, site)
}

func (r releaseReader) endpointReadiness(
	ctx context.Context,
	origin releasedOrigin,
	work fleetinstall.Work,
	site *PolicyEndpoint,
) error {
	ep := &site.Route.Endpoint
	if work.Rule.Profile == "" {
		return nil
	}
	reader, ok := r.exports.(interface {
		Ready(context.Context, fleetinstall.Work, fleetinstall.Runtime, *fleettransport.Policy, fleet.Authority) error
	})
	if !ok {
		return errors.New("missing passive locked readiness")
	}
	if err := reader.Ready(ctx, work, origin.runtime, &ep.Policy, ep.Host); err != nil {
		return fmt.Errorf("verify locked readiness: %w", err)
	}
	return nil
}

func (r releaseReader) route(ctx context.Context, fence *wire.Fence) (fleetinstall.RouteBinding, error) {
	intent, err := r.Intent(ctx, fence)
	if err != nil || !proto.Equal(intent.Plan.Fence, fence) || !fleettransport.MatchesGrant(fence, intent.Grant) {
		return fleetinstall.RouteBinding{}, fleet.ErrStaleRuling
	}
	history, err := r.Store.ReadFleetHistory(ctx, fence.RequestId)
	if err != nil {
		return fleetinstall.RouteBinding{}, fleet.ErrStaleRuling
	}
	owner, _ := store.FleetOwner(history)
	if !fleettransport.MatchesGrant(fence, fleettransport.GrantAt(history, owner)) {
		return fleetinstall.RouteBinding{}, fleet.ErrStaleRuling
	}
	in, sites, err := r.inventory(ctx, fence.RequestId)
	if err != nil {
		return fleetinstall.RouteBinding{}, err
	}
	var matches []fleetinstall.RouteBinding
	for _, site := range sites {
		ep := site.Route.Endpoint
		if ep.Policy.AllowSource != nil && proto.Equal(ep.Host.Machine, fence.Machine) &&
			slices.ContainsFunc(in.Paths, func(p fleetinventory.Path) bool {
				return proto.Equal(p.Reach.Origin, in.Request.Origin) &&
					proto.Equal(p.Reach.Destination, fence.Machine) &&
					p.Reach.Route == intent.Route &&
					slices.Equal(p.Devices, intent.Grant.Lease.GetLease().GetDeviceIds())
			}) {
			matches = append(matches, site.Route)
		}
	}
	if len(matches) != 1 {
		return fleetinstall.RouteBinding{}, errors.New("missing or ambiguous authorized route")
	}
	return matches[0], nil
}

// Derive supplies the passive work adapter to deriveInstallation.
func (p ReleasePolicy) Derive(runtime fleetinstall.VerifyRuntime, exports fleetinstall.Exports) (workServices, error) {
	if p.Store == nil || p.Deployment == nil || p.Origin == nil || p.Job == nil || p.Topology == nil ||
		p.Intent == nil ||
		runtime == nil ||
		fleetinstall.Missing(exports) {
		return workServices{}, errors.New("missing work authority")
	}
	reader := releaseReader{p, runtime, exports}
	return workServices{
		origins: func(ctx context.Context, name, repo string) (enginehost.FleetOrigin, error) {
			originData, err := reader.read(ctx, name, repo)
			return originData.FleetOrigin, err
		},
		lookup: func(ctx context.Context, id string) (fleetinventory.Installation, error) {
			in, _, err := reader.inventory(ctx, id)
			return in, err
		},
		source: func(ctx context.Context, binding fleet.Binding) (fleettransport.Builder, error) {
			originData, work, err := reader.work(ctx, binding.RequestID)
			if err != nil {
				return nil, err
			}
			if binding.Selection.RequiredProfile == "" {
				binding.Selection.RequiredProfile = originData.Required(binding.Argv)
			}
			if !sameInstalledBinding(binding, work.Binding) {
				return nil, fleet.ErrStaleRuling
			}
			return fleettransport.NewBuilder(
				fleettransport.SourceConfig{
					Binder:    fleet.LocalBinder{Resolver: originData.git},
					Snapshots: originData.git,
				},
			), nil
		},
		resolve: reader.route,
	}, nil
}

func eligiblePolicyEndpoint(host fleet.Authority, paths []fleetinventory.Path, work fleetinstall.Work) bool {
	return host.Worker && !host.Controller && slices.ContainsFunc(paths, func(p fleetinventory.Path) bool {
		return proto.Equal(p.Reach.Origin, work.Request.Origin) && proto.Equal(p.Reach.Destination, host.Machine) &&
			slices.Contains(work.Profile.Routes, p.Reach.Route)
	})
}

func sameInstalledBinding(left, right fleet.Binding) bool {
	return left.RequestID == right.RequestID && left.Arrived.Equal(right.Arrived) && left.Checkout == right.Checkout &&
		reflect.DeepEqual(
			left.Selection,
			right.Selection,
		) && slices.Equal(left.Files, right.Files) && slices.Equal(left.Argv, right.Argv) &&
		proto.Equal(
			left.Minimum.Wire(),
			right.Minimum.Wire(),
		) && proto.Equal(left.Origin, right.Origin) && sameBindingPins(left, right) &&
		proto.Equal(left.Submitted, right.Submitted) &&
		proto.Equal(left.Provenance, right.Provenance) && proto.Equal(left.Reproduces, right.Reproduces) &&
		slices.EqualFunc(left.Keys, right.Keys, func(x, y *fleetv1.FleetWorkKey) bool { return proto.Equal(x, y) }) &&
		slices.EqualFunc(left.Prior, right.Prior, func(x, y *fleetv1.FleetFeedback) bool { return proto.Equal(x, y) })
}

func sameBindingPins(left, right fleet.Binding) bool {
	return proto.Equal(left.Policy, right.Policy) && proto.Equal(left.Runner, right.Runner) &&
		proto.Equal(left.Capabilities, right.Capabilities)
}

// occurrenceJob reconstructs the same private binding before intake and from history.
func occurrenceJob(
	req *fleetv1.FleetRequest,
	occurrence fleetinstall.Occurrence,
	origin releasedOrigin,
) fleetinstall.Job {
	binding := fleet.Binding{
		RequestID:    req.RequestId,
		Arrived:      req.Arrived.AsTime(),
		Keys:         req.Keys,
		Argv:         req.Argv,
		Origin:       req.Origin,
		Submitted:    req.Submitted,
		Provenance:   req.Provenance,
		Prior:        req.Prior,
		Reproduces:   req.Reproduces,
		Policy:       req.Pins.Policy,
		Capabilities: req.Pins.Capabilities,
		Runner:       req.Pins.Runner,
		Checkout:     occurrence.Checkout,
		Minimum:      occurrence.Minimum,
		Files:        occurrence.Files,
		Selection: fleet.Selection{
			Repository:      req.Keys[0].GetRepository(),
			CommonDir:       origin.CommonDir,
			InstalledCommit: origin.InstalledCommit,
			RequiredSource:  origin.RequiredSource,
			RequiredProfile: req.Pins.Profile,
			CodeCommit:      req.Pins.CodeRevision.GetCommit(),
			Edits:           occurrence.Edits,
		},
	}
	return fleetinstall.Job{
		Binding: binding,
		Scope:   fleetinstall.Scope{Outputs: occurrence.Limits.Outputs, Devices: occurrence.Limits.Devices},
		Source:  occurrence.Source,
	}
}
