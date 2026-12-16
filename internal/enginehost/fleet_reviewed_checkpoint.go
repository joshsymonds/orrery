package enginehost

import (
	"context"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// reviewedResumer is the managed transport's check of a reattached reviewed attempt. Only fleetDispatch holds the reviewed
// ports, so a transport without them cannot admit reviewed work.
type reviewedResumer interface {
	resumeReviewed(ctx context.Context, sel ReviewedSelector, use fleet.Use, argv []string) error
}

// reviewedPlacement is the placement one attempt checkpoints for its generation: the grant, the machine and the attempt the
// broker ruled for it. The generation is the selector's proof generation, which Open reopened from the durable record. It is
// not the broker's queue revision, which fences the request's queue and moves independently of the occurrence.
func reviewedPlacement(sel ReviewedSelector, use fleet.Use) ReviewedPlacement {
	return ReviewedPlacement{
		Generation: sel.Identity.Generation,
		Grant:      use.Attempt.GrantID,
		Host:       use.Attempt.Machine.GetMachineId(),
		Attempt:    use.Attempt.AttemptID,
	}
}

// reviewedMatches checks that the selector describes the attempt in hand: its request and the approved argv the attempt runs.
// The generation is not compared here, since the broker's use does not carry it; the reopened durable record and Compare and
// Checkpoint against the store's record are what refuse a substituted, stale or replayed generation.
func reviewedMatches(sel ReviewedSelector, use fleet.Use, argv []string) error {
	if sel.Identity.Request != use.Attempt.RequestID || !slices.Equal(sel.Launch.Argv, argv) {
		return ErrReviewedSubstitution
	}
	return nil
}

// checkpointReviewed records the placement of a newly selected reviewed attempt after its placement is validated and before
// any operation or staging. The checkpoint is durable before BeforeStart consumes the grant, so a crash between the two
// leaves a checkpoint with no grant consumed: a restart finds no attempt and returns the work to recovery judgment, which
// may reoffer it. Nothing here replays that window. A refused checkpoint or a substituted selector returns before any start.
func (d *fleetDispatch) checkpointReviewed(ctx context.Context, run FleetRun) error {
	sel := run.Invocation.reviewed
	if sel == nil {
		return nil
	}
	use := run.Reservation.Use
	if err := reviewedMatches(*sel, use, run.Binding.Argv); err != nil {
		return err
	}
	return d.ports.Reviewed.Record(ctx, *sel, reviewedPlacement(*sel, use))
}

// reviewedBinder is the managed transport's binding of a verified reviewed return. Only fleetDispatch holds the reviewed ports,
// so a transport without them cannot bind a return, and the return's evidence is never accepted.
type reviewedBinder interface {
	bindReviewed(ctx context.Context, sel ReviewedSelector, imported ReviewedImported) error
}

// bindReviewed checks a verified return against the durable placement of the selector's occurrence before its evidence is
// accepted. Zero ports refuse, and nothing is recorded.
func (d *fleetDispatch) bindReviewed(ctx context.Context, sel ReviewedSelector, imported ReviewedImported) error {
	return d.ports.Reviewed.Accept(ctx, sel, imported)
}

// resumeReviewed compares a reattached attempt's durable identity with the selector. It observes the existing attempt without
// a second checkpoint, a second grant consumption or a start.
func (d *fleetDispatch) resumeReviewed(ctx context.Context, sel ReviewedSelector, use fleet.Use, argv []string) error {
	if err := reviewedMatches(sel, use, argv); err != nil {
		return err
	}
	return d.ports.Reviewed.Resume(ctx, sel, reviewedPlacement(sel, use))
}

// reviewedStage is the durable stage authority of one reviewed occurrence: the stage's run authority and the live work it
// holds, both read fresh from the ledger.
type reviewedStage struct {
	auth proof.RunAuthority
	work proof.RunWork
}

// reviewedStageOf finds the live work the identity names among the durable stage reservations. The stage's own authority
// reads it. The selector only picks the candidate: it grants no access and names no authority.
func reviewedStageOf(
	ctx context.Context,
	st *store.Store,
	physical *ProofPhysical,
	id ReviewedIdentity,
) (reviewedStage, error) {
	held, err := st.StageRunAuthorities(ctx)
	if err != nil {
		return reviewedStage{}, fmt.Errorf("list stage authorities: %w", err)
	}
	for _, h := range held {
		key := h.Access.Stage
		auth := h
		auth.Access = ProofRunAccess(st, h.Access.Principal.ID)
		auth.Access.Stage = key
		works, recoverErr := physical.Store.Recoverable(ctx, auth)
		if recoverErr != nil {
			return reviewedStage{}, fmt.Errorf("recover stage work: %w", recoverErr)
		}
		for _, work := range works {
			if work.WorkID == id.Work && uint64(work.Generation) == id.Generation {
				return reviewedStage{auth: auth, work: work}, nil
			}
		}
	}
	return reviewedStage{}, ErrReviewedAuthority
}

// reviewedDurable verifies that the durable placement of the stage's check is the placement a grant or comparison names. The
// placement must already be ruled and bound by the check's own bind, so a placement the ledger never recorded is refused.
func reviewedDurable(
	ctx context.Context,
	physical *ProofPhysical,
	held reviewedStage,
	sel ReviewedSelector,
	placement ReviewedPlacement,
) error {
	if placement.Generation != sel.Identity.Generation {
		return ErrReviewedSubstitution
	}
	_, saved, err := physical.Store.ProofCheck(ctx, held.auth, held.work)
	if err != nil {
		return fmt.Errorf("load durable placement: %w", err)
	}
	if !saved.authorized() {
		return ErrReviewedAuthority
	}
	fence := saved.Fence
	if fence.GrantID != placement.Grant || fence.AttemptID != placement.Attempt ||
		fence.Machine.MachineId != placement.Host {
		return ErrReviewedSubstitution
	}
	return nil
}
