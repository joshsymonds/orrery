package interpret

import (
	"context"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

// Reconcile an uncertain push before deciding that a changed target
// requires another candidate. A descendant establishes containment only.
// It grants no credit for a tag, rollout or running build.
func (r *Runner) reconcilePush(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) (bool, error) {
	if len(epic.ReleaseSteps) == 0 || epic.ReleaseSteps[0].Kind != releasestep.KindPushMain {
		return false, nil
	}
	host, err := r.hostOf(epic)
	if err != nil {
		return false, err
	}
	branch, head, err := r.fetchOrigin(ctx, host, epic, releaseRef(epic, "origin"))
	if err != nil {
		return true, r.shippingStop(ctx, epic, act, at, err)
	}
	step := epic.ReleaseSteps[0]
	if branch != "refs/heads/"+step.Params.Branch {
		return true, r.shippingStop(ctx, epic, act, at, errReleaseMoved)
	}
	start := act.Items[1]
	present, err := isAncestor(ctx, host, epic.Repository, start, head)
	if err != nil {
		return true, r.shippingStop(ctx, epic, act, at, err)
	}
	if !present {
		return false, nil
	}
	ready, err := r.releaseBarrier(ctx, epic, act, 1, step.Params.Branch, at)
	if err != nil || !ready {
		return true, err
	}
	rec := store.ReleaseRun{Part: store.ReleasePartStep, Position: 1, Attempt: act.Run.Attempt, Step: step.Step,
		Start: start, Head: start, End: releaseDone, Passed: true, At: at,
		Evidence: fmt.Sprintf("Reconciled uncertain push. %s at %s contains candidate %s.", branch, head, start)}
	return true, r.recordPublication(ctx, epic.ID, rec)
}
