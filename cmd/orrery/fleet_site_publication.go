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
	root    string
	startup fi.StartupSources
	read    func() (workerRecord, error)
	runtime fi.VerifyRuntime
	journal ft.EvidenceSource
	sample  func(context.Context) (ft.WorkerIdentity, error)
	local   func(context.Context, fi.DeploymentID, *fv.FleetRequest, fleet.Route) (localDeployment, error)
}

type siteReceipt struct {
	Evidence fi.OccurrenceEvidence
	Fence    *wire.Fence
}

func (s sitePublication) record(d fi.DeploymentID, id, attempt, manifest string) fi.ApprovalRecord {
	data := fmt.Appendf(nil, "%q", []string{fi.ApprovalProtocol, d.Generation, d.PolicySHA256, id, attempt, manifest})
	return fi.ApprovalRecord{Root: s.root, Key: fmt.Sprintf("%x", sha256.Sum256(data))}
}

func (s sitePublication) accept(
	ctx context.Context,
	peer fi.FixedBinding,
	e fi.OccurrenceEvidence,
	f *wire.Fence,
) error {
	receipt := siteReceipt{e, f}
	work, grant, err := s.reconstruct(ctx, peer, receipt)
	if err != nil {
		return err
	}
	// Apply the very same installation and policy checks as later use before
	// publishing the acknowledgement. Persist only scoped evidence.
	check := fi.Site{ReadGrant: func(context.Context, ft.Grant, fleet.Route) (fi.SiteWork, error) { return work, nil }}
	if _, err = check.Current(ctx, grant, e.Route); err != nil {
		return fmt.Errorf("check local approval: %w", err)
	}
	return s.record(e.Deployment, e.RequestID, f.GetAttemptId(), f.GetManifestSha256()).Publish(ctx, receipt)
}

func (s sitePublication) current(ctx context.Context, grant ft.Grant, route fleet.Route) (fi.SiteWork, error) {
	d, err := s.startup.Current(ctx)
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
	if err = s.record(d, id, attempt, liveRead.Intent.Plan.Fence.GetManifestSha256()).Read(&receipt); err != nil {
		return fi.SiteWork{}, err
	}
	record, err := s.read()
	if err != nil || receipt.Evidence.Route != route || !ft.MatchesGrant(receipt.Fence, grant) {
		return fi.SiteWork{}, fi.ErrApprovalStale
	}
	work, live, err := s.reconstruct(ctx, record.Binding, receipt)
	if err != nil {
		return fi.SiteWork{}, err
	}
	if !proto.Equal(live.Request, grant.Request) || !proto.Equal(live.Board, grant.Board) ||
		!proto.Equal(live.Ruling, grant.Ruling) ||
		!proto.Equal(live.Lease, grant.Lease) ||
		!proto.Equal(live.Attempt, grant.Attempt) {
		return fi.SiteWork{}, fi.ErrApprovalStale
	}
	return work, nil
}

func (s sitePublication) reconstruct(
	ctx context.Context,
	peer fi.FixedBinding,
	r siteReceipt,
) (fi.SiteWork, ft.Grant, error) {
	var intent ft.Intent
	record, err := s.read()
	if err != nil || !record.Binding.Matches(peer) || !record.Deployment.Eligible || s.journal == nil ||
		s.local == nil ||
		s.sample == nil ||
		s.runtime == nil {
		return fi.SiteWork{}, ft.Grant{}, fi.ErrApprovalAbsent
	}
	ports := fi.SiteApprovals{Startup: s.startup, Binding: record.Binding,
		Current: func(call context.Context, f *wire.Fence) (ft.Grant, string, error) {
			read, readErr := s.journal(call, ft.Key{RequestID: f.GetRequestId(), AttemptID: f.GetAttemptId()})
			intent = read.Intent
			if readErr != nil || intent.CancelRequested || !proto.Equal(intent.Plan.Fence, f) ||
				intent.Route != r.Evidence.Route ||
				intent.Grant.Ruling.GetRuling().GetDecision() != fv.FleetDecision_FLEET_DECISION_GRANT {
				return ft.Grant{}, "", fi.ErrApprovalStale
			}
			return intent.Grant, read.ApprovalDigest, nil
		},
		Local: func(call context.Context, e fi.OccurrenceEvidence) (fi.SiteWork, error) {
			return s.derive(call, record, intent, e)
		},
	}
	work, err := ports.Reconstruct(ctx, peer, r.Evidence, r.Fence)
	if err != nil {
		return fi.SiteWork{}, ft.Grant{}, fmt.Errorf("reconstruct fixed approval: %w", err)
	}
	d, err := s.startup.Current(ctx)
	if err != nil || d != r.Evidence.Deployment {
		return fi.SiteWork{}, ft.Grant{}, fi.ErrApprovalStale
	}
	return work, intent.Grant, nil
}

