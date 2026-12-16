package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The private record can precede SaveFleetRequest. Readers require both
// halves and a live original producer, so an interrupted submission grants
// nothing. No workspace bytes are included.
type originalJob struct {
	Deployment fi.DeploymentID
	Request    []byte
	Original   []byte
	Job        approvedOccurrence
}

type occurrenceStore struct {
	connect  func(context.Context, string) fi.ApprovalConnection
	readers  *productionReaders
	startup  fi.StartupSources
	original []byte
}

func (s occurrenceStore) record(deployment fi.DeploymentID, id string) (fi.ApprovalRecord, error) {
	key, err := json.Marshal([]any{fi.ApprovalProtocol, deployment, id})
	if err != nil {
		return fi.ApprovalRecord{}, fmt.Errorf("encode occurrence key: %w", err)
	}
	return fi.ApprovalRecord{Root: s.readers.root, Key: fmt.Sprintf("%x", sha256.Sum256(key))}, nil
}

func (s occurrenceStore) Publish(
	ctx context.Context,
	deployment fi.DeploymentID,
	req *fv.FleetRequest,
	job approvedOccurrence,
) error {
	current, err := s.startup.Current(ctx)
	if err != nil || current != deployment || len(s.original) == 0 || job.Fence != nil || req.GetRequestId() == "" ||
		job.PolicySHA256 != deployment.PolicySHA256 {
		return fi.ErrApprovalStale
	}
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != job.RequestSHA256 {
		return fi.ErrApprovalStale
	}
	record, err := s.record(deployment, req.RequestId)
	if err != nil {
		return err
	}
	if err = record.Publish(ctx, originalJob{deployment, data, s.original, job}); err != nil {
		return fmt.Errorf("publish occurrence: %w", err)
	}
	return nil
}

// approvedOriginal reads the saved original of request id under deployment with its verified history. The record is keyed by
// deployment, so another generation finds none. Read and the reviewed origin both start here.
func (s occurrenceStore) approvedOriginal(
	ctx context.Context,
	deployment fi.DeploymentID,
	id string,
) (originalJob, fleet.History, error) {
	var saved originalJob
	record, err := s.record(deployment, id)
	if err != nil {
		return originalJob{}, fleet.History{}, err
	}
	if err = record.Read(&saved); err != nil {
		return originalJob{}, fleet.History{}, fmt.Errorf("read original job: %w", err)
	}
	history, err := s.readers.state.Store.ReadFleetHistory(ctx, id)
	req := history.Request
	if err != nil || req.GetRequestId() != id || saved.Deployment != deployment || history.ValidateLinks() != nil {
		return originalJob{}, fleet.History{}, fi.ErrApprovalStale
	}
	if !saved.matches(req, deployment) {
		return originalJob{}, fleet.History{}, fi.ErrApprovalStale
	}
	return saved, history, nil
}

func (s occurrenceStore) Read(
	ctx context.Context,
	deployment fi.DeploymentID,
	id string,
) (*fv.FleetRequest, approvedOccurrence, error) {
	saved, history, err := s.approvedOriginal(ctx, deployment, id)
	if err != nil {
		return nil, approvedOccurrence{}, err
	}
	req := history.Request
	origins := s.reviewedOrigins(deployment, req)
	if err = enginehost.VerifyFleetOriginalReviewed(
		ctx,
		s.readers.state.FleetInstallation,
		origins,
		s.readers.state.Reviewed.readyPorts(origins),
		saved.Original,
		history,
	); err != nil {
		return nil, approvedOccurrence{}, fmt.Errorf("reopen original producer: %w", err)
	}
	current, err := s.startup.Current(ctx)
	if err != nil || current != deployment || current.PolicySHA256 != s.readers.accepted.PolicySHA256 {
		return nil, approvedOccurrence{}, fi.ErrApprovalStale
	}
	if err := s.reopen(ctx, req, saved); err != nil {
		return nil, approvedOccurrence{}, err
	}
	return req, saved.Job, nil
}

func (s occurrenceStore) reopen(ctx context.Context, req *fv.FleetRequest, saved originalJob) error {
	deployment := saved.Deployment
	origin, _, readErr := s.readers.origin(ctx, saved.Job.Checkout.Host)
	if readErr != nil {
		return readErr
	}
	policy, readErr := s.readers.policy(ctx, deployment.Commit)
	if readErr != nil {
		return readErr
	}
	project, readErr := policy.Project(origin, req.Keys[0].Repository)
	if readErr != nil {
		return fmt.Errorf("reopen project: %w", readErr)
	}
	data := releasedOrigin{
		FleetOrigin: authorizedOrigin(origin, project, req.Pins.Policy, req.Pins.Capabilities, req.Pins.Runner),
	}
	binding := occurrenceJob(req, saved.Job.Occurrence, data).Binding
	fresh, readErr := s.derive(ctx, deployment, binding, req, saved.Original)
	if readErr != nil {
		return fmt.Errorf("reopen occurrence disclosure: %w", readErr)
	}
	if !reflect.DeepEqual(fresh, saved.Job) {
		return fi.ErrApprovalStale
	}
	return nil
}

