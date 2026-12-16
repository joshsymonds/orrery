package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// Installed independently on this worker. No exchange may populate these
// fields. In particular, a tool in the runtime closure is not permission to
// disclose it to a job.
type localDeployment struct {
	artifacts []fleet.Artifact
	// Reviewed is the released rule's reviewed ceiling for the selection, nil for ordinary or legacy rules.
	Reviewed   []ft.ReviewedOutput
	Local      fi.LocalPolicy
	Resolution fleet.Resolution
	Origin     fleet.Observation
	Authority  fleet.Authority
	Reach      fleet.Reach
	Classes    []fleet.Class
	Builder    string
	SSHHost    string
}

type sitePublication struct {
	publication func(context.Context, *fv.FleetRequest, *fi.SiteWork) error
	secretFile  string
	view        func(string, fi.FixedBinding, *fi.SiteWork) error
	tools       fi.RuntimeReader
	root        string
	startup     fi.StartupSources
	read        func() (workerRecord, error)
	runtime     fi.VerifyRuntime
	journal     ft.EvidenceSource
	sample      func(context.Context) (ft.WorkerIdentity, error)
	local       func(context.Context, fi.DeploymentID, *fv.FleetRequest, fleet.Route) (localDeployment, error)
}

type siteReceipt struct {
	Selection *ft.FixedSelection `json:"selection,omitempty"`
	// Comparison is the non-authorizing digest of the journal pair accepted with this receipt.
	Comparison string `json:"comparison,omitempty"`
	Evidence   fi.OccurrenceEvidence
	Fence      *wire.Fence
}

func (s sitePublication) record(deployment fi.DeploymentID, id, attempt, manifest string) fi.ApprovalRecord {
	data := fmt.Appendf(
		nil,
		"%q",
		[]string{fi.ApprovalProtocol, deployment.Generation, deployment.PolicySHA256, id, attempt, manifest},
	)
	return fi.ApprovalRecord{Root: s.root, Key: fmt.Sprintf("%x", sha256.Sum256(data))}
}

func (s sitePublication) accept(
	ctx context.Context,
	peer fi.FixedBinding,
	evidence fi.OccurrenceEvidence,
	fence *wire.Fence,
) error {
	receipt := siteReceipt{Evidence: evidence, Fence: fence}
	work, grant, err := s.reconstruct(ctx, peer, &receipt, true)
	if err != nil {
		return err
	}
	// Apply the very same installation and policy checks as later use before
	// publishing the acknowledgement. Persist only scoped evidence.
	check := fi.GrantSite(func(context.Context, ft.Grant, fleet.Route) (fi.SiteWork, error) { return work, nil })
	// Promotion must match the independently sealed preparation receipt
	// before acknowledgement as well as at every subsequent use.
	check.Publication = s.publication
	if _, err = check.Current(ctx, grant, evidence.Route); err != nil {
		return fmt.Errorf("check local approval: %w", err)
	}
	if receipt.Selection != nil {
		// Observation expiry is live state, never permission on recovery.
		saved := *receipt.Selection
		saved.Freshness = fleet.Freshness{}
		receipt.Selection = &saved
	}
	if err = s.record(evidence.Deployment, evidence.RequestID, fence.GetAttemptId(), fence.GetManifestSha256()).
		Publish(ctx, receipt); err != nil {
		return fmt.Errorf("publish site: %w", err)
	}
	return nil
}

