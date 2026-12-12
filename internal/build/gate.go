package build

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/store"
)

// ResolveGate returns the gate named name for epic the way the plan check resolves it: from the epic's gates, else from
// the project file the epic's base commit holds, read from git on host. A name neither defines is an error that names
// the gate and wraps gates.ErrUnknown.
func ResolveGate(ctx context.Context, host hostexec.Host, epic store.ChangeRow, name string) (gates.Gate, error) {
	defined, err := planner.DefineEpicGates(epic.Gates)
	if err != nil {
		return gates.Gate{}, fmt.Errorf("resolve gate %s: %w", name, err)
	}
	resolved, err := gates.ResolveAtBase(ctx, host, name, defined, epic.Repository, epic.Base)
	if err != nil {
		return gates.Gate{}, fmt.Errorf("resolve gate %s: %w", name, err)
	}
	return resolved.Gate, nil
}