// reviewedOrigins resolves the origin of a reviewed original the way reopen derives it: the accepted policy of the deployment,
// pinned by the request. The reviewed verification reads it for each host and project it names.
func (s occurrenceStore) reviewedOrigins(deployment fi.DeploymentID, req *fv.FleetRequest) enginehost.FleetOrigins {
	return func(ctx context.Context, name, repo string) (enginehost.FleetOrigin, error) {
		origin, _, err := s.readers.origin(ctx, name)
		if err != nil {
			return enginehost.FleetOrigin{}, err
		}
		policy, err := s.readers.policy(ctx, deployment.Commit)
		if err != nil {
			return enginehost.FleetOrigin{}, err
		}
		project, err := policy.Project(origin, repo)
		if err != nil {
			return enginehost.FleetOrigin{}, fmt.Errorf("reopen project: %w", err)
		}
		fleetOrigin := authorizedOrigin(origin, project, req.Pins.Policy, req.Pins.Capabilities, req.Pins.Runner)
		fleetOrigin.ReviewedOutputs, err = reviewedRelease(ctx, project, deployment.Commit, s.readers.transfers)
		if err != nil {
			return enginehost.FleetOrigin{}, err
		}
		return fleetOrigin, nil
	}
}

func (s occurrenceStore) issue(
	ctx context.Context,
	binding fleet.Binding,
	req *fv.FleetRequest,
	original []byte,
) error {
	deployment, err := s.startup.Current(ctx)
	if err != nil {
		return fmt.Errorf("read job generation: %w", err)
	}
	origins := s.reviewedOrigins(deployment, req)
	if err = enginehost.VerifyFleetOriginalReviewed(
		ctx,
		s.readers.state.FleetInstallation,
		origins,
		s.readers.state.Reviewed.readyPorts(origins),
		original,
		fleet.History{Request: req},
	); err != nil {
		return fmt.Errorf("verify publishing producer: %w", err)
	}
	job, err := s.derive(ctx, deployment, binding, req, original)
	if err != nil {
		return err
	}
	s.original = original
	return s.Publish(ctx, deployment, req, job)
}

func (s occurrenceStore) derive(
	ctx context.Context,
	deployment fi.DeploymentID,
	binding fleet.Binding,
	req *fv.FleetRequest,
	original []byte,
) (approvedOccurrence, error) {
	readers := s.readers
	policy, err := readers.policy(ctx, deployment.Commit)
	if err != nil || deployment.PolicySHA256 != readers.accepted.PolicySHA256 {
		return approvedOccurrence{}, fi.ErrApprovalStale
	}
	origin, host, err := readers.origin(ctx, binding.Checkout.Host)
	if err != nil {
		return approvedOccurrence{}, err
	}
	work, err := policy.Resolve(ctx, origin, fi.Job{Binding: binding}, fleet.OnOrigin(host), req)
	if err != nil {
		return approvedOccurrence{}, fmt.Errorf("authorize original job: %w", err)
	}
	source, err := enginehost.FleetOccurrenceSource(ctx, host, binding, work.Profile)
	if err != nil {
		return approvedOccurrence{}, fmt.Errorf("check submission workspace: %w", err)
	}
	work.Source = source
	limits, err := readers.occurrenceLimits(ctx, host, origin, work, policy, original)
	if err != nil {
		return approvedOccurrence{}, err
	}
	digest, err := fi.RequestSHA256(req)
	if err != nil {
		return approvedOccurrence{}, fmt.Errorf("pin request: %w", err)
	}
	job := approvedOccurrence{RequestSHA256: digest, PolicySHA256: deployment.PolicySHA256, Occurrence: Occurrence{
		Checkout: binding.Checkout, Edits: binding.Selection.Edits, Minimum: binding.Minimum, Files: binding.Files,
		Source: ft.SourceInputs{BaseCommit: source.BaseCommit}, Limits: limits,
	}}
	if work.Rule.Profile != "" {
		job.Builder, job.Route, err = s.builder(policy, work)
		if err != nil {
			return approvedOccurrence{}, err
		}
	}
	return job, nil
}