func (s sitePublication) current(ctx context.Context, grant ft.Grant, route fleet.Route) (fi.SiteWork, error) {
	deployment, err := s.startup.Current(ctx)
	if err != nil {
		return fi.SiteWork{}, fmt.Errorf("worker deployment: %w", err)
	}
	var receipt siteReceipt
	id, attempt := grant.Request.GetRequestId(), grant.Attempt.GetRecordId()
	if s.journal == nil {
		return fi.SiteWork{}, fi.ErrApprovalAbsent
	}
	liveRead, err := s.journal(ctx, ft.Key{RequestID: id, AttemptID: attempt})
	if err != nil || liveRead.Intent.CancelRequested || liveRead.Intent.Route != route {
		return fi.SiteWork{}, fi.ErrApprovalStale
	}
	if err = s.record(deployment, id, attempt, liveRead.Intent.Plan.Fence.GetManifestSha256()).
		Read(&receipt); err != nil {
		return fi.SiteWork{}, fmt.Errorf("read site approval: %w", err)
	}
	record, err := s.read()
	if err != nil || receipt.Evidence.Route != route || !ft.MatchesGrant(receipt.Fence, grant) {
		return fi.SiteWork{}, fi.ErrApprovalStale
	}
	work, live, err := s.reconstruct(ctx, record.Binding, &receipt, false)
	if err != nil {
		return fi.SiteWork{}, fmt.Errorf("read site approval: %w", err)
	}
	if !samePublicationGrant(live, grant) {
		return fi.SiteWork{}, fi.ErrApprovalStale
	}
	return work, nil
}

func (s sitePublication) reconstruct(
	ctx context.Context,
	peer fi.FixedBinding,
	receipt *siteReceipt,
	initial bool,
) (fi.SiteWork, ft.Grant, error) {
	var intent ft.Intent
	// owner is the fresh journal read of this reconstruction, kept for the reviewed binding below.
	var owner ft.OwnerEvidence
	record, err := s.read()
	if err != nil || !record.Binding.Matches(peer) || !record.Deployment.Eligible || s.journal == nil {
		return fi.SiteWork{}, ft.Grant{}, fi.ErrApprovalAbsent
	}
	ports := fi.SiteApprovals{Worker: &record, Startup: s.startup, Binding: record.Binding,
		Current: func(call context.Context, fence *wire.Fence) (ft.Grant, string, error) {
			read, readErr := s.journal(call, ft.Key{RequestID: fence.GetRequestId(), AttemptID: fence.GetAttemptId()})
			intent, owner = read.Intent, read
			if readErr != nil || !receipt.accepts(record, read, fence, initial) {
				return ft.Grant{}, "", fi.ErrApprovalStale
			}
			return intent.Grant, read.ApprovalDigest, nil
		},
		Local: func(call context.Context, evidence fi.OccurrenceEvidence) (fi.SiteWork, error) {
			return s.derive(call, record, intent, evidence, receipt.Selection)
		},
	}
	work, err := ports.Reconstruct(ctx, peer, receipt.Evidence, receipt.Fence)
	if err != nil {
		return fi.SiteWork{}, ft.Grant{}, fmt.Errorf("reconstruct fixed approval: %w", err)
	}
	deployment, err := s.startup.Current(ctx)
	if err != nil || deployment != receipt.Evidence.Deployment {
		return fi.SiteWork{}, ft.Grant{}, fi.ErrApprovalStale
	}
	// A scoped reviewed final plan binds its approved permission to the verified command. Any
	// mismatch refuses both the initial accept and every later use.
	if record.Deployment.Scoped && reviewedFinal(owner) {
		if err = work.BindFixedReviewed(owner, deployment); err != nil {
			return fi.SiteWork{}, ft.Grant{}, fi.ErrApprovalStale
		}
	}
	return work, intent.Grant, nil
}

