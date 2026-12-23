package store

import (
	"context"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// PendingStep is a child step that is running or whose end has not reached its caller.
type PendingStep struct {
	ID      string
	Caller  string
	Event   string
	Started time.Time
	Ended   time.Time
}

// OwedStepEnd pairs a finished child with the session to notify.
type OwedStepEnd struct {
	Step   PendingStep
	Caller CallerSession
}

// PendingSteps lists the children a caller still waits on, oldest start first.
func (s *Store) PendingSteps(ctx context.Context, caller string) ([]PendingStep, error) {
	rows, err := sqlcgen.New(s.read).ListPendingSteps(ctx, caller)
	if err != nil {
		return nil, fmt.Errorf("list pending steps of session %s: %w", caller, err)
	}
	return mapInOrder(rows, pendingStepOf), nil
}

// OwedStepEnds lists undelivered ends with an existing caller, oldest end first.
func (s *Store) OwedStepEnds(ctx context.Context) ([]OwedStepEnd, error) {
	rows, err := sqlcgen.New(s.read).ListOwedStepEnds(ctx)
	if err != nil {
		return nil, fmt.Errorf("list owed step ends: %w", err)
	}
	out := make([]OwedStepEnd, 0, len(rows))
	for _, row := range rows {
		out = append(out, OwedStepEnd{Step: pendingStepOf(row.PendingStep), Caller: CallerSession{
			ID: row.CallerID, Kind: row.CallerKind, Server: row.CallerServer, Pane: row.CallerPane,
			State: row.CallerState,
		}})
	}
	return out, nil
}

func pendingStepOf(row sqlcgen.PendingStep) PendingStep {
	return PendingStep{
		ID: row.ID, Caller: row.Caller, Event: stepEventPrefix + row.ID,
		Started: time.Unix(row.Started, 0), Ended: unixTime(row.Ended),
	}
}
