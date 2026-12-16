package fleetinstall

import (
	"context"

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
	permission, err := a.permission(ctx, *approval)
	if err != nil {
		return fleettransport.Access{}, err
	}
	access.Reviewed = &permission
	return access, nil
}

func (a ReviewedAuthority) permission(
	ctx context.Context, approval ReviewedApproval,
) (fleettransport.ReviewedPermission, error) {
	scope, err := a.Scope.Verify(ctx, approval.Projection)
	if err != nil {
		return fleettransport.ReviewedPermission{}, err
	}
	transfer, err := a.Transfers.Verify(ctx, approval.Transfer)
	if err != nil {
		return fleettransport.ReviewedPermission{}, err
	}
	return scope.Permission(transfer)
}
