package fleetinstall

import (
	"context"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// ReviewedApproval carries the two approval artifacts of one reviewed grant as
// an upstream producer supplies them: the canonical ReviewedScope projection and
// the canonical TransferOccurrence transcript. Both are untrusted bytes. They
// yield permission only after ReviewedScopeVerifier and TransferVerifier check
// them against this destination's own sources.
//
// Binding is optional. A nil binding yields the permission alone. A present
// binding is authorized against that verified permission and the live grant and
// fence before Access carries it as Policy.Reviewed. A binding never yields
// permission by itself.
type ReviewedApproval struct {
	Projection []byte
	Transfer   []byte
	Binding    *fleettransport.ReviewedBinding
}

// ReviewedApprovals reports the approval for one grant on one route. A nil
// approval with a nil error means ordinary work.
type ReviewedApprovals func(context.Context, fleettransport.Grant, fleet.Route) (*ReviewedApproval, error)

// ReviewedSources are the independent inputs Site.Current consults after its own
// destination, local work and policy checks. A Site without ReviewedSources does
// ordinary work only; the owner's final reviewed deny is unaffected.
type ReviewedSources struct {
	Approvals ReviewedApprovals
	Scope     ReviewedScopeVerifier
	Transfers TransferVerifier
}

// Apply returns access unchanged for ordinary work. With an approval, it adds
// the permission derived from both verified artifacts, bound to this grant,
// route and destination, and refuses any approval that does not verify. With an
// approval binding, the binding must also authorize against that permission and
// the live grant and fence and lie within the released ceiling in
// access.Policy.ReviewedOutputs; only then does Access carry it with its permission.
func (r ReviewedSources) Apply(
	ctx context.Context, grant fleettransport.Grant, route fleet.Route, access fleettransport.Access,
) (fleettransport.Access, error) {
	if r.Approvals == nil {
		return fleettransport.Access{}, ErrApprovalAbsent
	}
	if access.Reviewed != nil || access.Policy.Reviewed != nil || access.Policy.ReviewedPermission != nil {
		return fleettransport.Access{}, fleettransport.ErrReviewedPermission
	}
	approval, err := r.Approvals(ctx, grant, route)
	if err != nil {
		return fleettransport.Access{}, err
	}
	if approval == nil {
		return access, nil
	}
	permission, fence, err := r.permission(ctx, *approval, grant, route, access)
	if err != nil {
		return fleettransport.Access{}, err
	}
	if approval.Binding != nil {
		if err = approval.Binding.Authorize(grant, fence, &permission); err != nil {
			return fleettransport.Access{}, fmt.Errorf("authorize reviewed binding: %w", err)
		}
		// The released ceiling is read from the current release on every use. It only restricts this binding.
		if err = ReviewedWithin(access.Policy.ReviewedOutputs, approval.Binding.Outputs); err != nil {
			return fleettransport.Access{}, fmt.Errorf("reviewed binding beyond released ceiling: %w", err)
		}
		bound := permission
		access.Policy.Reviewed = cloneBinding(approval.Binding)
		access.Policy.ReviewedPermission = &bound
	}
	access.Reviewed = &permission
	return access, nil
}

// permission derives the permission and returns the live fence it is bound to.
// The fence is the command's, already matched to the grant by bindLive.
func (r ReviewedSources) permission(
	ctx context.Context,
	approval ReviewedApproval,
	grant fleettransport.Grant,
	route fleet.Route,
	access fleettransport.Access,
) (fleettransport.ReviewedPermission, *wire.Fence, error) {
	scope, err := r.Scope.Verify(ctx, approval.Projection)
	if err != nil {
		return fleettransport.ReviewedPermission{}, nil, err
	}
	projection, err := scope.Projection()
	if err != nil {
		return fleettransport.ReviewedPermission{}, nil, err
	}
	err = bindLive(projection, grant, route, access)
	if err != nil {
		return fleettransport.ReviewedPermission{}, nil, err
	}
	transfer, err := r.Transfers.Verify(ctx, approval.Transfer)
	if err != nil {
		return fleettransport.ReviewedPermission{}, nil, err
	}
	permission, err := scope.Permission(transfer)
	if err != nil {
		return fleettransport.ReviewedPermission{}, nil, err
	}
	return permission, projection.Command.Fence, nil
}

// bindLive refuses an approval that names another grant, route, request, pins,
// origin, argv, attempt or destination than the live Access serves. Scope
// verification proves only that the approval matches its own journal row, so
// an approval valid for another grant would otherwise be accepted here.
func bindLive(
	scope ReviewedScope,
	grant fleettransport.Grant,
	route fleet.Route,
	access fleettransport.Access,
) error {
	digest, err := RequestSHA256(grant.Request)
	if err != nil {
		return ErrApprovalStale
	}
	cmd := scope.Command
	if cmd.Route != route || digest != cmd.RequestSHA256 || !fleettransport.MatchesGrant(cmd.Fence, grant) ||
		!proto.Equal(grant.Request.Pins, cmd.Pins) || !proto.Equal(grant.Request.Origin, cmd.Origin) ||
		!slices.Equal(grant.Request.Argv, cmd.Argv) ||
		!proto.Equal(cmd.Installation.Destination, access.Candidate.Destination) {
		return ErrApprovalStale
	}
	return nil
}
