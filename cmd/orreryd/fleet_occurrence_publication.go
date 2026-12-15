package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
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
	readers  *productionReaders
	startup  fi.StartupSources
	original []byte
}

func (s occurrenceStore) record(d fi.DeploymentID, id string) (fi.ApprovalRecord, error) {
	key, err := json.Marshal([]any{fi.ApprovalProtocol, d, id})
	if err != nil {
		return fi.ApprovalRecord{}, fmt.Errorf("encode occurrence key: %w", err)
	}
	return fi.ApprovalRecord{Root: s.readers.root, Key: fmt.Sprintf("%x", sha256.Sum256(key))}, nil
}

func (s occurrenceStore) Publish(
	ctx context.Context,
	d fi.DeploymentID,
	req *fv.FleetRequest,
	job approvedOccurrence,
) error {
	current, err := s.startup.Current(ctx)
	if err != nil || current != d || len(s.original) == 0 || job.Fence != nil || req.GetRequestId() == "" ||
		job.PolicySHA256 != d.PolicySHA256 {
		return fi.ErrApprovalStale
	}
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != job.RequestSHA256 {
		return fi.ErrApprovalStale
	}
	record, err := s.record(d, req.RequestId)
	if err != nil {
		return err
	}
	return record.Publish(ctx, originalJob{d, data, s.original, job})
}

func (s occurrenceStore) Read(
	ctx context.Context,
	d fi.DeploymentID,
	id string,
) (*fv.FleetRequest, approvedOccurrence, error) {
	var saved originalJob
	record, err := s.record(d, id)
	if err != nil {
		return nil, approvedOccurrence{}, err
	}
	if err = record.Read(&saved); err != nil {
		return nil, approvedOccurrence{}, err
	}
	history, err := s.readers.state.Store.ReadFleetHistory(ctx, id)
	req := history.Request
	if err != nil || req.GetRequestId() != id || saved.Deployment != d || history.ValidateLinks() != nil {
		return nil, approvedOccurrence{}, fi.ErrApprovalStale
	}
	digest, err := fi.RequestSHA256(req)
	if err != nil || digest != saved.Job.RequestSHA256 || digest != fmt.Sprintf("%x", sha256.Sum256(saved.Request)) ||
		saved.Job.PolicySHA256 != d.PolicySHA256 ||
		saved.Job.Fence != nil {
		return nil, approvedOccurrence{}, fi.ErrApprovalStale
	}
	if err = enginehost.VerifyFleetOriginal(
		ctx,
		s.readers.state.FleetInstallation,
		saved.Original,
		history,
	); err != nil {
		return nil, approvedOccurrence{}, fmt.Errorf("reopen original producer: %w", err)
	}
	current, err := s.startup.Current(ctx)
	if err != nil || current != d || current.PolicySHA256 != s.readers.accepted.PolicySHA256 {
		return nil, approvedOccurrence{}, fi.ErrApprovalStale
	}
	return req, saved.Job, nil
}

