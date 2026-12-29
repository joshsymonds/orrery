package enginehost

import (
	"context"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store"
)

// StepEndStore lists undelivered ends and reads the corresponding steps.
type StepEndStore interface {
	OwedStepEnds(ctx context.Context) ([]store.OwedStepEnd, error)
	Step(ctx context.Context, id string) (store.StepRow, error)
}

// StepEndEvents delivers step ends to the sessions and panes that started them.
type StepEndEvents struct {
	Goals  func() *Goals
	Store  StepEndStore
	Sender *CallerSender
}

// Pass tries every owed end. A failed read or delivery leaves that end owed for retry.
func (p *StepEndEvents) Pass(ctx context.Context) error {
	var goals *Goals
	if p.Goals != nil {
		goals = p.Goals()
	}
	if goals != nil {
		goals.mu.Lock()
		defer goals.mu.Unlock()
	}
	owed, err := p.Store.OwedStepEnds(ctx)
	if err != nil {
		return fmt.Errorf("read owed step ends: %w", err)
	}
	if goals != nil {
		owed, err = goals.routeSteps(ctx, owed)
		if err != nil {
			return err
		}
	}
	var errs []error
	for _, row := range owed {
		step, readErr := p.Store.Step(ctx, row.Step.ID)
		if readErr != nil {
			errs = append(errs, fmt.Errorf("read step %s: %w", row.Step.ID, readErr))
			continue
		}
		if sendErr := p.Sender.SendStepEnd(ctx, row.Caller, row.Step.Event, store.StepEndBlock(step)); sendErr != nil {
			errs = append(errs, fmt.Errorf("send end of step %s to caller %s: %w", step.ID, row.Caller.ID, sendErr))
		}
	}
	return errors.Join(errs...)
}
