package interpret

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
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
		return r.displacedPush(ctx, epic, act, branch, head, at)
	}
	ready, err := r.releaseBarrier(ctx, epic, act, 1, step.Params.Branch, observedShipment, at)
	if err != nil || !ready {
		return true, err
	}
	rec := store.ReleaseRun{Part: store.ReleasePartStep, Position: 1, Attempt: act.Run.Attempt, Step: step.Step,
		Start: start, Head: start, End: releaseDone, Passed: true, At: at,
		Evidence: fmt.Sprintf("Reconciled uncertain push. %s at %s contains candidate %s. ", branch, head, start) +
			"Timing instructions received after launch cannot undo this push."}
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
		if errors.Is(err, proof.ErrCheckRunning) {
			// A published group or an unsettled command retains ownership.
			// The next receipt or member resume wakes the waiting queue.
			return nil
		}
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
	if err != nil {
		return false, fmt.Errorf("read shipping instructions: %w", err)
	}
	if d.Mandate != shippingMandate(queue, d.Members) {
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
	} else if changed, err := r.changedSelection(ctx, epic.ID, act.Items[1], nil, at); changed || err != nil {
		return reason, changed, err
	}
	host, err := r.hostOf(epic)
	if err != nil {
		return reason, false, err
	}
	return r.staleFirstStep(ctx, host, epic, act, act.Items[1], reason, at)
}

// Check the selection on prepare and again when a candidate survives a
// retry or upgrade. Any waiting Change may notice a held publisher. Only
// the publisher may compose or launch, and only on its own current action.
func (r *Runner) resumeShipping(
	ctx context.Context, epic store.ChangeRow, act Action, queue []store.ShippingEntry, d store.Shipping, at time.Time,
) (bool, error) {
	members, err := store.SelectedShipping(queue, d)
	if err != nil {
		if handled, readErr := r.recoverDeparted(ctx, epic, act, queue, d, at); handled || readErr != nil {
			return false, readErr
		}
		return false, r.reopenShipment(ctx, d, "", err.Error(), at)
	}
	if members[0].ID != epic.ID {
		return false, nil
	}
	if act.Work != kinds.ActPrepare {
		return true, nil
	}
	if members[0].Published == 0 && shippingMandate(members, d.Members) != d.Mandate {
		return false, r.reopenShipment(ctx, d, "", errShippingDirection.Error(), at)
	}
	if len(members) > 1 {
		return false, r.prepareShipment(ctx, epic, d, members, at)
	}
	return true, nil
}

// A peer can leave after the holder launches but before its receipt.
// Only the publisher's lost-check retry may observe that push here.
// It must never launch a replacement on the old selection.
func (r *Runner) recoverDeparted(
	ctx context.Context,
	epic store.ChangeRow,
	act Action,
	queue []store.ShippingEntry,
	d store.Shipping,
	at time.Time,
) (bool, error) {
	if act.Work != kinds.ActStep || len(act.Items) < 2 || len(act.IDs) == 0 {
		return false, nil
	}
	pos, ok := releaseStepPosition(act.Items[0])
	if !ok || pos != 1 || len(d.Members) < 2 || d.Members[0] != epic.ID {
		return false, nil
	}
	if _, err := store.ObservedShipping(queue, d); err != nil {
		return true, r.reopenShipment(ctx, d, "", err.Error(), at)
	}
	flow, err := r.store.ReleaseAuthority(ctx, epic.ID, act.Path, false)
	if err != nil {
		return false, fmt.Errorf("read interrupted contribution: %w", err)
	}
	if store.ReleaseStepRunID(act.Run, flow.Releases, 1, 0) == act.IDs[0] {
		return false, nil
	}
	return r.reconcilePush(ctx, epic, act, at)
}

func (r *Runner) changedSelection(
	ctx context.Context,
	id, deniedHead string,
	refusal error,
	at time.Time,
) (bool, error) {
	queue, err := r.store.ShippingQueue(ctx, id, at)
	if err != nil {
		return false, fmt.Errorf("refresh publication owners: %w", err)
	}
	for _, e := range queue {
		if e.ID != id {
			continue
		}
		if e.Last.State != store.ShippingSelected {
			return true, nil
		}
		members, selErr := store.SelectedShipping(queue, e.Last)
		if selErr != nil {
			reason := selErr.Error()
			if refusal != nil {
				reason += "\nPublication refusal: " + refusal.Error()
			}
			return true, r.reopenShipment(ctx, e.Last, deniedHead, reason, at)
		}
		if deniedHead != "" && shippingMandate(members, e.Last.Members) != e.Last.Mandate {
			return true, r.reopenShipment(ctx, e.Last, deniedHead, errShippingDirection.Error(), at)
		}
	}
	return false, nil
}

// A missing candidate is meaningful only on the selected destination.
// Return a group whose lease moved, or whose instructions changed, before
// a retry can submit the same work under a different selection.
func (r *Runner) displacedPush(
	ctx context.Context,
	epic store.ChangeRow,
	act Action,
	branch, head string,
	at time.Time,
) (bool, error) {
	d, err := r.store.Shipping(ctx, epic.ID)
	if err != nil {
		return false, fmt.Errorf("read interrupted selection: %w", err)
	}
	if d.State != store.ShippingSelected || len(d.Members) == 0 || d.Members[0] != epic.ID {
		return false, nil
	}
	if err = r.checkShippingDestination(ctx, epic, 1, d); err != nil {
		return true, r.shippingStop(ctx, epic, act, at, err)
	}
	queue, err := r.store.ShippingQueue(ctx, epic.ID, at)
	if err != nil {
		return false, fmt.Errorf("read interrupted publication: %w", err)
	}
	_, selectionErr := store.SelectedShipping(queue, d)
	var reason string
	switch {
	case selectionErr != nil:
		reason = "Selection changed and the destination does not contain the interrupted push."
	case d.Origin != "" && (branch != d.Branch || head != d.Origin):
		reason = "Destination moved and does not contain the interrupted push."
	case shippingMandate(queue, d.Members) != d.Mandate:
		reason = "Instructions changed and the destination does not contain the interrupted push."
	default:
		return false, nil
	}
	if err = r.store.ReturnDisplacedPush(ctx, d, act.Items[1], act.IDs[0], reason, at); err != nil {
		return true, fmt.Errorf("return displaced push: %w", err)
	}
	r.Wake(d.Members)
	return true, nil
}