func (s occurrenceStore) issue(ctx context.Context, b fleet.Binding, req *fv.FleetRequest, original []byte) error {
	d, err := s.startup.Current(ctx)
	if err != nil {
		return fmt.Errorf("read job generation: %w", err)
	}
	p := s.readers
	policy, err := p.policy(ctx, d.Commit)
	if err != nil || d.PolicySHA256 != p.accepted.PolicySHA256 {
		return fi.ErrApprovalStale
	}
	origin, host, err := p.origin(ctx, b.Checkout.Host)
	if err != nil {
		return err
	}
	work, err := policy.Resolve(ctx, origin, fi.Job{Binding: b}, fleet.OnOrigin(host), req)
	if err != nil {
		return fmt.Errorf("authorize original job: %w", err)
	}
	source, err := enginehost.FleetOccurrenceSource(ctx, host, b, work.Profile)
	if err != nil {
		return fmt.Errorf("check submission workspace: %w", err)
	}
	digest, err := fi.RequestSHA256(req)
	if err != nil {
		return err
	}
	job := approvedOccurrence{RequestSHA256: digest, PolicySHA256: d.PolicySHA256, Occurrence: Occurrence{
		Checkout: b.Checkout, Edits: b.Selection.Edits, Minimum: b.Minimum, Files: b.Files,
		Source: ft.SourceInputs{BaseCommit: source.BaseCommit}, Limits: work.Rule.Limits,
	}}
	if work.Rule.Profile != "" {
		job.Builder, job.Route, err = s.builder(policy, work)
		if err != nil {
			return err
		}
	}
	s.original = original
	return s.Publish(ctx, d, req, job)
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
		tool := site.Local.Tool
		if !ok || !site.Measurement.Eligible || !completeTools(fixed) || !fixed.Builder.Matches(peer) ||
			tool.Entry != work.Request.Pins.ToolEntry || tool.LockSHA256 != work.Request.Pins.LockSha256 ||
			!proto.Equal(tool.Runner, work.Binding.Runner) || tool.TrustDomain == "" {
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
	d, err := s.startup.Current(ctx)
	if err != nil {
		return approvedOccurrence{}, fmt.Errorf("current job generation: %w", err)
	}
	original, job, err := s.Read(ctx, d, req.GetRequestId())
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
	return fi.ApprovalPorts{
		Startup: s.startup, Jobs: s, Binding: fixed.Peer.Binding,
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
			scope := work.Scope
			if preparing && work.Preparing {
				// Publication under this grant must not change its own approval.
				scope.Objects = slices.DeleteFunc(
					slices.Clone(scope.Objects),
					func(pin fi.ObjectPin) bool { return pin.Use == fi.ToolMaterial },
				)
			}
			return scope, nil
		},
	}, nil
}

func (s InstalledServices) approveAndStage(ctx context.Context, in ft.Intent, access ft.Access) error {
	jobs := s.Work.jobs
	host := access.Endpoint.Worker
	if jobs != nil && host.LaunchedClass == "" {
		reader := releaseReader{ReleasePolicy: s.Work, runtime: s.verify}
		_, work, err := reader.work(ctx, in.Binding.RequestID)
		if err != nil {
			return err
		}
		if err = jobs.send(ctx, s, work, host, in); err != nil {
			return err
		}
	}
	return s.stageTools(ctx, in, access)
}

func (s occurrenceStore) send(
	ctx context.Context,
	service InstalledServices,
	work fi.Work,
	host fleet.Authority,
	in ft.Intent,
) error {
	ports, err := s.ports(work, host, in.Plan.Manifest.GetTool() == nil)
	if err != nil {
		return err
	}
	d, err := s.startup.Current(ctx)
	if err != nil {
		return fmt.Errorf("deployment before disclosure: %w", err)
	}
	peer := s.readers.fixed[host.Name].Peer
	relay := s.readers.state.Relay
	if relay == nil {
		return fi.ErrApprovalAbsent
	}
	ports.Connection = relay.Worker(peer).Approvals(ctx)
	ports.Intent = func(call context.Context, key ft.Key) (ft.Intent, error) {
		live, readErr := service.Work.Intent(call, in.Plan.Fence)
		history, historyErr := service.Work.Store.ReadFleetHistory(call, key.RequestID)
		if readErr != nil || historyErr != nil || history.ValidateLinks() != nil || live.Route != in.Route ||
			!sameInstalledBinding(live.Binding, work.Binding) ||
			!proto.Equal(history.Request, work.Request) {
			return ft.Intent{}, fi.ErrApprovalStale
		}
		owner, _ := store.FleetOwner(history)
		if !ft.MatchesGrant(in.Plan.Fence, ft.GrantAt(history, owner)) {
			return ft.Intent{}, fi.ErrApprovalStale
		}
		return live, nil
	}
	return ports.Send(ctx, d, in.Plan.Fence)
}