func (s sitePublication) derive(
	ctx context.Context,
	record workerRecord,
	in ft.Intent,
	evidence fi.OccurrenceEvidence,
	selected *ft.FixedSelection,
) (fi.SiteWork, error) {
	req := in.Grant.Request
	if !approvedManifest(in, evidence) {
		return fi.SiteWork{}, fi.ErrApprovalStale
	}
	site, err := s.projection(ctx, record, req, evidence, selected)
	if err != nil {
		return fi.SiteWork{}, fmt.Errorf("read site approval: %w", err)
	}
	worker := record.Binding.Worker
	job := fi.Job{Binding: site.Job.Binding, ClosureSHA256: in.Plan.Manifest.Tool.GetClosureSha256()}
	if in.Plan.Manifest.Tool == nil {
		input := in.Plan.Manifest.InstalledTreeSha256
		plan, planErr := ft.PreparationPlan(in.Grant, input)
		if planErr != nil || !proto.Equal(plan.Fence, in.Plan.Fence) || !proto.Equal(plan.Manifest, in.Plan.Manifest) ||
			evidence.Builder != worker.Name || input != evidence.BindingSHA256 {
			return fi.SiteWork{}, fi.ErrApprovalStale
		}
		job.PreparationInput = input
	} else if job.ClosureSHA256 == "" || !slices.ContainsFunc(evidence.Scope.Objects, func(p fi.ObjectPin) bool { return p.Use == fi.ToolMaterial }) {
		return fi.SiteWork{}, fi.ErrApprovalAbsent
	}

	if record.Deployment.Scoped && !fixedGrant(in, site, evidence.Scope) {
		return fi.SiteWork{}, fi.ErrApprovalStale
	}
	site.Job = job
	if s.view != nil {
		if err = s.view(s.root, record.Binding, &site); err != nil {
			return fi.SiteWork{}, fmt.Errorf("authorize receipt view: %w", err)
		}
	}
	site.Candidate.DeviceIDs = in.Grant.Lease.GetLease().GetDeviceIds()
	return site, nil
}

func (s sitePublication) projection(
	ctx context.Context,
	record workerRecord,
	req *fv.FleetRequest,
	evidence fi.OccurrenceEvidence,
	selected *ft.FixedSelection,
) (fi.SiteWork, error) {
	if len(req.GetKeys()) == 0 || req.Pins == nil || s.sample == nil || s.runtime == nil {
		return fi.SiteWork{}, fi.ErrApprovalAbsent
	}
	local, err := s.localSelection(ctx, &record, req, evidence, selected)
	worker := record.Binding.Worker
	if err != nil || !local.matches(req, evidence, worker) {
		return fi.SiteWork{}, fi.ErrApprovalStale
	}
	project, err := local.selectedProject(record, req)
	if err != nil {
		return fi.SiteWork{}, err
	}
	binding := siteBinding(req, evidence, project)
	fresh, profile, err := local.Resolution.BindApprovedProfile(binding)
	if err != nil || !proto.Equal(fresh, req) {
		return fi.SiteWork{}, fi.ErrApprovalStale
	}
	profile.Toolchain.LockSHA256 = req.Pins.LockSha256
	sample, err := s.measure(ctx, worker, evidence.Deployment.Commit, req.Pins.Runner, &local.Local)
	if err != nil {
		return fi.SiteWork{}, err
	}
	if record.Deployment.Scoped {
		if !fixedMeasurement(sample, profile) {
			return fi.SiteWork{}, fi.ErrApprovalStale
		}
		sample.Observation.Toolchains = []fleet.Toolchain{profile.Toolchain}
	}
	limits, err := s.buildLimits(ctx, project, req, evidence, local.Local.Limits)
	if err != nil {
		return fi.SiteWork{}, fmt.Errorf("read site approval: %w", err)
	}
	if worker.Name != evidence.Builder {
		limits = fi.Limits{}
	}
	inv := fleet.Inventory{
		Hosts:     []fleet.Authority{project.Origin, worker},
		Routes:    []fleet.Reach{local.Reach},
		Classes:   local.Classes,
		Known:     record.Policy.Catalog,
		Policy:    binding.Policy,
		OutputCap: local.Local.Limits.Outputs,
		Facts: fleet.Facts{
			AsOf:     sample.AsOf,
			Origin:   local.Origin,
			Machines: []fleet.Observation{sample.Observation},
		},
	}
	candidate := fleet.Candidate{
		RequestID:   req.RequestId,
		Profile:     profile,
		Inventory:   inv,
		Origin:      req.Origin,
		Destination: worker.Machine,
		Route:       evidence.Route,
	}
	candidate.Outputs = local.artifacts
	endpoint := ft.Endpoint{
		Worker:      worker,
		Observation: sample.Observation,
		Helper:      sample.Helper,
		Reach:       local.Reach,
		Local:       local.SSHHost == "",
		SSHHost:     local.SSHHost,
	}
	return fi.SiteWork{
		Deployment: record.Policy, BuildLimits: limits,
		Job: fi.Job{Binding: binding}, BuildBinding: evidence.BindingSHA256,
		Origin:          project.Origin,
		Resolution:      local.Resolution,
		Local:           local.Local,
		Candidate:       candidate,
		Endpoint:        endpoint,
		ReviewedOutputs: local.Reviewed,
	}, nil
}

