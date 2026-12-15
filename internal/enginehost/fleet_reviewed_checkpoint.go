package enginehost

import (
	"context"
	"slices"

	"github.com/joshsymonds/orrery/internal/fleet"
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

// resumeReviewed compares a reattached attempt's durable identity with the selector. It observes the existing attempt without
// a second checkpoint, a second grant consumption or a start.
func (d *fleetDispatch) resumeReviewed(ctx context.Context, sel ReviewedSelector, use fleet.Use, argv []string) error {
	if err := reviewedMatches(sel, use, argv); err != nil {
		return err
	}
	return d.ports.Reviewed.Resume(ctx, sel, reviewedPlacement(sel, use))
}