func (s sitePublication) derive(
	ctx context.Context,
	record workerRecord,
	in ft.Intent,
	e fi.OccurrenceEvidence,
) (fi.SiteWork, error) {
	req := in.Grant.Request
	if len(req.GetKeys()) == 0 || req.Pins == nil || in.Plan.Manifest == nil {
		return fi.SiteWork{}, fi.ErrApprovalAbsent
	}
	local, err := s.local(ctx, e.Deployment, proto.CloneOf(req), e.Route)
	worker := record.Binding.Worker
	if err != nil || local.Builder != e.Builder || local.Reach.Route != e.Route ||
		!proto.Equal(
			local.Reach.Origin,
			req.Origin,
		) || !proto.Equal(local.Reach.Destination, worker.Machine) || !proto.Equal(local.Origin.Machine, req.Origin) {
		return fi.SiteWork{}, fi.ErrApprovalStale
	}
	repo := req.Keys[0].GetRepository()
	if local.Authority.Name != local.Origin.Host || !proto.Equal(local.Authority.Machine, req.Origin) ||
		local.Authority.Mapping != local.Origin.Mapping ||
		local.Authority.BootID != local.Origin.BootID {
		return fi.SiteWork{}, fi.ErrApprovalStale
	}
	project, err := record.Policy.Project(local.Authority, repo)
	if err != nil {
		return fi.SiteWork{}, fmt.Errorf("worker project: %w", err)
	}
	b := fleet.Binding{
		RequestID:    req.RequestId,
		Arrived:      req.Arrived.AsTime(),
		Keys:         req.Keys,
		Argv:         req.Argv,
		Origin:       req.Origin,
		Files:        in.Binding.Files,
		Minimum:      e.Minimum,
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
			Comparison: e.Comparison,
		},
		Selection: fleet.Selection{
			Repository:      repo,
			CommonDir:       project.CommonDir,
			CodeCommit:      req.Pins.CodeRevision.GetCommit(),
			InstalledCommit: project.Release.Commit,
			RequiredSource:  project.Source,
			RequiredProfile: req.Pins.Profile,
			Edits:           e.Edits,
		},
	}
	fresh, profile, err := local.Resolution.BindApprovedProfile(b)
	if err != nil || !proto.Equal(fresh, req) {
		return fi.SiteWork{}, fi.ErrApprovalStale
	}
	profile.Toolchain.LockSHA256 = req.Pins.LockSha256
	sample, err := s.sample(ctx)
	if err != nil || !proto.Equal(sample.Observation.Machine, worker.Machine) ||
		sample.Observation.BootID != worker.BootID ||
		sample.Observation.Mapping != worker.Mapping {
		return fi.SiteWork{}, fi.ErrApprovalStale
	}
	runtime, err := s.runtime(ctx, e.Deployment.Commit)
	if err != nil || !proto.Equal(sample.Helper, runtime.Pins.Helper) ||
		!proto.Equal(sample.Runner, runtime.Pins.Runner) ||
		!proto.Equal(req.Pins.Runner, sample.Runner) {
		return fi.SiteWork{}, fi.ErrApprovalStale
	}
	local.Local.Tool.Provisioner = runtime.Provisioner
	job := fi.Job{Binding: b, ClosureSHA256: in.Plan.Manifest.Tool.GetClosureSha256()}
	if in.Plan.Manifest.Tool == nil {
		input := in.Plan.Manifest.InstalledTreeSha256
		plan, planErr := ft.PreparationPlan(in.Grant, input)
		if planErr != nil || !proto.Equal(plan.Fence, in.Plan.Fence) || !proto.Equal(plan.Manifest, in.Plan.Manifest) ||
			e.Builder != worker.Name {
			return fi.SiteWork{}, fi.ErrApprovalStale
		}
		job.PreparationInput = input
	} else if job.ClosureSHA256 == "" || !slices.ContainsFunc(e.Scope.Objects, func(p fi.ObjectPin) bool { return p.Use == fi.ToolMaterial }) {
		return fi.SiteWork{}, fi.ErrApprovalAbsent
	}
	inv := fleet.Inventory{
		Hosts:     []fleet.Authority{project.Origin, worker},
		Routes:    []fleet.Reach{local.Reach},
		Classes:   local.Classes,
		Known:     record.Policy.Catalog,
		Policy:    b.Policy,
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
		Route:       e.Route,
		DeviceIDs:   in.Grant.Lease.GetLease().GetDeviceIds(),
	}
	endpoint := ft.Endpoint{
		Worker:      worker,
		Observation: sample.Observation,
		Helper:      sample.Helper,
		Reach:       local.Reach,
		Local:       local.SSHHost == "",
		SSHHost:     local.SSHHost,
	}
	return fi.SiteWork{
		Deployment: record.Policy,
		Job:        job,
		Origin:     project.Origin,
		Resolution: local.Resolution,
		Local:      local.Local,
		Candidate:  candidate,
		Endpoint:   endpoint,
	}, nil
}

func (h workerHost) publications(state WorkerState) sitePublication {
	return sitePublication{
		root: state.StateDir, read: state.record, local: h.local,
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