func (h workerHost) publications(state WorkerState) sitePublication {
	return sitePublication{
		secretFile: h.secretFile,
		view:       h.authorizeView,
		tools:      h.releaseReader(state.StateDir), root: state.StateDir, read: state.record, local: h.local,
		startup: fi.StartupSources{
			Release: func(context.Context) (fi.RuntimeRelease, error) {
				var release fi.RuntimeRelease
				err := readWorkerRecord(state.StateDir, "release.json", &release)
				return release, err
			},
			Deployment: h.deployment,
		},
		runtime: func(ctx context.Context, commit string) (fi.Runtime, error) {
			return h.runtime(ctx, state.StateDir, commit)
		},
		journal: func(ctx context.Context, key ft.Key) (ft.OwnerEvidence, error) {
			live := h.ready.Load()
			if live == nil || live.Authority.Evidence == nil {
				return ft.OwnerEvidence{}, fi.ErrApprovalAbsent
			}
			return live.Authority.Evidence(ctx, key)
		},
		sample: func(ctx context.Context) (ft.WorkerIdentity, error) {
			live := h.ready.Load()
			if live == nil {
				return ft.WorkerIdentity{}, fi.ErrApprovalAbsent
			}
			return live.Authority.Identify(ctx)
		},
	}
}

// buildSite reopens the preparation evidence for passive receipt verification.
// Only the live grant path may evaluate or disclose. Calling the journal on a
// passive read would recursively request the same inventory.
func (s sitePublication) buildSite(ctx context.Context, req fi.BuildRequest, passive bool) (fi.SiteWork, error) {
	fence := req.Fence
	id := req.Scope.Request.GetRequestId()
	if id == "" || fence.GetRequestId() != id || fence.GetAttemptId() == "" {
		return fi.SiteWork{}, fi.ErrApprovalStale
	}
	if !passive {
		read, err := s.journal(ctx, ft.Key{RequestID: id, AttemptID: fence.AttemptId})
		if err != nil || !proto.Equal(read.Intent.Plan.Fence, fence) ||
			!proto.Equal(read.Intent.Grant.Request, req.Scope.Request) {
			return fi.SiteWork{}, fi.ErrApprovalStale
		}
		return s.current(ctx, read.Intent.Grant, req.Route)
	}
	return s.passiveBuild(ctx, req)
}

func (s sitePublication) passiveBuild(ctx context.Context, req fi.BuildRequest) (fi.SiteWork, error) {
	fence := req.Fence
	id := req.Scope.Request.GetRequestId()
	deployment, err := s.startup.Current(ctx)
	if err != nil {
		return fi.SiteWork{}, fmt.Errorf("read site approval: %w", err)
	}
	var saved siteReceipt
	if err = s.record(deployment, id, fence.AttemptId, fence.ManifestSha256).Read(&saved); err != nil {
		return fi.SiteWork{}, fmt.Errorf("read site approval: %w", err)
	}
	evidence := saved.Evidence
	if !saved.matches(req, deployment) {
		return fi.SiteWork{}, fi.ErrApprovalStale
	}
	record, err := s.read()
	if err != nil || !record.Binding.Matches(req.Scope.Builder) || !record.Deployment.Eligible {
		return fi.SiteWork{}, fi.ErrApprovalStale
	}
	site, err := s.projection(ctx, record, req.Scope.Request, evidence, saved.Selection)
	if err != nil {
		return fi.SiteWork{}, fmt.Errorf("read site approval: %w", err)
	}
	site, err = record.RestorePreparation(site, evidence, req.Scope.Request, saved.Fence)
	if err != nil {
		return fi.SiteWork{}, fmt.Errorf("read preparation: %w", err)
	}
	return site, nil
}

