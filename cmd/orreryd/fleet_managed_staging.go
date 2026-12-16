package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/store"
)

// Configure keeps even an empty deployment distinct from legacy readers. The
// factories resolve tools, exchange and fixed registrations from the newest
// published snapshot on each use, so a verified generation published after
// Configure reaches later work without reopening the broker.
func (c ControllerServices) Configure(ctx context.Context, cfg *enginehost.FleetCutoverConfig) error {
	service := c.InstalledServices
	service.deployments = make(map[string]fi.DeploymentPorts)
	service.current = c.Current
	if service.Evaluate != nil {
		return errors.New("controller evaluator forbidden")
	}
	return service.Configure(ctx, cfg)
}

func completeTools(ports fi.DeploymentPorts) bool {
	return ports.Read != nil && ports.Protected != nil && ports.Current != nil && ports.Stage != nil &&
		ports.Produce != nil &&
		ports.Authorize != nil &&
		ports.Exchange != nil &&
		!fi.Missing(ports.Restrictions)
}

var errTools = errors.New("authenticated locked tool service unavailable")

func (service InstalledServices) readTools(
	ctx context.Context,
	work fi.Work,
	origin releasedOrigin,
	approved approvedOccurrence,
	history fleet.History,
) (fi.Job, error) {
	service = service.generation()
	job := work.Job
	tools := service.tools()
	if service.Records.Approval != nil {
		if approved.Builder == "" || approved.Route.Name == "" || approved.Route.Class == "" {
			return fi.Job{}, errTools
		}
		// Fail closed: an approval names a builder the newest generation must still publish.
		if _, ok := tools[approved.Builder]; !ok {
			return fi.Job{}, errTools
		}
		job.PreparationRoute = approved.Route
	}
	job.ColdBuilders = make(map[string]string)
	for name, ports := range tools {
		if service.Records.Approval != nil && name != approved.Builder {
			continue
		}
		if !service.currentBuilder(ctx, ports.Builder) || name != ports.Builder.Worker.Name {
			return fi.Job{}, errTools
		}
		if !completeTools(ports) {
			continue
		}
		if err := readBuilder(ctx, &job, ports, work, origin.runtime, history, approved); err != nil {
			return fi.Job{}, err
		}
	}
	return scopeTools(ctx, job, work, origin.git, approved.Limits)
}

func readBuilder(
	ctx context.Context,
	job *fi.Job,
	ports fi.DeploymentPorts,
	work fi.Work,
	runtime fi.Runtime,
	history fleet.History,
	approved approvedOccurrence,
) error {
	scope, err := fi.NewBuildScope(work.Request, job.Binding, runtime, ports.Builder)
	if err != nil {
		return errTools
	}
	current, err := ports.Current(ctx)
	if err != nil || !ports.Builder.Matches(current) {
		return errTools
	}
	ready, err := ports.Read(ctx, scope)
	if err != nil {
		return fmt.Errorf("read fixed tool readiness: %w", err)
	}
	if ready.Cold && ready.Receipt == nil {
		if approved.Fence != nil {
			return errTools
		}
		job.ColdBuilders[ports.Builder.Worker.Name] = scope.BindingSHA256
		return nil
	}
	if ready.Cold || ready.Receipt == nil || job.Production != nil {
		return errTools
	}
	receipt := ready.Receipt
	protected, verifyErr := verifyProduction(ctx, ports, scope, *receipt, work.Binding, history, approved)
	if verifyErr != nil {
		return verifyErr
	}
	job.Production = receipt
	job.ClosureSHA256 = receipt.Evidence.ClosureSHA256
	job.BuildDigest = protected
	owner, _ := store.FleetOwner(history)
	job.Preparing = ft.MatchesGrant(receipt.Production.Fence, ft.GrantAt(history, owner))
	return nil
}

