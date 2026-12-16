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
// against the reservation the grant holds, with the same environment a launch would take. A reviewed run keeps the
// checkpoint its transport makes, and a run with no resolved proof has nothing to checkpoint, so proofUnbound refuses it.
func (c *gateCourse) checkpointManaged(ctx context.Context, held grants.Grant, plan gatePlan, run gateRun) error {
	check := run.work.proof
	if !check.validated() || run.reviewed != nil || held.Fleet == nil {
		return nil
	}
	plan.report = c.declaration
	env := gateLaunchEnviron(run, held, plan, held.Fleet)
	env = gateReportEnviron(env, check.spec.Report)
	return check.bind(ctx, held, held.Fleet, plan, run, env)
}
