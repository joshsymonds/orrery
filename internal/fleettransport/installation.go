package fleettransport

import (
	"context"
	"errors"

	"github.com/joshsymonds/orrery/internal/fleet"
)

// BindingBuilder resolves authenticated source for this exact binding on
// every use. Never reuse a checkout or builder from a different occurrence.
type BindingBuilder func(context.Context, fleet.Binding) (Builder, error)

// NewManagedExecutor reserves the managed construction seam. Until the
// controller can use both injected authorities, never substitute the
// standalone local binder or source builder, even for local work.
func NewManagedExecutor(ExecutorConfig, fleet.Binder, BindingBuilder) (*JournalController, error) {
	return nil, errors.New("managed fleet executor unavailable")
}