func verifyProduction(
	ctx context.Context,
	ports fi.DeploymentPorts,
	scope fi.BuildScope,
	receipt fi.BuildReceipt,
	binding fleet.Binding,
	history fleet.History,
	approved approvedOccurrence,
) (string, error) {
	expected := receipt.Production
	expected.Scope = scope
	fence := expected.Fence
	if expected.Route.Name == "" || expected.Route.Class == "" ||
		approved.Builder != "" && approved.Route != expected.Route {
		return "", errTools
	}
	if approved.Fence != nil {
		if approved.Fence.GetRequestId() != scope.Request.RequestId || approved.Fence.GetAttemptId() == "" ||
			!proto.Equal(approved.Fence.GetMachine(), ports.Builder.Worker.Machine) ||
			!proto.Equal(approved.Fence, fence) {
			return "", errTools
		}
	} else {
		grant := ft.GrantAt(history, fleet.AttemptFence{AttemptID: fence.GetAttemptId(), LeaseID: fence.GetLeaseId()})
		plan, planErr := ft.PreparationPlan(grant, scope.BindingSHA256)
		if planErr != nil || !proto.Equal(plan.Fence, fence) {
			return "", errTools
		}
	}
	protected, err := ports.Protected(ctx, expected)
	if err != nil || receipt.Verify(expected, binding, protected) != nil {
		return "", errTools
	}
	return protected, nil
}

func scopeTools(
	ctx context.Context,
	job fi.Job,
	work fi.Work,
	git fleet.LocalResolver,
	limits fi.Limits,
) (fi.Job, error) {
	var members []fi.ObjectPin
	if job.Production != nil {
		members = job.Production.Evidence.Members
		if job.Preparing {
			scope := job.Production.Production.Scope
			job.ColdBuilders[scope.Builder.Worker.Name] = scope.BindingSHA256
		} else {
			job.ColdBuilders = nil
		}
	}
	var err error
	job.Scope, err = work.ScopeFor(ctx, git, limits, members)
	if err != nil {
		return fi.Job{}, fmt.Errorf("verify installed scope: %w", err)
	}
	return job, nil
}

func (e installedExports) Ready(
	_ context.Context,
	work fi.Work,
	_ fi.Runtime,
	policy *ft.Policy,
	host fleet.Authority,
) error {
	if e.service.deployments != nil {
		policy.BuildInput = work.ColdBuilders[host.Name]
		if work.ColdBuilders != nil && policy.BuildInput == "" {
			policy.BuildInput = "unavailable"
		}
		policy.Cold = work.Production == nil
		if policy.Cold {
			return nil
		}
		if policy.Tool.ClosureSHA256 == "" {
			policy.Tool.ClosureSHA256 = work.ClosureSHA256
		}
	}
	if work.BuildDigest == "" || work.ClosureSHA256 == "" || policy.Tool.ClosureSHA256 != work.ClosureSHA256 {
		return errTools
	}
	return nil
}

func (service InstalledServices) stageTools(ctx context.Context, in ft.Intent, access ft.Access) error {
	service = service.generation()
	reader := releaseReader{
		ReleasePolicy: service.Work,
		runtime:       service.verify,
		exports:       installedExports{service, service.verify},
	}
	origin, work, err := reader.work(ctx, in.Binding.RequestID)
	binding := in.Binding
	if binding.Selection.RequiredProfile == "" {
		binding.Selection.RequiredProfile = work.Binding.Selection.RequiredProfile
	}
	if err != nil || !sameInstalledBinding(binding, work.Binding) || !proto.Equal(work.Request, in.Grant.Request) ||
		!ft.MatchesGrant(in.Plan.Fence, in.Grant) {
		return fleet.ErrStaleRuling
	}
	// Resolve admits a profile-less rule only for an approved native
	// diagnostic on the origin. It has no locked publication to stage.
	if work.Rule.Profile == "" {
		return nil
	}
	if access.Policy.Cold {
		return service.produceTools(ctx, in, access, origin, work)
	}
	if work.Production == nil || work.ClosureSHA256 != in.Plan.Manifest.Tool.GetClosureSha256() ||
		work.ClosureSHA256 != access.Policy.Tool.ClosureSHA256 {
		return errTools
	}
	access.ReleaseCommit = origin.runtime.Commit
	return service.deliverTools(ctx, in, access, reader, work)
}

