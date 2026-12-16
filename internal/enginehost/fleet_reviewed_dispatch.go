package enginehost

import (
	"context"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// reviewedFresh requires the selector that fresh resolution opened to be the one the invocation carries. Ordinary work has
// neither. A reviewed invocation without an opened, authorized selector is missing material; a selector that differs from
// the invocation is substituted. Either refusal happens before any checkpoint, grant consumption or start.
func reviewedFresh(inv FleetInvocation, fresh FleetProvenance) error {
	switch {
	case inv.reviewed == nil && fresh.reviewed == nil:
		return nil
	case inv.reviewed == nil:
		return ErrReviewedSubstitution
	case fresh.reviewed == nil || !fresh.reviewed.authorized():
		return ErrReviewedAuthority
	case fresh.reviewed.Identity != inv.reviewed.Identity || !sameLaunch(fresh.reviewed.Launch, inv.reviewed.Launch):
		return ErrReviewedSubstitution
	}
	return nil
}

// reviewedBinding reopens the grant and route through the independently approved Site and returns the binding it carries,
// only when that binding is exactly the approved one for this grant, attempt, reviewed revision, candidate, approved outputs,
// proof generation and request. It builds neither the binding nor the permission. Ordinary work never reaches it.
func (d *fleetDispatch) reviewedBinding(
	ctx context.Context,
	run FleetRun,
	grant ft.Grant,
	fresh FleetProvenance,
	route fleet.Route,
) (*ft.ReviewedBinding, error) {
	sel := fresh.reviewed
	if sel == nil {
		return nil, nil
	}
	use := run.Reservation.Use
	if err := reviewedMatches(*sel, use, run.Binding.Argv); err != nil {
		return nil, err
	}
	access, err := d.ports.Site.Current(ctx, grant, route)
	if err != nil {
		return nil, fmt.Errorf("reopen reviewed access: %w", err)
	}
	binding, permission := access.Policy.Reviewed, access.Reviewed
	if binding == nil || permission == nil || access.Policy.ReviewedPermission == nil ||
		*access.Policy.ReviewedPermission != *permission {
		return nil, ft.ErrReviewedPermission
	}
	fence := &wire.Fence{RequestId: use.Attempt.RequestID, AttemptId: use.Attempt.AttemptID}
	if err = binding.Authorize(grant, fence, permission); err != nil {
		return nil, fmt.Errorf("authorize reviewed binding: %w", err)
	}
	if err = matchReviewedBinding(*sel, binding); err != nil {
		return nil, err
	}
	return binding, nil
}

// matchReviewedBinding compares the approved binding with the reopened reservation. The permission's own match is not
// enough: the binding must also name the selector's proof generation, candidate and reviewed revision, and the reservation's
// approved outputs.
func matchReviewedBinding(sel ReviewedSelector, binding *ft.ReviewedBinding) error {
	if sel.reservation == nil {
		return ErrReviewedAuthority
	}
	if binding.Proof != sel.Identity.Generation || binding.Candidate != sel.Launch.Candidate ||
		binding.Source.Revision != sel.Identity.Reviewed || !slices.Equal(binding.Outputs, sel.reservation.Outputs) {
		return ErrReviewedSubstitution
	}
	return nil
}
