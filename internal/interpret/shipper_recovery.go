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

// An ordinary moving main still goes to the release integrator. A group
// decision tied to the previous destination needs a fresh judgment.
func (r *Runner) staleShipment(
	ctx context.Context,
	epic store.ChangeRow,
	act Action,
	head, reason string,
	at time.Time,
) error {
	d, err := r.store.Shipping(ctx, epic.ID)
	if err != nil {
		return fmt.Errorf("read stale selection: %w", err)
	}
	if d.State == store.ShippingSelected && d.Origin != "" {
		return r.reopenShipment(ctx, d, head, "Destination moved. "+reason, at)
	}
	if err = r.store.MarkCandidateStale(ctx, epic.ID, act.Path, act.Run.Attempt, head, reason, at); err != nil {
		return fmt.Errorf("stale candidate: %w", err)
	}
	return nil
}

func (r *Runner) reopenShipment(ctx context.Context, d store.Shipping, head, reason string, at time.Time) error {
	if err := r.store.ReturnShipment(ctx, d, head, reason, at); err != nil {
		return fmt.Errorf("reopen selection: %w", err)
	}
	r.Wake(d.Members)
	return nil
}

// Only an unlaunched first effect can be withdrawn on an instruction
// change. An interrupted push must first be reconciled with the target.
func (r *Runner) reconsiderShipping(ctx context.Context, id, head string, at time.Time) error {
	d, err := r.store.Shipping(ctx, id)
	if err != nil {
		return fmt.Errorf("read selection after owner instruction: %w", err)
	}
	return r.reopenShipment(ctx, d, head, errShippingDirection.Error(), at)
}

func (r *Runner) firstPublication(
	ctx context.Context,
	epic store.ChangeRow,
	act Action,
	d store.Shipping,
	at time.Time,
) (bool, error) {
	flow, err := r.store.ReleaseAuthority(ctx, epic.ID, act.Path, false)
	if err != nil {
		return false, fmt.Errorf("read interrupted publication: %w", err)
	}
	if store.ReleaseStepRunID(act.Run, flow.Releases, 1, 0) != act.IDs[0] {
		if handled, reconcileErr := r.reconcilePush(ctx, epic, act, at); handled || reconcileErr != nil {
			return false, reconcileErr
		}
	}
	if changed, changeErr := r.changedMandate(ctx, d, act.Items[1], at); changed || changeErr != nil {
		return false, changeErr
	}
	return r.verifyCandidate(ctx, epic, act, act.Items[1], at)
}

func (r *Runner) changedMandate(ctx context.Context, d store.Shipping, head string, at time.Time) (bool, error) {
	if d.State != store.ShippingSelected || len(d.Members) == 0 {
		return false, nil
	}
	queue, err := r.store.ShippingQueue(ctx, d.Members[0], at)
	mandate := shippingMandate(queue, d.Members)
	if err != nil {
		return false, err
	}
	if d.State == store.ShippingSelected && d.Mandate != mandate {
		return true, r.reopenShipment(ctx, d, head, "Owner instructions changed before publication.", at)
	}
	return false, nil
}

func (r *Runner) failedPublication(
	ctx context.Context,
	epic store.ChangeRow,
	act Action,
	check store.NodeCheck,
	reason string,
	at time.Time,
) (string, bool, error) {
	if check.NotRun == "" {
		if handled, err := r.reconcilePush(ctx, epic, act, at); handled || err != nil {
			return reason, handled, err
		}
	} else {
		d, err := r.store.Shipping(ctx, epic.ID)
		if err != nil {
			return reason, false, fmt.Errorf("read failed publication: %w", err)
		}
		if changed, changeErr := r.changedMandate(ctx, d, act.Items[1], at); changed || changeErr != nil {
			return reason, changed, changeErr
		}
	}
	host, err := r.hostOf(epic)
	if err != nil {
		return reason, false, err
	}
	return r.staleFirstStep(ctx, host, epic, act, act.Items[1], reason, at)
}
