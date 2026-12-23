package kinds

import (
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/store"
)

// kindBuild is the kind of a build node run, the build child of a plan's task.
const kindBuild = "build"

// PlanTask reports whether task is a task of the plan run plan, among the epic's node runs runs: a task of a turn
// above the plan's mark, or a task of a turn at or below it that the plan builds, so a build child of the task runs
// under the plan's path. The running plan starts that child for a task a send_back reopened, at a reopen generation
// above 0, that an earlier plan run planned, and for an open task no plan run has built (interpret.pass.startTasks). The
// second is a task whose turn was still running when the plan started: the plan's mark counted that turn, and its
// tasks were stored only when it ended, so a task the plan built is the plan's to settle and integrate whatever its
// turn. A task of an earlier turn that an earlier plan run built is that run's alone, since its build child runs under
// the earlier plan's path (PlanMark). The interpreter settles and integrates a plan's tasks by this rule, a correction
// round's closure records them, a loop round counts them as planned, and the clients are shown them.
func PlanTask(task store.ChangeTask, plan store.NodeRun, runs []store.NodeRun) bool {
	if task.Turn > plan.Mark || plan.Kind == store.EngineerRun && task.DirectAssignment() {
		return true
	}
	return slices.ContainsFunc(runs, func(run store.NodeRun) bool {
		return run.Kind == kindBuild && run.Task == task.Seq && strings.HasPrefix(run.Path, plan.Path+"/")
	})
}

// PlanMark returns the mark a plan run starts with when the epic already has a plan run (interpret.pass.start caps the
// first plan's at 0): the epic's highest turn seq,
// lowered to one below the turn of the earliest open task at generation 0 that no build node run of the epic has
// built (neverBuilt). Such a task was planned while no plan ran, as when the planner takes a turn while the epic's
// release is stopped, so its turn stored no build child with it. A mark below its turn makes the task the new plan's
// (PlanTask), and the plan starts its build (interpret.pass.startTasks). The lowered mark takes no task an earlier plan
// run built: a plan run that ran when that task's turn ended would have stored its build child, and one that started
// after that turn would have started below it and built the task, so no plan run built a task of a later turn. An epic
// with no turn gives 0, and an unbuilt direct assignment, which no turn planned (turn 0), gives -1.
func PlanMark(rows Rows) int64 {
	var mark int64
	for _, turn := range rows.Epic.Turns {
		mark = max(mark, turn.Seq)
	}
	for _, task := range rows.Epic.Tasks {
		if neverBuilt(task, rows.Runs) {
			mark = min(mark, task.Turn-1)
		}
	}
	return mark
}

// neverBuilt reports whether task is open at generation 0 and no build node run of the epic, among runs, is the
// task's, running or ended, under any plan run.
func neverBuilt(task store.ChangeTask, runs []store.NodeRun) bool {
	if task.Status != taskOpen || task.Generation != 0 {
		return false
	}
	return !slices.ContainsFunc(runs, func(run store.NodeRun) bool {
		return run.Kind == kindBuild && run.Task == task.Seq || run.Kind == store.EngineerRun && task.DirectAssignment()
	})
}
