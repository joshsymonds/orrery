package enginehost

import (
	"context"
	"errors"
	"fmt"
	"slices"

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
	panes, err := p.passSessions(ctx)
	if len(panes) == 0 {
		return err
	}
	errs := []error{err}
	for _, row := range panes {
		if sendErr := p.send(ctx, row); sendErr != nil {
			errs = append(errs, sendErr)
		}
	}
	return errors.Join(errs...)
}

// Keep wake registration serialized with the owed snapshot, coverage check and
// session deliveries. Panes cannot register wakes, so defer their agent calls
// until after releasing the lock, even if a session delivery failed.
func (p *StepEndEvents) passSessions(ctx context.Context) ([]store.OwedStepEnd, error) {
	var goals *Goals
	if p.Goals != nil {
		goals = p.Goals()
	}
	if goals != nil {
		goals.stepDelivery.Lock()
		defer goals.stepDelivery.Unlock()
	}
	owed, err := p.Store.OwedStepEnds(ctx)
	if err != nil {
		return nil, fmt.Errorf("read owed step ends: %w", err)
	}
	if goals != nil {
		// An owner Say wakes the caller pass again. Leave quiet debts
		// untouched until then, before scanning prior prompt history.
		if goals.Manager != nil {
			owed = slices.DeleteFunc(owed, func(row store.OwedStepEnd) bool {
				return row.Caller.Kind == store.KindEngine && goals.Manager.admitQuiet(row.Caller.ID) != nil
			})
		}
		goals.mu.Lock()
		owed, err = goals.routeSteps(ctx, owed)
		goals.mu.Unlock()
		if err != nil {
			return nil, err
		}
	}
	var panes []store.OwedStepEnd
	var errs []error
	for _, row := range owed {
		if row.Caller.Kind == "" {
			panes = append(panes, row)
			continue
		}
		if sendErr := p.send(ctx, row); sendErr != nil {
			errs = append(errs, sendErr)
		}
	}
	return panes, errors.Join(errs...)
}

func (p *StepEndEvents) send(ctx context.Context, row store.OwedStepEnd) error {
	step, err := p.Store.Step(ctx, row.Step.ID)
	if err != nil {
		return fmt.Errorf("read step %s: %w", row.Step.ID, err)
	}
	if err = p.Sender.SendStepEnd(ctx, row.Caller, row.Step.Event, store.StepEndBlock(step)); err != nil {
		return fmt.Errorf("send end of step %s to caller %s: %w", step.ID, row.Caller.ID, err)
	}
	return nil
}
