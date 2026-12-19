package build

import (
	"github.com/joshsymonds/orrery/internal/store"
)

// hasApproach reports whether task has a change of approach the planner wrote that stands, in any state: one a send_back
// since has not reopened the task's ladder from before (store.ApproachStands).
func hasApproach(task store.ChangeTask) bool {
	return store.ApproachStands(task.Versions)
}

// rungUnstarted reports whether the rung view's build is on has no unit started: the build is in implement with no step
// and no refs snapshot, or in red with no run. A rung's first unit is due on that state, which is why the wait for a
// change of approach (approachAwaited) reads it.
func rungUnstarted(view View) bool {
	build := view.Task.Build
	switch build.Stage {
	case StageImplement:
		return view.Step == nil && build.Refs == ""
	case StageRed:
		return view.Run == nil && view.ordinaryCheck == nil
	}
	return false
}

// approachAwaited reports whether view's task waits for its change of approach: its ladder climbed onto the approach
// rung and no change of approach stands (store.AwaitsApproach, hasApproach), with no unit of that try started
// (rungUnstarted). The climb adds the trigger T<seq>-approach, and the planner writes the version on that trigger, so
// the try's first unit does not start until the version exists. A task whose change of approach was refused is not
// awaited again, since hasApproach holds in any state.
func approachAwaited(view View) bool {
	return store.AwaitsApproach(view.Task.Rungs) && !hasApproach(view.Task) && rungUnstarted(view)
}

// checkingDue reports whether red is due at implement with no step and no refs snapshot: there is a checking version
// or an incomplete set of proofs. A version that changes the evidence is stored checking and is judged
// by red at the task's base, so the build moves to red before the implementer runs. That holds whichever unit wrote the
// version and whatever moved the build to implement since: a change of approach starts its try on implement, and a
// send_back reopens the task there, either of which can land before the red run of a checking version settles it. It
// holds on any try, since a change of approach starts the next try, or is the try's own, on any rung. An ordinary task
// (ordinaryUnit) needs the engine's baseline receipt of each proof at its current base, whatever moved it to implement.
func checkingDue(view View) bool {
	build := view.Task.Build
	if build.Stage != StageImplement || view.Step != nil || build.Refs != "" {
		return false
	}
	if _, checking := view.Task.Checking(); checking {
		return true
	}
	task := view.Task
	if task.OrdinaryCaptures() {
		return !ordinaryRedsComplete(task, view.ordinaryReds)
	}
	// A change of approach can interrupt a run between proofs. It starts the next try at implement, as does a
	// send_back on a new base. Do not brief a multi-proof slice with just part of its reds.
	if len(task.AdditionalEvidence) == 0 {
		return false
	}
	if task.Red == nil || len(task.AdditionalRuns) != len(task.AdditionalEvidence) {
		return true
	}
	for _, runs := range task.AdditionalRuns {
		if runs.Red == nil {
			return true
		}
	}
	return false
}
