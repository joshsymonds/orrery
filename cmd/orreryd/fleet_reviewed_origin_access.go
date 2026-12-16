package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// reviewedReopen is enginehost.ReopenReviewedBinding. The origin takes it as a field so its wiring can be tested with
// synthetic edges; production always installs the real function.
type reviewedReopen func(
	context.Context,
	enginehost.FleetInstallation,
	enginehost.FleetOrigins,
	enginehost.ReviewedPorts,
	[]byte,
	fleet.History,
	ft.Execution,
	ft.Access,
	string,
	ft.Builder,
) (*ft.ReviewedBinding, error)

// reviewedOrigin is the controller's verified origin authority for reviewed dispatch. It adds Access.Reviewed to the
// delegate's access only for an approved reviewed original. Every input it reads is independent of the dispatch: the
// deployment at use, the approved original stored under that deployment, the trusted work binding and the saved job.
// It never reads a transfer manifest or journal, so nothing it decides depends on a later stage.
type reviewedOrigin struct {
	// live, when set, resolves the origin of the generation current now. authorize calls it once per dispatch, so every
	// read of that dispatch comes from one generation. A nil result means that generation has no occurrence store.
	live func() *reviewedOrigin
	// deployment is the full DeploymentID at use, refused unless its policy is the accepted one.
	deployment func(context.Context) (fi.DeploymentID, error)
	// approved reads the saved original and its verified history under the deployment.
	approved func(context.Context, fi.DeploymentID, string) (originalJob, fleet.History, error)
	// binding is the trusted work binding of the request, read from the installed release.
	binding func(context.Context, string) (fleet.Binding, error)
	// authority is the installation, origins and reviewed ports the reopen verifies against.
	authority func(fi.DeploymentID, *fv.FleetRequest) (enginehost.FleetInstallation, enginehost.FleetOrigins, enginehost.ReviewedPorts)
	builder   ft.BindingBuilder
	reopen    reviewedReopen
}

// authorize returns access unchanged for ordinary work. For a reviewed original it reopens the approved binding and returns
// access carrying the permission derived from that binding. Any failure refuses the grant, so no access leaves.
//
// An original that cannot be read or classified is treated as ordinary: the reviewed dispatch then finds no permission
// on access and refuses, so the failure stays closed.
func (r *reviewedOrigin) authorize(
	ctx context.Context,
	grant ft.Grant,
	route fleet.Route,
	access ft.Access,
) (ft.Access, error) {
	id := grant.Request.GetRequestId()
	if r == nil || id == "" {
		return access, nil
	}
	if r.live != nil {
		if r = r.live(); r == nil {
			return access, nil
		}
	}
	deployment, saved, history, reviewed := r.readReviewed(ctx, id)
	if !reviewed {
		return access, nil
	}
	// The original is reviewed: from here every failure refuses the grant.
	install, origins, ports := r.authority(deployment, history.Request)
	binding, err := r.binding(ctx, id)
	if err != nil {
		return ft.Access{}, fmt.Errorf("read trusted work binding: %w", err)
	}
	builder, err := r.builder(ctx, binding)
	if err != nil {
		return ft.Access{}, fmt.Errorf("reviewed builder: %w", err)
	}
	if builder == nil {
		return ft.Access{}, enginehost.ErrReviewedAuthority
	}
	exec := ft.Execution{Grant: grant, Binding: binding, Route: route, Source: saved.Job.Occurrence.Source}
	reopened, err := r.reopen(
		ctx, install, origins, ports, saved.Original, history, exec, access, deployment.Generation, builder,
	)
	if err != nil {
		return ft.Access{}, fmt.Errorf("reopen reviewed origin: %w", err)
	}
	if reopened == nil {
		return ft.Access{}, enginehost.ErrReviewedAuthority
	}
	permission, err := reviewedPermissionOf(reopened)
	if err != nil {
		return ft.Access{}, err
	}
	fence := &wire.Fence{RequestId: id, AttemptId: grant.Attempt.GetRecordId()}
	if err = reopened.Authorize(grant, fence, &permission); err != nil {
		return ft.Access{}, fmt.Errorf("authorize reviewed origin: %w", err)
	}
	bound := permission
	access.Reviewed = &permission
	access.Policy.Reviewed = reopened
	access.Policy.ReviewedPermission = &bound
	return access, nil
}

