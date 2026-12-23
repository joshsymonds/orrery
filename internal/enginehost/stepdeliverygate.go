package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
)

// continuationGate is a StepObserver that says whether its step may be sent another prompt. The manager asks it for the
// prompts no step loop sends: the owner's Say, and those a restart finds stored and unsent.
type continuationGate interface {
	mayContinue(ctx context.Context) bool
}

// continues reports whether the step of observer may be sent another prompt. One with no gate may.
func continues(ctx context.Context, observer StepObserver) bool {
	gate, ok := observer.(continuationGate)
	return !ok || gate.mayContinue(ctx)
}

// sendable returns the prompts sendUnwritten takes for live, a re-adopted session, of prompts, those its holder has not
// written. A delivery execution that may not continue keeps only the ones its session already applied, which are settled
// and not sent. A turn of its holder goes on without the rest. With no turn there, it returns ErrDeliveryRefused.
func sendable(ctx context.Context, live *liveSession, prompts []store.HolderPrompt) ([]store.HolderPrompt, error) {
	unsent := func(prompt store.HolderPrompt) bool { return !live.sess.Applied(prompt.WriteID) }
	if !slices.ContainsFunc(prompts, unsent) || continues(ctx, live.observer) {
		return prompts, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDeliveryRefused, err)
	}
	applied := slices.DeleteFunc(slices.Clone(prompts), unsent)
	if len(applied) == 0 && live.sess.UnansweredPrompts() == 0 {
		return nil, ErrDeliveryRefused
	}
	return applied, nil
}

// mayContinue reports whether the step may be sent another prompt. Only a delivery execution is ever refused one. It
// reads only the run's fixed config, so any goroutine may call it.
func (r *stepRun) mayContinue(ctx context.Context) bool {
	return !r.delivery || r.deliveryAllowed == nil || r.deliveryAllowed(ctx, r.id)
}

// refuseContinuation handles a prompt the delivery execution may not be sent. It runs in the loop goroutine and returns
// an error matching ErrDeliveryRefused. A turn that still runs goes on, since its return is still owed, and the error
// then matches ErrSessionBusy. With none running, nothing would end the execution or stop its next wake, so it ends
// here, and the error matches ErrStepNotRunning: with its last return when that is valid and no round took it, as one a
// hold or a limit left, and otherwise stopped, with no status. A ctx that has ended stores no end and returns its
// error, so a shutdown leaves the execution for the restart.
func (r *stepRun) refuseContinuation(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", ErrDeliveryRefused, err)
	}
	running := r.turning.Load() || len(r.returns) > 0
	turn, found, err := r.store.StepTurn(ctx, r.id)
	if err != nil {
		r.logger.ErrorContext(ctx, "read last turn of refused delivery execution", "step", r.id, "err", err)
	}
	// Before its checks, a turn whose end is not stored still runs, and one a background task holds open goes on. A
	// limited run has no process.
	owed := !found || turn.Awaited && !turn.Returned
	if !r.limited && (running || r.stage != store.StepStageChecks && owed) {
		return fmt.Errorf("%w: %w", ErrDeliveryRefused, ErrSessionBusy)
	}
	r.limitReleased = r.limited
	r.limited, r.limitKind, r.limitResets = false, "", time.Time{}
	r.unhold()
	r.ownerNudge = ""
	last := session.TurnEnded{
		IsError: turn.IsError, TerminalReason: turn.TerminalReason, Result: turn.Result,
		StructuredOutput: json.RawMessage(turn.Output),
	}
	if found && !turn.Returned && r.Done(last) {
		r.checkReturn(ctx, r.round+1, last)
	} else {
		r.finish(ctx, stepStoppedEnd, "", deliveryRefusedReason)
	}
	select {
	case <-r.ended:
		return fmt.Errorf("%w: %w", ErrDeliveryRefused, ErrStepNotRunning)
	default:
		return fmt.Errorf("%w: %w", ErrDeliveryRefused, ctx.Err())
	}
}

// goesOn reports whether the run goes on after a continuation that returned err: it was sent, or it was refused while a
// turn the session started by itself runs, whose end the run takes.
func goesOn(err error) bool {
	return err == nil || errors.Is(err, ErrDeliveryRefused) && errors.Is(err, ErrSessionBusy)
}
