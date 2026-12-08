package enginehost

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store"
)

// StepRowStore is the store the step work reads a step's row through. *store.Store satisfies it.
type StepRowStore interface {
	Step(ctx context.Context, id string) (store.StepRow, error)
}

// StepWorkKind returns the WorkKind of a step, named as the step kind dueKindStep names. Its work is the id of a step,
// and its EndBlock is the step_end block of that step, as StepCallerEvents renders it (see store.StepEndBlock).
func StepWorkKind(steps StepRowStore) WorkKind {
	return WorkKind{
		Name: dueKindStep,
		EndBlock: func(ctx context.Context, work store.PendingWork) (string, error) {
			step, err := steps.Step(ctx, work.Work)
			if err != nil {
				return "", fmt.Errorf("read step %s: %w", work.Work, err)
			}
			return store.StepEndBlock(step), nil
		},
	}
}
