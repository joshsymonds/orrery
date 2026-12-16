package fleetinstall

import (
	"context"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleettransport"
)

// ReviewedApproval carries the two approval artifacts of one reviewed grant as
// an upstream producer supplies them: the canonical ReviewedScope projection and
// the canonical TransferOccurrence transcript. Both are untrusted bytes. They
// yield permission only after ReviewedScopeVerifier and TransferVerifier check
// them against this destination's own sources.
type ReviewedApproval struct {
	Projection []byte
	Transfer   []byte
}

// ReviewedApprovals reports the approval for one grant on one route. A nil
// approval with a nil error means ordinary work.
type ReviewedApprovals func(context.Context, fleettransport.Grant, fleet.Route) (*ReviewedApproval, error)

// ReviewedAuthority exposes a verified reviewed permission through the
// destination's Site.Current, the Authority that DestinationAuthority.current
// consults. Site answers for the installation and route only; it never derives
// reviewed permission, so a permission it reports is refused.
type ReviewedAuthority struct {
	Site      fleettransport.Authority
	Approvals ReviewedApprovals
	Scope     ReviewedScopeVerifier
	Transfers TransferVerifier
}

var _ fleettransport.Authority = ReviewedAuthority{}

// Current returns Site's access unchanged for ordinary work. With an approval,
// it adds the permission derived from both verified artifacts, and refuses any
// approval that does not verify. The owner's final reviewed deny is unaffected.
func (a ReviewedAuthority) Current(
	ctx context.Context, grant fleettransport.Grant, route fleet.Route,
) (fleettransport.Access, error) {
	if Missing(a.Site) || a.Approvals == nil {
		return fleettransport.Access{}, ErrApprovalAbsent
	}
	access, err := a.Site.Current(ctx, grant, route)
	if err != nil {
		return fleettransport.Access{}, err
	}
	if access.Reviewed != nil {
		return fleettransport.Access{}, fleettransport.ErrReviewedPermission
	}
	approval, err := a.Approvals(ctx, grant, route)
	if err != nil {
		return fleettransport.Access{}, err
	}
	if approval == nil {
		return access, nil
	}
	permission, err := a.permission(ctx, *approval, grant, route, access)
	if err != nil {
		return fleettransport.Access{}, err
	}
	access.Reviewed = &permission
	return access, nil
}

func (a ReviewedAuthority) permission(
	ctx context.Context,
	approval ReviewedApproval,
	grant fleettransport.Grant,
	route fleet.Route,
	access fleettransport.Access,
) (fleettransport.ReviewedPermission, error) {
	scope, err := a.Scope.Verify(ctx, approval.Projection)
	if err != nil {
		return fleettransport.ReviewedPermission{}, err
	}
	projection, err := scope.Projection()
	if err != nil {
		return fleettransport.ReviewedPermission{}, err
	}
	if err := bindLive(projection, grant, route, access); err != nil {
		return fleettransport.ReviewedPermission{}, err
	}
	transfer, err := a.Transfers.Verify(ctx, approval.Transfer)
	if err != nil {
		return fleettransport.ReviewedPermission{}, err
	}
	return scope.Permission(transfer)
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
