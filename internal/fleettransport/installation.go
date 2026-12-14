package fleettransport

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/fleet"
)

// BindingBuilder resolves authenticated source for this exact binding on
// every use. Never reuse a checkout or builder from a different occurrence.
type BindingBuilder func(context.Context, fleet.Binding) (Builder, error)

// NewManagedExecutor uses the installation binder throughout the controller
// lifecycle and selects the source independently for each build.
func NewManagedExecutor(cfg ExecutorConfig, binder fleet.Binder, source BindingBuilder) (*JournalController, error) {
	if binder == nil || source == nil || cfg.Owner == nil || cfg.LocalSession != nil {
		return nil, errWorkAuthority
	}
	return newExecutor(cfg, binder, source.PerExecution())
}

// BuildFunc adapts a source build function to Builder with its sealed blob view.
type BuildFunc[B Blobs] func(context.Context, Execution, Access) (Plan, B, error)

// Build delegates to the adapted source function.
func (build BuildFunc[B]) Build(ctx context.Context, exec Execution, access Access) (Plan, B, error) {
	return build(ctx, exec, access)
}

// PerExecution keeps the selected builder local to this execution, including
// when multiple origins have the same repository path.
func (selectBuilder BindingBuilder) PerExecution() BuildFunc[Blobs] {
	return func(ctx context.Context, exec Execution, access Access) (Plan, Blobs, error) {
		if selectBuilder == nil || exec.Source.BaseCommit != exec.Binding.Checkout.Comparison {
			return Plan{}, nil, errSource
		}
		builder, err := selectBuilder(ctx, exec.Binding)
		if err != nil {
			return Plan{}, nil, fmt.Errorf("select origin source: %w", err)
		}
		if builder == nil {
			return Plan{}, nil, errSource
		}
		plan, blobs, err := builder.Build(ctx, exec, access)
		if err != nil {
			return plan, blobs, fmt.Errorf("build origin source: %w", err)
		}
		return plan, blobs, nil
	}
}