// Only an independently installed fixed builder with the exact approved
// entry, lock and route can receive preparation. Inventory and Warden still
// check live readiness and choose whether to grant that route.
func (s occurrenceStore) builder(policy servicePolicy, work fi.Work) (string, fleet.Route, error) {
	var name string
	var route fleet.Route
	for _, site := range policy.Sites {
		peer := policy.binding(site)
		fixed, ok := s.readers.builders[peer.Worker.Name]
		if !ok || !site.Measurement.Eligible || !completeTools(fixed) || !fixed.Builder.Matches(peer) ||
			!builderTool(site.Local.Tool, work) {
			continue
		}
		for _, path := range policy.Paths {
			reach := path.Reach
			if !proto.Equal(reach.Origin, work.Request.Origin) ||
				!proto.Equal(reach.Destination, peer.Worker.Machine) ||
				!slices.Contains(work.Profile.Routes, reach.Route) {
				continue
			}
			if name != "" {
				return "", fleet.Route{}, fi.ErrApprovalStale
			}
			name, route = peer.Worker.Name, reach.Route
		}
	}
	if name == "" {
		return "", fleet.Route{}, fi.ErrApprovalAbsent
	}
	return name, route, nil
}

func (s occurrenceStore) approval(ctx context.Context, req *fv.FleetRequest) (approvedOccurrence, error) {
	deployment, err := s.startup.Current(ctx)
	if err != nil {
		return approvedOccurrence{}, fmt.Errorf("current job generation: %w", err)
	}
	original, job, err := s.Read(ctx, deployment, req.GetRequestId())
	if err != nil {
		return approvedOccurrence{}, err
	}
	if !proto.Equal(req, original) {
		return approvedOccurrence{}, fi.ErrApprovalStale
	}
	return job, nil
}

func (s occurrenceStore) ports(work fi.Work, host fleet.Authority, preparing bool) (fi.ApprovalPorts, error) {
	fixed, ok := s.readers.fixed[host.Name]
	if !ok || !fleetinventory.SameBinding(fixed.Peer.Binding.Worker, host) {
		return fi.ApprovalPorts{}, fi.ErrApprovalStale
	}
	ports, err := s.servicePorts(work, fixed.Peer.Binding, preparing)
	if err != nil {
		return fi.ApprovalPorts{}, err
	}
	ports.Transfer = s.transfer(work)
	return ports, nil
}
func (s occurrenceStore) servicePorts(work fi.Work, binding fi.FixedBinding, preparing bool) (fi.ApprovalPorts, error) {
	digest, err := fi.BuildBinding(work.Binding)
	if err != nil {
		return fi.ApprovalPorts{}, fmt.Errorf("pin build binding: %w", err)
	}
	return fi.ApprovalPorts{
		Scoped: true, BindingSHA256: digest,
		Startup: s.startup, Jobs: s, Binding: binding,
		Scope: func(ctx context.Context, req *fv.FleetRequest, job Occurrence) (fi.Scope, error) {
			if !proto.Equal(req, work.Request) || job.Checkout != work.Binding.Checkout ||
				!slices.Equal(job.Edits, work.Binding.Selection.Edits) ||
				!slices.Equal(job.Files, work.Binding.Files) {
				return fi.Scope{}, fi.ErrApprovalStale
			}
			origin, host, err := s.readers.origin(ctx, job.Checkout.Host)
			if err != nil || !proto.Equal(origin.Machine, req.Origin) {
				return fi.Scope{}, fi.ErrApprovalStale
			}
			if _, err = enginehost.FleetOccurrenceSource(ctx, host, work.Binding, work.Profile); err != nil {
				return fi.Scope{}, fi.ErrApprovalStale
			}
			if !s.currentPolicy(ctx, req.Pins) {
				return fi.Scope{}, fi.ErrApprovalStale
			}
			scope := work.Scope
			scope.Outputs = work.Profile.Outputs
			if preparing && work.Preparing {
				// Publication under this grant must not change its own approval.
				scope.Objects = slices.DeleteFunc(
					slices.Clone(scope.Objects),
					func(pin fi.ObjectPin) bool { return pin.Use == fi.ToolMaterial },
				)
			}
			if err := s.checkScope(ctx, work, job, scope, preparing); err != nil {
				return fi.Scope{}, err
			}
			return scope, nil
		},
	}, nil
}

