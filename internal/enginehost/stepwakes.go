package enginehost

import (
	"context"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store"
)

// StepWakeStore is the store a StepWakes reads the wakes stored for step callers through. *store.Store satisfies it.
type StepWakeStore interface {
	CallerWakes(ctx context.Context) ([]store.CallerWake, error)
}

// StepWakesConfig configures a StepWakes. Store lists the stored wakes, and Sender sends each one to its caller.
type StepWakesConfig struct {
	Store  StepWakeStore
	Sender *CallerSender
}

// StepWakes tells the caller of each step with no epic, once per wake, what the step's monitor could not judge. A step
// caller is told through the step it started, while that step is open (see CallerSender.SendStepEnd).
type StepWakes struct {
	store  StepWakeStore
	sender *CallerSender
}

// NewStepWakes returns a StepWakes for cfg.
func NewStepWakes(cfg StepWakesConfig) *StepWakes {
	return &StepWakes{store: cfg.Store, sender: cfg.Sender}
}

// Pass sends each stored wake to its caller, with the wake's id as the event and its cause as the text. It returns the
// read error of the wakes, or else the errors of the sends that failed, joined. A send that holds the wake is no error,
// and a failed send does not stop the pass: it goes on to the next wake.
func (w *StepWakes) Pass(ctx context.Context) error {
	wakes, err := w.store.CallerWakes(ctx)
	if err != nil {
		return fmt.Errorf("read caller wakes: %w", err)
	}
	errs := make([]error, 0, len(wakes))
	for _, wake := range wakes {
		errs = append(errs, w.send(ctx, wake))
	}
	return errors.Join(errs...)
}

// send sends wake to its caller through SendStepEnd, and returns the error of the send.
func (w *StepWakes) send(ctx context.Context, wake store.CallerWake) error {
	if _, err := w.sender.SendStepEnd(ctx, wake.Caller, wake.Event, wake.Cause); err != nil {
		return fmt.Errorf("send wake %s of step %s to caller %s: %w", wake.Event, wake.Step.ID, wake.Caller.ID, err)
	}
	return nil
}