// The release, job and local deployment must independently allow every
// member. A promoted execution must also carry those exact object pins.
func (s sitePublication) buildLimits(
	ctx context.Context,
	project fi.Project,
	req *fv.FleetRequest,
	evidence fi.OccurrenceEvidence,
	local fi.Limits,
) (fi.Limits, error) {
	rule := fi.Rule{Limits: local}
	if project.CommonDir != "" {
		var err error
		rule, err = project.Select(req.Argv)
		if err != nil {
			return fi.Limits{}, fi.ErrApprovalStale
		}
	}
	if len(evidence.Tools) == 0 || s.tools.Release == nil || evidence.BindingSHA256 == "" {
		return fi.Limits{}, fi.ErrApprovalAbsent
	}
	manifest, err := s.tools.ReleasedTools(ctx, evidence.Deployment.Commit, req.Pins)
	if err != nil {
		return fi.Limits{}, fmt.Errorf("read disclosure: %w", err)
	}
	limits := rule.Limits
	limits.Tools = evidence.ToolLimits(manifest)
	if !manifest.Permitted(rule.Limits, limits, local) {
		return fi.Limits{}, fi.ErrApprovalStale
	}
	var approved []fi.ObjectPin
	for _, pin := range evidence.Scope.Objects {
		if pin.Use == fi.ToolMaterial {
			approved = append(approved, pin)
		}
	}
	if len(approved) > 0 {
		for i := range manifest.Members {
			manifest.Members[i].Commit = req.Pins.CodeRevision.GetCommit()
		}
		if !slices.Equal(approved, manifest.Members) {
			return fi.Limits{}, fi.ErrApprovalStale
		}
	}
	return limits, nil
}

func samePublicationGrant(live, grant ft.Grant) bool {
	return proto.Equal(live.Request, grant.Request) && proto.Equal(live.Board, grant.Board) &&
		proto.Equal(live.Ruling, grant.Ruling) &&
		proto.Equal(live.Lease, grant.Lease) &&
		proto.Equal(live.Attempt, grant.Attempt)
}

func (local localDeployment) matches(
	req *fv.FleetRequest,
	evidence fi.OccurrenceEvidence,
	worker fleet.Authority,
) bool {
	return local.Builder == evidence.Builder && local.Reach.Route == evidence.Route &&
		proto.Equal(local.Reach.Origin, req.Origin) && proto.Equal(local.Reach.Destination, worker.Machine) &&
		proto.Equal(local.Origin.Machine, req.Origin) && local.Authority.Name == local.Origin.Host &&
		proto.Equal(local.Authority.Machine, req.Origin) && local.Authority.Mapping == local.Origin.Mapping &&
		local.Authority.BootID == local.Origin.BootID
}

func (s sitePublication) measure(
	ctx context.Context,
	worker fleet.Authority,
	commit string,
	runner *fv.FleetComponent,
	local *fi.LocalPolicy,
) (ft.WorkerIdentity, error) {
	sample, err := s.sample(ctx)
	if err != nil || !proto.Equal(sample.Observation.Machine, worker.Machine) ||
		sample.Observation.BootID != worker.BootID ||
		sample.Observation.Mapping != worker.Mapping {
		return ft.WorkerIdentity{}, fi.ErrApprovalStale
	}
	runtime, err := s.runtime(ctx, commit)
	if err != nil || !proto.Equal(sample.Helper, runtime.Pins.Helper) ||
		!proto.Equal(sample.Runner, runtime.Pins.Runner) ||
		!proto.Equal(runner, sample.Runner) {
		return ft.WorkerIdentity{}, fi.ErrApprovalStale
	}
	local.Tool.Provisioner = runtime.Provisioner
	return sample, nil
}

func (saved *siteReceipt) matches(req fi.BuildRequest, deployment fi.DeploymentID) bool {
	evidence := saved.Evidence
	digest, err := fi.RequestSHA256(req.Scope.Request)
	return err == nil && evidence.RequestSHA256 == digest && evidence.RequestID == req.Scope.Request.GetRequestId() &&
		evidence.Deployment == deployment && evidence.BindingSHA256 == req.Scope.BindingSHA256 &&
		evidence.Route == req.Route && proto.Equal(saved.Fence, req.Fence) && evidence.Builder == req.Scope.Builder.Worker.Name &&
		evidence.Owner == req.Scope.Builder.Owner && evidence.Journal == req.Scope.Builder.Journal
}