func (service InstalledServices) produceTools(
	ctx context.Context,
	in ft.Intent,
	access ft.Access,
	origin releasedOrigin,
	work fi.Work,
) error {
	ports, ok := service.tools()[access.Endpoint.Worker.Name]
	if work.PreparationRoute.Name != "" && in.Route != work.PreparationRoute {
		return fleet.ErrStaleRuling
	}
	if !ok || work.Production != nil || !fleetinventory.SameBinding(ports.Builder.Worker, access.Endpoint.Worker) ||
		in.Plan.Manifest.Tool != nil {
		return fmt.Errorf("builder identity: %w", errTools)
	}
	scope, scopeErr := fi.NewBuildScope(work.Request, work.Binding, origin.runtime, ports.Builder)
	if scopeErr != nil || scope.BindingSHA256 != in.Plan.Manifest.InstalledTreeSha256 ||
		scope.BindingSHA256 != work.ColdBuilders[access.Endpoint.Worker.Name] {
		return fmt.Errorf("production binding: %w", errTools)
	}
	req := fi.BuildRequest{Scope: scope, Fence: in.Plan.Fence, Route: in.Route}
	receipt, produceErr := ports.Produce(ctx, req)
	if produceErr != nil {
		return fmt.Errorf("produce granted tools: %w", produceErr)
	}
	protected, readErr := ports.Protected(ctx, req)
	if readErr != nil || receipt.Verify(req, work.Binding, protected) != nil {
		return fmt.Errorf("publication digest: %w", errTools)
	}
	return nil
}

func (service InstalledServices) deliverTools(
	ctx context.Context,
	in ft.Intent,
	access ft.Access,
	reader releaseReader,
	work fi.Work,
) error {
	// The pinned work keeps the builder its receipt was produced by. A newer
	// generation that rebinds the same worker is refused, not substituted.
	ports := service.tools()[work.Production.Evidence.Builder.Worker.Name]
	if !ports.Builder.Matches(work.Production.Evidence.Builder) {
		return errTools
	}
	exchange := ports.Exchange
	if access.Endpoint.Worker.LaunchedClass != "" {
		exchange = service.exchange()
	}
	if exchange == nil {
		return errTools
	}
	execution := ft.Execution{Binding: in.Binding, Grant: in.Grant, Route: in.Route}
	opened, delivered := false, false
	access.OpenExport = func(send func(io.ReadWriter) error) error {
		if opened || ctx.Err() != nil {
			return errTools
		}
		opened = true
		if err := service.checkDelivery(ctx, reader, in, access, ports); err != nil {
			return err
		}
		if streamErr := exchange(ctx, execution, access.Endpoint, send); streamErr != nil {
			return fmt.Errorf("selected export: %w", streamErr)
		}
		delivered = true
		return nil
	}
	if err := ports.Stage(ctx, in, access); err != nil || !delivered {
		return errors.Join(errTools, err)
	}
	return nil
}

func (service InstalledServices) checkDelivery(
	ctx context.Context,
	reader releaseReader,
	in ft.Intent,
	access ft.Access,
	ports fi.DeploymentPorts,
) error {
	saved, readErr := service.Work.Intent(ctx, in.Plan.Fence)
	if readErr != nil || saved.CancelRequested || !saved.Report.Residue || saved.Route != in.Route ||
		!service.currentBuilder(ctx, ports.Builder) {
		return fleet.ErrStaleRuling
	}
	route, routeErr := reader.route(ctx, in.Plan.Fence)
	if routeErr != nil || !fleetinventory.SameBinding(route.Endpoint.Host, access.Endpoint.Worker) ||
		route.Endpoint.Policy.Tool.ClosureSHA256 != access.Policy.Tool.ClosureSHA256 || route.Endpoint.SSHHost != access.Endpoint.SSHHost || route.Endpoint.Local != access.Endpoint.Local {
		return fleet.ErrStaleRuling
	}
	site, siteErr := ports.Restrictions.Current(ctx, in.Grant, in.Route)
	if siteErr != nil || !fleetinventory.SameBinding(access.Endpoint.Worker, site.Endpoint.Worker) ||
		site.Policy.Tool.ClosureSHA256 != access.Policy.Tool.ClosureSHA256 ||
		site.Candidate.Route != in.Route {
		return errTools
	}
	return nil
}