func (s occurrenceStore) send(
	ctx context.Context,
	service ReleasePolicy,
	work fi.Work,
	host fleet.Authority,
	in ft.Intent,
) error {
	ports, err := s.ports(work, host, in.Plan.Manifest.GetTool() == nil)
	if err != nil {
		return err
	}
	deployment, err := s.startup.Current(ctx)
	if err != nil {
		return fmt.Errorf("deployment before disclosure: %w", err)
	}
	ports.Connection = s.connect(ctx, host.Name)
	ports.Intent = func(call context.Context, _ ft.Key) (ft.Intent, error) {
		return service.currentOccurrence(call, work, in.Plan.Fence, in.Route)
	}
	if err = ports.Send(ctx, deployment, in.Plan.Fence); err != nil {
		return fmt.Errorf("send site approval: %w", err)
	}
	return nil
}

func (saved originalJob) matches(req *fv.FleetRequest, deployment fi.DeploymentID) bool {
	digest, err := fi.RequestSHA256(req)
	return err == nil && digest == saved.Job.RequestSHA256 &&
		digest == fmt.Sprintf("%x", sha256.Sum256(saved.Request)) &&
		saved.Job.PolicySHA256 == deployment.PolicySHA256 &&
		saved.Job.Fence == nil
}

func builderTool(tool ft.ToolConfig, work fi.Work) bool {
	return tool.Entry == work.Request.Pins.ToolEntry && tool.LockSHA256 == work.Request.Pins.LockSha256 &&
		proto.Equal(tool.Runner, work.Binding.Runner) &&
		tool.TrustDomain != ""
}

// Delivery and journal reconstruction must use the same live selection.
// The manifest digest distinguishes preparation from promoted execution.
func (service ReleasePolicy) currentOccurrence(
	ctx context.Context,
	work fi.Work,
	fence *wire.Fence,
	route fleet.Route,
) (ft.Intent, error) {
	live, err := service.Intent(ctx, fence)
	if err != nil || live.CancelRequested || live.Route != route || !proto.Equal(live.Plan.Fence, fence) ||
		!ft.MatchesGrant(fence, live.Grant) || !proto.Equal(live.Grant.Request, work.Request) {
		return ft.Intent{}, fi.ErrApprovalStale
	}
	digest, err := ft.ManifestSHA256(live.Plan.Manifest)
	if err != nil || digest != fence.ManifestSha256 || !proto.Equal(live.Plan.Manifest.Pins, work.Request.Pins) {
		return ft.Intent{}, fi.ErrApprovalStale
	}
	if live.Binding.Selection.RequiredProfile == "" {
		live.Binding.Selection.RequiredProfile = work.Binding.Selection.RequiredProfile
	}
	if !sameInstalledBinding(live.Binding, work.Binding) {
		return ft.Intent{}, fi.ErrApprovalStale
	}
	if !service.liveGrant(ctx, work, fence) {
		return ft.Intent{}, fi.ErrApprovalStale
	}
	return live, nil
}

func (service ReleasePolicy) liveGrant(ctx context.Context, work fi.Work, fence *wire.Fence) bool {
	history, err := service.Store.ReadFleetHistory(ctx, fence.RequestId)
	if err != nil || history.ValidateLinks() != nil || !proto.Equal(history.Request, work.Request) {
		return false
	}
	owner, _ := store.FleetOwner(history)
	return ft.MatchesGrant(fence, ft.GrantAt(history, owner))
}

func (s occurrenceStore) currentPolicy(ctx context.Context, pins *fv.FleetPins) bool {
	policy, err := s.readers.policy(ctx, s.readers.accepted.Runtime.Commit)
	if err != nil {
		return false
	}
	pin, catalog, err := policy.Pins()
	return err == nil && proto.Equal(pin, pins.Policy) && proto.Equal(catalog, pins.Capabilities)
}

// Derive the same transcript for delivery and the independent owner read.
func (s occurrenceStore) transfer(work fi.Work) *fi.TransferSource {
	if s.readers.generation.Generation == "" {
		return nil
	}
	return &fi.TransferSource{
		Profile: work.Profile,
		Report:  work.Rule.Report,
		Installation: func(ctx context.Context, id fi.DeploymentID, pins *fv.FleetPins) (fi.TransferInstallation, error) {
			policy, err := s.readers.policy(ctx, id.Commit)
			if err != nil {
				return fi.TransferInstallation{}, err
			}
			tools, err := s.readers.runtime.ReleasedTools(ctx, id.Commit, pins)
			if err != nil {
				return fi.TransferInstallation{}, fmt.Errorf("read transfer release: %w", err)
			}
			return fi.TransferInstallation{Tools: tools, Catalog: policy.Catalog}, nil
		},
	}
}