// readReviewed reads the saved original of id under the current deployment. It reports false when the deployment or the
// original cannot be read, or when the original is ordinary; the caller then leaves the access unchanged.
func (r *reviewedOrigin) readReviewed(
	ctx context.Context,
	id string,
) (fi.DeploymentID, originalJob, fleet.History, bool) {
	deployment, err := r.deployment(ctx)
	if err != nil {
		return fi.DeploymentID{}, originalJob{}, fleet.History{}, false
	}
	saved, history, err := r.approved(ctx, deployment, id)
	if err != nil || !reviewedJSON(saved.Original) {
		return fi.DeploymentID{}, originalJob{}, fleet.History{}, false
	}
	return deployment, saved, history, true
}

// reviewedPermissionOf derives the permission the destination-independent controller side may present for binding. Each
// field is a commitment of the binding, so the permission matches it exactly and depends on nothing else.
func reviewedPermissionOf(b *ft.ReviewedBinding) (ft.ReviewedPermission, error) {
	commit, err := b.Commitment()
	if err != nil {
		return ft.ReviewedPermission{}, fmt.Errorf("commit reviewed binding: %w", err)
	}
	outputs, err := ft.ReviewedOutputsDigest(b.Outputs)
	if err != nil {
		return ft.ReviewedPermission{}, fmt.Errorf("reviewed outputs: %w", err)
	}
	return ft.ReviewedPermission{
		Transfer:   commit,
		Proof:      b.Proof,
		Deployment: b.Deployment,
		Tool:       b.Tool,
		Candidate:  b.Candidate,
		Request:    b.Request.RequestID,
		Attempt:    b.Request.AttemptID,
		Reporter:   b.Reporter,
		Selection:  b.Selection,
		Outputs:    outputs,
	}, nil
}

// reviewedJSON classifies an original by the identity member the producer writes for reviewed work, the same probe the
// reopen applies. The reopen repeats the full verification, so a reviewed original is never admitted on this probe alone.
func reviewedJSON(data []byte) bool {
	var probe struct {
		Identity json.RawMessage `json:"identity"`
	}
	return json.Unmarshal(data, &probe) == nil && len(probe.Identity) > 0
}

// verifiedReviewedOrigin wires the production origin of the installed services. The occurrence store is read from the
// generation current at each dispatch, not from the one Configure saw: a cold start has none until a verified generation
// is published. It is nil only when no builder is wired, and then reviewed dispatch finds no permission and refuses.
func (s InstalledServices) verifiedReviewedOrigin(source ft.BindingBuilder) *reviewedOrigin {
	if source == nil {
		return nil
	}
	return &reviewedOrigin{
		live: func() *reviewedOrigin { return s.generation().reviewedOriginOf(source) },
	}
}

// reviewedOriginOf is the origin of this generation. It is nil when the generation has no occurrence store.
func (s InstalledServices) reviewedOriginOf(source ft.BindingBuilder) *reviewedOrigin {
	jobs := s.Work.jobs
	if jobs == nil || source == nil {
		return nil
	}
	reader := releaseReader{ReleasePolicy: s.Work, runtime: s.verify}
	return &reviewedOrigin{
		deployment: jobs.currentDeployment,
		approved:   jobs.approvedOriginal,
		binding: func(ctx context.Context, id string) (fleet.Binding, error) {
			_, work, err := reader.work(ctx, id)
			return work.Binding, err
		},
		authority: jobs.reviewedAuthority,
		builder:   source,
		reopen:    enginehost.ReopenReviewedBinding,
	}
}

// currentDeployment is the deployment at use. A generation whose policy is not the accepted one is stale.
func (s occurrenceStore) currentDeployment(ctx context.Context) (fi.DeploymentID, error) {
	current, err := s.startup.Current(ctx)
	if err != nil || current.PolicySHA256 != s.readers.accepted.PolicySHA256 {
		return fi.DeploymentID{}, fi.ErrApprovalStale
	}
	return current, nil
}

// reviewedAuthority is the installation, origins and ports a reviewed reopen verifies against for req under deployment.
func (s occurrenceStore) reviewedAuthority(
	deployment fi.DeploymentID,
	req *fv.FleetRequest,
) (enginehost.FleetInstallation, enginehost.FleetOrigins, enginehost.ReviewedPorts) {
	origins := s.reviewedOrigins(deployment, req)
	return s.readers.state.FleetInstallation, origins, s.readers.state.Reviewed.readyPorts(origins)
}