func siteBinding(req *fv.FleetRequest, evidence fi.OccurrenceEvidence, project fi.Project) fleet.Binding {
	return fleet.Binding{
		RequestID:    req.RequestId,
		Arrived:      req.Arrived.AsTime(),
		Keys:         req.Keys,
		Argv:         req.Argv,
		Origin:       req.Origin,
		Files:        evidence.Files,
		Minimum:      evidence.Minimum,
		Submitted:    req.Submitted,
		Provenance:   req.Provenance,
		Prior:        req.Prior,
		Reproduces:   req.Reproduces,
		Runner:       req.Pins.Runner,
		Policy:       req.Pins.Policy,
		Capabilities: req.Pins.Capabilities,
		Checkout: fleet.Checkout{
			Host:       project.Origin.Name,
			BootID:     project.Origin.BootID,
			Mapping:    project.Origin.Mapping,
			Comparison: evidence.Comparison,
		},
		Selection: fleet.Selection{
			Repository:      project.Repository,
			CommonDir:       project.CommonDir,
			CodeCommit:      req.Pins.CodeRevision.GetCommit(),
			InstalledCommit: project.Release.Commit,
			RequiredSource:  project.Source,
			RequiredProfile: req.Pins.Profile,
			Edits:           evidence.Edits,
		},
	}
}

func approvedManifest(in ft.Intent, evidence fi.OccurrenceEvidence) bool {
	digest, err := ft.ManifestSHA256(in.Plan.Manifest)
	return err == nil && slices.Equal(in.Binding.Files, evidence.Files) &&
		digest == in.Plan.Fence.GetManifestSha256() &&
		proto.Equal(in.Plan.Manifest.Pins, in.Grant.Request.GetPins())
}

func (local localDeployment) selectedProject(record workerRecord, req *fv.FleetRequest) (fi.Project, error) {
	repo := req.Keys[0].GetRepository()
	if len(record.Policy.Projects) > 0 {
		project, err := record.Policy.Project(local.Authority, repo)
		if err != nil {
			return fi.Project{}, fmt.Errorf("worker project: %w", err)
		}
		return project, nil
	}
	project := fi.Project{Origin: local.Authority, Repository: repo, Source: req.Pins.Source}
	if project.Source == fv.FleetSource_FLEET_SOURCE_INSTALLED {
		project.Release.Commit = req.Pins.Declaration.GetCommit()
	}
	return project, nil
}

func (saved *siteReceipt) accepts(record workerRecord, read ft.OwnerEvidence, fence *wire.Fence, initial bool) bool {
	if record.Deployment.Scoped {
		if _, err := read.ActiveGrant(fence, saved.Evidence.Route); err != nil || read.Selection == nil {
			return false
		}
		// The journal pair must match the one accepted with this receipt on every use.
		if !saved.bound(read, initial) {
			return false
		}
		saved.Selection = read.Selection
		return true
	}
	intent := read.Intent
	return !intent.CancelRequested && proto.Equal(intent.Plan.Fence, fence) && intent.Route == saved.Evidence.Route &&
		intent.Grant.Ruling.GetRuling().GetDecision() == fv.FleetDecision_FLEET_DECISION_GRANT
}

func (s sitePublication) localSelection(
	ctx context.Context,
	record *workerRecord,
	req *fv.FleetRequest,
	evidence fi.OccurrenceEvidence,
	selected *ft.FixedSelection,
) (localDeployment, error) {
	if record.Deployment.Scoped {
		local, err := s.fixedLocal(ctx, *record, req, evidence, selected)
		if err == nil {
			record.Policy.Catalog = selected.Catalog
		}
		return local, err
	}
	if s.local == nil {
		return localDeployment{}, fi.ErrApprovalAbsent
	}
	return s.local(ctx, evidence.Deployment, proto.CloneOf(req), evidence.Route)
}
