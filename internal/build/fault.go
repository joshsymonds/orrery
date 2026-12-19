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

// The kinds of infrastructure failure a free rerun follows, which a fault's key holds: a unit whose step or run the
// engine did not start (a start error of the build's own call, or a step ended failed naming store.StepFaultStart),
// one whose step's next prompt could not be sent (store.StepFaultContinue), one whose gate's pool grant ended
// (store.StepFaultGrant), one whose step's failed round could not be compared because its worktree's tree could not be
// read (store.StepFaultTree), one whose step's prompt Claude refused as too long before it did any work
// (store.StepFaultPrompt), and one whose step or run the engine ended when orreryd restarted.
const (
	faultStart     = store.StepFaultStart
	faultContinue  = store.StepFaultContinue
	faultGrant     = store.StepFaultGrant
	faultTree      = store.StepFaultTree
	faultPrompt    = store.StepFaultPrompt
	faultRestarted = "restarted"
)

// buildPosition returns where build stands on task as a fault records it: the task's generation and the build's stage,
// attempt, rerun, gate and finding positions and decisions, which with a run's item are what a unit's derived id is
// made of. A build that moves for any reason but a free rerun's start moves off the position the rerun recorded.
func buildPosition(task store.ChangeTask, build store.TaskBuild) string {
	position := fmt.Sprintf("g%d %s a%d r%d p%d f%d d%d", task.Generation, build.Stage, build.Attempt, build.Rerun,
		build.GatePos, build.FindingPos, build.Decisions)
	if build.ProofPos > 0 {
		position += " proof " + decimal(build.ProofPos+1)
	}
	return position
}

// startFault returns the action for the unit of view's build whose start failed with err: the engine started nothing,
// so the failure is not the unit's, and faultRerun decides it as a start fault, as it decides a step the engine ended
// failed because its session did not start.
func startFault(view View, err error) Action {
	return faultRerun(view, faultStart, err.Error())
}

// stepFault returns the action for the unit of view's build whose step the engine ended failed naming a fault
// (store.StepFaultStart, store.StepFaultContinue, store.StepFaultGrant, store.StepFaultTree or store.StepFaultPrompt):
// what kept the step from its work was the engine's, not the work's, so faultRerun decides it by that fault, with the
// step's reason as its detail.
func stepFault(view View, step *store.StepRow) Action {
	return faultRerun(view, step.Fault, step.Reason)
}

// restartUnit returns the action for the unit of view's build whose step or run the engine ended on a restart: it
// reruns free, with no wait, and a restart that repeats with nothing changed goes to the planner (faultRerun).
func restartUnit(view View) Action {
	return faultRerun(view, faultRestarted, "orreryd restarted while it ran")
}

// faultText returns what a fault of kind on stage says, with detail, the engine's error or the step's reason: one text
// for one kind, whichever path it came by, so the planner reads a recurring failure alike.
func faultText(stage, kind, detail string) string {
	what := map[string]string{
		faultStart:     "did not start",
		faultContinue:  "could not be sent its next prompt",
		faultGrant:     "lost its gate's pool grant",
		faultTree:      "could not read its worktree's tree",
		faultPrompt:    "was refused its prompt as too long",
		faultRestarted: "was ended by a restart",
	}[kind]
	if what == "" {
		what = "failed for the engine's fault " + kind
	}
	return fmt.Sprintf("%s %s: %s", stage, what, detail)
}

// faultKey returns what a fault of kind on view's build is compared by: the unit's stage and the fault's kind, and for
// an implement unit the tree its worktree holds when it was read, so work committed between two failures is a change.
// A tree that could not be read (treeUnread) is left out rather than keyed, since it names the step, which differs on
// every rerun: a fault on a worktree whose tree is unreadable is compared by its kind alone, so it still settles.
// The error's text is left out: it names grant ids, process ids, ports and times that differ on every try of one
// failure.
func faultKey(view View, kind string) string {
	key := view.Task.Build.Stage + " " + kind
	if view.Tree != "" && !strings.HasPrefix(view.Tree, treeUnread) {
		key += " tree " + view.Tree
	}
	return key
}

// faultRerun returns the action for the unit of view's build that an infrastructure failure of kind kept from its
// work, with detail, the engine's error or the step's reason. It spends no attempt. When the build stands where the
// task's last free rerun moved it, so it has not moved off the unit since, the failure's key (faultKey) is compared
// with the key of every failure the unit's free reruns followed since the build last moved off it (TaskFault.Keys),
// not only the last, so failures that alternate settle too. A failure whose key is any of them is one the reruns did
// not cure: the task parks held parked, a planner park of class task whose reason gives the failure in full and which
// free rerun it repeated, and the planner decides what to do. Any other failure reruns the unit free under its next
// rerun, with its key added to the task's fault: the rerun waits faultWait from now, or twice the wait before it, up to
// faultWaitMost, when the failure follows a free rerun of the same unit (faultWaiting). A restart's rerun waits for
// nothing, since the restart is over.
func faultRerun(view View, kind, detail string) Action {
	task := view.Task
	build := task.Build
	text := faultText(build.Stage, kind, detail)
	key := faultKey(view, kind)
	var earlier []string
	if task.Fault.Position == buildPosition(task, build) {
		earlier = task.Fault.Keys
	}
	if i := slices.Index(earlier, key); i >= 0 {
		next := build
		next.Held = HeldParked
		return Action{Kind: ActPark, Next: next, Reason: fmt.Sprintf(
			"%s %s failed on its free rerun as it failed before free rerun %d of the %d since the build moved onto "+
				"this unit, with nothing changed between them, so the reruns did not cure it, and orreryd does not "+
				"run it again until the park is retried: %s",
			taskLabel(task.Seq), build.Stage, i+1, len(earlier), text,
		)}
	}
	wait := faultWait
	switch {
	case kind == faultRestarted:
		wait = 0
	case len(earlier) > 0:
		wait = min(max(faultWaitGrowth*task.Fault.Wait, faultWait), faultWaitMost)
	}
	next := build
	next.Rerun++
	fault := store.TaskFault{
		Position: buildPosition(task, next), Keys: append(slices.Clone(earlier), key), At: view.Now, Wait: wait,
	}
	return Action{Kind: ActFault, Next: next, Fault: &fault}
}

// faultWaiting returns the action for a build that a free rerun moved after a fault, while its unit has not begun and
// the rerun's wait has not passed: it waits out the rest, and the pass arms a wake for when it ends (ActBackoff). It
// reports false once the wait has passed, once the unit has begun, for a build the rerun did not move or that has moved
// since, and while the epic is paused or parked or the task's own park stands, whose units start nothing anyway.
func faultWaiting(view View) (Action, bool) {
	fault := view.Task.Fault
	if unitStopped(view) || fault.Position == "" {
		return Action{}, false
	}
	if fault.Position != buildPosition(view.Task, view.Task.Build) {
		return Action{}, false
	}
	if view.Step != nil || view.Run != nil || view.Repro != nil || len(view.ReproJudges) > 0 ||
		view.ordinaryCheck != nil {
		return Action{}, false
	}
	due := fault.At.Add(fault.Wait)
	if !view.Now.Before(due) {
		return Action{}, false
	}
	return Action{Kind: ActBackoff, Wait: due.Sub(view.Now)}, true
}
