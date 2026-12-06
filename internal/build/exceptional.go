package build

import (
	"context"
	"errors"

	"github.com/joshsymonds/orrery/internal/enginehost"
)

// errExceptionalNotBuilt is what Runner.Exceptional returns until the exceptional-run watch is built.
var errExceptionalNotBuilt = errors.New("exceptional run ruling is not built yet")

// *Runner carries out the rulings on exceptional runs.
var _ enginehost.ExceptionalTasks = (*Runner)(nil)

// Exceptional asks the planner what to do with run, which has passed one of its exceptional points, and carries out the
// ruling it returns: the run goes on, reruns on its host or on the host the ruling names, or its task goes back to the
// implementer. The ruling is carried out through the Runner's run control, and only the choices the run offers are
// carried out.
func (r *Runner) Exceptional(_ context.Context, _ enginehost.ExceptionalRun) error {
	// Stub: no ruling is asked for or carried out until the exceptional-run watch is built.
	return errExceptionalNotBuilt
}
