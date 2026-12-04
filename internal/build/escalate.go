package build

import (
	"context"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// EscalationStore is the store the build's escalation reads: the epic a step belongs to. *store.Store satisfies it.
type EscalationStore interface {
	Epic(ctx context.Context, id string) (store.EpicRow, error)
}

// WatchEscalation returns the StepsConfig.Escalation of the build's steps, which reads st. It is a stub: it offers no
// escalation to any step and gives no rulings, and it reads nothing from st, until a later change fills it in.
func WatchEscalation(
	_ EscalationStore,
) func(ctx context.Context, epic, task, step string) (enginehost.StepEscalation, error) {
	return func(_ context.Context, _, _, _ string) (enginehost.StepEscalation, error) {
		return enginehost.StepEscalation{}, nil
	}
}
