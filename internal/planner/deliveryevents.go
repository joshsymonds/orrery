package planner

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store"
)

// Under the private ordinary delivery these events only inform the session they
// would prompt, so they are finished without a prompt. The owner keeps the underlying events,
// and the delivery wakes the Director when there is work to judge:
//
//   - the owner's accept of a delivery agreement: the owner made it, the accept
//     itself starts the agreed Changes, and plan_get keeps it with its words;
//   - the release or end of a delivery Change that shipped: the owner is told
//     by its phase tell, and the Director is woken once to verify the combined
//     delivered result when every Change has shipped.
//   - the bare stopped phase with a corresponding detailed release failure
//     for the steerer. The durable tell still wakes the Director, with the
//     actual reason. An interruption before send leaves the tell pending.
//
// Any other stop, an end with gaps, a question, a park and any change another session
// makes still prompt as before. The store reports no delivery outside the
// private ordinary delivery, so every other controller prompts as before.

// informationalContract reports whether event is the owner's accept of a delivery agreement of the private ordinary
// delivery.
func (e *EpicCallerEvents) informationalContract(ctx context.Context, event store.ContractEvent) (bool, error) {
	if event.Session != "" || event.State != store.ContractAccepted {
		return false, nil
	}
	agreement, err := e.store.OrdinaryDeliveryAgreement(ctx, event.Contract)
	if err != nil {
		return false, fmt.Errorf("read delivery agreement of contract event %s: %w", event.ID, err)
	}
	return agreement, nil
}

// informationalPhase reports whether the phase event of entry only repeats information conveyed by a separate durable event.
func (e *EpicCallerEvents) informationalPhase(ctx context.Context, entry store.EpicAttention) (bool, error) {
	coveredStop := entry.Phase == store.PhaseStopped && entry.ReleaseStop != nil
	if !store.ShippedPhase(entry.Phase) && !coveredStop {
		return false, nil
	}
	member, err := e.store.OrdinaryDeliveryMember(ctx, entry.Epic)
	if err != nil {
		return false, fmt.Errorf("read delivery membership of epic %s: %w", entry.Epic, err)
	}
	return member, nil
}

// sendPhase sends the event of entry's phase to steerer, as send does, or finishes it unprompted when it is
// informational.
func (e *EpicCallerEvents) sendPhase(
	ctx context.Context, entry store.EpicAttention, steerer store.CallerSession, event, kind string,
) error {
	informational, err := e.informationalPhase(ctx, entry)
	if err != nil {
		return err
	}
	if !informational {
		return e.send(ctx, entry.Epic, steerer, event, kind, phaseEventBody(entry))
	}
	marked, err := e.store.CallerEventMarked(ctx, event, steerer.ID)
	if err != nil {
		return fmt.Errorf("read caller event mark of %s: %w", event, err)
	}
	if !marked {
		if err = e.sender.Finish(ctx, steerer, event); err != nil {
			return fmt.Errorf("finish epic event %s of epic %s for caller %s: %w", event, entry.Epic, steerer.ID, err)
		}
	}
	// Pending tells follow the normal ordered queue. A queued tell can
	// subsequently lose its session mark on discard. Reconcile that
	// exact event while the release remains stopped, even on restart.
	if stop := entry.ReleaseStop; stop != nil && !stop.Pending && steerer.State != stoppedSessionState {
		_, err = e.ensureTell(ctx, entry.Epic, steerer, stop.Tell)
		return err
	}
	return nil
}
