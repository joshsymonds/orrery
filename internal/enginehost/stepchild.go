package enginehost

import (
	"context"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store"
)

// errReceiptRead marks a failed receipt lookup before any prompt was sent.
var errReceiptRead = errors.New("read prompt receipt")

// DeliverChildEnd delivers the end of a step that the step req.ID started to that step: req.Text, the step_end block,
// is sent to its session as a prompt stored with the event req.PromptID, so the step's turn answers it. The prompt goes
// out whether or not the step's turn is running. A turn that is running takes it as a following prompt, so the turn
// does not end before it is answered (see Manager.Continue). A prompt whose PromptID the session already carries is
// sent once. A step returns ErrSessionBusy while its loop is busy, held, limited or absent with its row still open: the
// caller holds the end then, and delivers it once the step is woken (see stepRunConfig.wake). A step that has ended
// returns ErrStepNotRunning. An id with no row returns an error matching store.ErrNoStep. A receipt read error
// leaves the event owed for the sender to retry. A failed send ends the step and returns the wrapped failure
// before stopping the session or removing its worktree.
func (s *Steps) DeliverChildEnd(ctx context.Context, req DeliverRequest) error {
	defer s.calls.enter()()
	s.mu.Lock()
	run := s.runs[req.ID]
	s.mu.Unlock()
	if run == nil {
		row, err := s.Status(ctx, req.ID)
		if err != nil {
			return err
		}
		if row.End != "" {
			return ErrStepNotRunning
		}
		return ErrSessionBusy
	}
	// The scheduler holds the wake selection lock until delivery replies. Only
	// hand off to a ready loop, never queue behind a checkout check.
	call := stepDelivery{req: req, reply: make(chan error, 1)}
	select {
	case run.deliveries <- call:
		return <-call.reply
	case <-ctx.Done():
		return fmt.Errorf("deliver event to step %s: %w", run.id, ctx.Err())
	default:
		return run.deferDelivery()
	}
}

type stepDelivery struct {
	req   DeliverRequest
	reply chan error
}

func (r *stepRun) deliver(ctx context.Context, call stepDelivery) {
	switch {
	case r.limited || r.held.Load():
		call.reply <- ErrSessionBusy
	case r.pendingReturn():
		call.reply <- r.deferDelivery()
	case !r.mayContinue(ctx):
		call.reply <- r.refuseContinuation(ctx)
	default:
		req := call.req
		err := r.sendPrompt(ctx, StepPrompt{
			After: req.After, Text: req.Text, Sender: store.PromptSenderEvent, PromptID: req.PromptID,
		})
		if err != nil && !errors.Is(err, errReceiptRead) {
			end := store.StepEnd{ID: r.id, End: stepLoopEndFailed, Fault: store.StepFaultContinue, Reason: err.Error()}
			if r.finishAndReply(ctx, end, func() { call.reply <- err }) {
				return
			}
		}
		call.reply <- err
	}
}

// A queued return may be final. Once read, a final return keeps its place
// through a failed Goal read. The owner can still nudge the step.
func (r *stepRun) pendingReturn() bool {
	return r.retryFinal || len(r.returns) != 0
}

// Leave the prompt with its sender for a fresh coverage and receipt check.
// One pending signal covers every miss, including a miss just before the
// loop starts listening. Check for an end after registering so either
// finishEnd sees the signal or the sender sees the end. A loop that only
// shut down leaves the event owed for restart.
func (r *stepRun) deferDelivery() error {
	select {
	case r.redeliver <- struct{}{}:
	default:
	}
	select {
	case <-r.ended:
		return ErrStepNotRunning
	default:
		return ErrSessionBusy
	}
}
