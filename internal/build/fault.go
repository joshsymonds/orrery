package build

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// faultWait is how long after an infrastructure failure the free rerun of its unit starts, faultWaitGrowth what the
// wait is multiplied by while the rerun's unit keeps failing in new ways, and faultWaitMost the longest it grows to.
const (
	faultWait       = time.Minute
	faultWaitGrowth = 2
	faultWaitMost   = 30 * time.Minute
)

// faultID is what a fault's text holds in place of the unit's own derived id: each rerun runs under an id of its own,
// so the id is no part of what failed.
const faultID = "<id>"

// buildPosition returns where build stands on task as a fault records it: the task's generation and the build's stage,
// attempt, rerun, gate and finding positions and decisions, which are what a unit's derived id is made of. A build that
// moves for any reason but a free rerun's start moves off the position the rerun recorded.
func buildPosition(task store.EpicTask, build store.TaskBuild) string {
	return fmt.Sprintf("g%d %s a%d r%d p%d f%d d%d", task.Generation, build.Stage, build.Attempt, build.Rerun,
		build.GatePos, build.FindingPos, build.Decisions)
}

// startFault returns the action for the unit of view's build whose start under id failed with err: the engine started
// nothing, so the failure is not the unit's, and faultRerun decides it.
func startFault(view View, id string, err error) Action {
	return faultRerun(view, id, fmt.Sprintf("%s did not start: %v", view.Task.Build.Stage, err))
}

// stepFault returns the action for the unit of view's build whose step the engine ended failed naming a fault
// (store.StepFaultStart, store.StepFaultContinue or store.StepFaultGrant): what kept the step from its work was the
// engine's, not the work's, so faultRerun decides it on the step's end.
func stepFault(view View, step *store.StepRow) Action {
	return faultRerun(view, step.ID, endText(step))
}

// faultRerun returns the action for the unit of view's build that an infrastructure failure kept from its work, under
// id, its derived id: text says what happened. It spends no attempt. The failure is compared with id taken out, since
// each rerun has an id of its own. When the build stands where the task's last free rerun moved it, so it has not moved
// off the unit since, the failure is compared with every failure the unit's free reruns followed since the build last
// moved off it (TaskFault.Texts), not only the last, so failures that alternate settle too. A failure the same as any
// of them is a failure the reruns did not cure: the task parks held parked, a planner park of class task whose reason
// names the failure and which free rerun it repeated, and the planner decides what to do. Any other failure reruns the
// unit free under its next rerun, with the failure added to the task's fault: the rerun waits faultWait from now, or
// twice the wait before it, up to faultWaitMost, when the failure follows a free rerun of the same unit
// (faultWaiting).
func faultRerun(view View, id, text string) Action {
	task := view.Task
	build := task.Build
	compared := text
	if id != "" {
		compared = strings.ReplaceAll(text, id, faultID)
	}
	var earlier []string
	if task.Fault.Position == buildPosition(task, build) {
		earlier = task.Fault.Texts
	}
	if i := slices.Index(earlier, compared); i >= 0 {
		next := build
		next.Held = HeldParked
		return Action{Kind: ActPark, Next: next, Reason: fmt.Sprintf(
			"%s %s failed on its free rerun as it failed before free rerun %d of the %d since the build moved onto "+
				"this unit, so the reruns did not cure it, and orreryd does not run it again until the park is "+
				"retried: %s",
			taskLabel(task.Seq), build.Stage, i+1, len(earlier), text,
		)}
	}
	wait := faultWait
	if len(earlier) > 0 {
		wait = min(max(faultWaitGrowth*task.Fault.Wait, faultWait), faultWaitMost)
	}
	next := build
	next.Rerun++
	fault := store.TaskFault{
		Position: buildPosition(task, next), Texts: append(slices.Clone(earlier), compared), At: view.Now, Wait: wait,
	}
	return Action{Kind: ActFault, Next: next, Fault: &fault}
}

// faultWaiting returns the action for a build that a free rerun moved after a fault, while its unit has not begun and
// the rerun's wait has not passed: it waits out the rest, and the pass arms a wake for when it ends (ActBackoff). It
// reports false once the wait has passed, once the unit has begun, for a build the rerun did not move or that has moved
// since, and while the epic is paused or parked, whose units start nothing anyway.
func faultWaiting(view View) (Action, bool) {
	fault := view.Task.Fault
	if view.Paused || view.Parked || fault.Position == "" {
		return Action{}, false
	}
	if fault.Position != buildPosition(view.Task, view.Task.Build) {
		return Action{}, false
	}
	if view.Step != nil || view.Run != nil || view.Repro != nil || view.TestRunStep != nil ||
		len(view.ReproJudges) > 0 {
		return Action{}, false
	}
	due := fault.At.Add(fault.Wait)
	if !view.Now.Before(due) {
		return Action{}, false
	}
	return Action{Kind: ActBackoff, Wait: due.Sub(view.Now)}, true
}
