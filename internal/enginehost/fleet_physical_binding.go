package enginehost

import (
	"context"

	"github.com/joshsymonds/orrery/internal/grants"
)

// validated reports whether check was resolved from its authorized source: it has the durable store and the capture row
// that bind checkpoints into, and the ready channel bind signals. A check built any other way has none of them, so there is
// nothing to checkpoint and proofUnbound refuses it.
func (check *physicalCheck) validated() bool {
	return check != nil && check.store != nil && check.capture.row != nil && check.ready != nil
}

// checkpointManaged checkpoints a resolved physical proof on the managed transport before the gate starts. A local launch
// checkpoints through fenceGateLaunch, but the managed transport dispatches without one, so the checkpoint is made here,
// against the reservation the grant holds, with the same environment a launch would take. A reviewed run is first checked
// against the selector Resolve reopened, before anything is bound. Its reviewed checkpoint, a separate durable record, is
// still made by its transport. A run with no resolved proof has nothing to checkpoint, so proofUnbound refuses it.
func (c *gateCourse) checkpointManaged(ctx context.Context, held grants.Grant, plan gatePlan, run gateRun) error {
	if err := c.reviewedAttempt(held, run); err != nil {
		return err
	}
	check := run.work.proof
	if !check.validated() || held.Fleet == nil {
		return nil
	}
	plan.report = c.declaration
	env := gateLaunchEnviron(run, held, plan, held.Fleet)
	env = gateReportEnviron(env, check.spec.Report)
	return check.bind(ctx, held, held.Fleet, plan, run, env)
}

// reviewedAttempt refuses a reviewed run unless its selector is the one Resolve reopened for this occurrence, and that selector
// describes the attempt the grant holds and the binding it runs. The incoming selector is never authority: only a reopened one
// is, so an absent, unreopened or substituted selector is refused before any placement is bound, started or dispatched.
func (c *gateCourse) reviewedAttempt(held grants.Grant, run gateRun) error {
	sel := run.reviewed
	if sel == nil {
		return nil
	}
	if !sel.authorized() || held.Fleet == nil || c.req.Fleet == nil || c.req.Fleet.Binding == nil {
		return ErrReviewedAuthority
	}
	return reviewedMatches(*sel, held.Fleet.Use, c.req.Fleet.Binding.Argv)
}

// unauthenticatedExchange refuses a projectExchange physical proof that carries no reviewed authority on the managed
// transport. The check's exchange is what makes it unsupported as ordinary work, and run.reviewed is the authority it lacks.
// The refusal comes before any checkpoint, start, launch or reattach, so nothing is bound or dispatched for it.
func unauthenticatedExchange(run gateRun) error {
	if check := run.work.proof; check != nil && check.spec.exchange != nil && run.reviewed == nil {
		return ErrReviewedAuthority
	}
	return nil
}
