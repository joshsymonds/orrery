package build

import (
	"context"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/failtext"
	"github.com/joshsymonds/orrery/internal/store"
)

// The private ordinary delivery (internal/ordinary) runs the red and green of a task whose every proof is a capture
// as engine-run node checks: the capture at the task's base, then at the implementer's commit, each kept as an
// immutable receipt under store.OrdinaryReceiptPath. No gatherer and no evidence judge run on the task's path; the
// independent verifier at release reads the receipts (store.Store.OrdinaryEvidence). Every other task, and every task
// outside that delivery, keeps the legacy evidence path.

// ordinaryUnit reports whether view's build is at a red or green unit the ordinary delivery runs as a node check.
func ordinaryUnit(view View) bool {
	stage := view.Task.Build.Stage
	return view.ordinary && (stage == StageRed || stage == StageGreen) && view.Task.OrdinaryCaptures()
}

// ordinaryRevision returns the commit the capture of build's unit runs at: its base at red, and the implementer's
// commit at green.
func ordinaryRevision(build store.TaskBuild) string {
	if build.Stage == StageRed {
		return build.Base
	}
	return build.Revision
}

// ordinaryCheckID returns the id of the capture check of the unit task's build is on, at rerun, in epic: the derived
// run id of the unit (RunID), which holds the task's scope, proof position, phase, attempt, rerun and item, with the
// commit the check runs at. The same inputs give the same id, so a check run again under its id is that check.
func ordinaryCheckID(epic string, task store.ChangeTask, rerun int64) string {
	build := task.Build
	run := RunID(unitScope(epic, task), task, build.Stage, build.Attempt, rerun)
	return digest(idNamespace, "ordinary", run, ordinaryRevision(build))[:idLength]
}

// decideOrdinary returns the action for an ordinary red or green unit. An item due after release advances with no
// capture. A unit with no check runs its capture, unless the unit is stopped, and a running check waits. A check lost
// at a restart reruns free (restartUnit). A check that did not run, or that exited store.EnvironmentExit, reruns the
// unit unless it repeats an earlier run of the unit at the same commit, which parks the task for the planner. Red is
// not a gate: a capture that ran moves on, with a note when it passed or timed out at the base. Green is: a capture
// that did not pass within its limit at the commit ends the try, and the orchestrator decides the next one.
func decideOrdinary(view View) Action {
	build := view.Task.Build
	if view.Task.RunItem(build.Stage).AfterRelease {
		if build.Stage == StageRed {
			return redAdvance(view, build, "")
		}
		return Action{Kind: ActMove, Next: greenAdvance(view.Task, build)}
	}
	check := view.ordinaryCheck
	if check == nil {
		if unitStopped(view) {
			return Action{Kind: ActNone}
		}
		return Action{
			Kind: ActOrdinaryCheck, ID: ordinaryCheckID(view.Epic, view.Task, build.Rerun),
			Revision: ordinaryRevision(build),
		}
	}
	if check.State != store.NodeEnded {
		return Action{Kind: ActNone}
	}
	unit := build.Stage + " capture"
	switch {
	case check.NotRun == store.LostAtRestart:
		return restartUnit(view)
	case check.NotRun != "":
		return ordinaryNotRun(view, unit, *check)
	case store.EnvironmentExited(check.Exit, check.TimedOut):
		return environmentRerun(view, unit, ordinaryRepeated(view), reproStderr(*check))
	case build.Stage == StageRed:
		return reassessBaseline(view, build, *check)
	case check.Exit != 0 || check.TimedOut:
		return spend(view, greenFailure(view.Task, ordinaryGreenFailure(*check)))
	}
	return Action{Kind: ActMove, Next: greenAdvance(view.Task, build)}
}

// The planned edit assumed a failing baseline. Give the planner the actual
// receipt before starting a writer. Park at the next position so a decision
// to continue consumes the existing receipt. A timeout has no result to
// consume, so a retry of that capture starts a fresh attempt.
func reassessBaseline(view View, build store.TaskBuild, check store.NodeCheck) Action {
	outcome := ordinaryRedOutcome(check)
	if check.TimedOut {
		build.Held = HeldParked
		return Action{
			Kind: ActPark,
			Next: build,
			Reason: fmt.Sprintf(
				"%s red: %s. retry_task repeats the incomplete capture.",
				proofLabel(view.Task),
				outcome,
			),
		}
	}
	action := redAdvance(view, build, outcome)
	if outcome == "" || action.Kind != ActMove {
		return action
	}
	next := action.Next
	next.Held = HeldParked
	return Action{
		Kind: ActPark,
		Next: next,
		Reason: fmt.Sprintf(
			"%s red: %s. Reassess the remaining work. retry_task continues from this receipt without repeating the capture.",
			proofLabel(view.Task),
			outcome,
		),
	}
}

// ordinaryRepeated returns the id of the first earlier check of view's unit that its check repeats, having exited
// store.EnvironmentExit the same way at the same commit (store.EnvironmentRepeated), and "" when none does.
func ordinaryRepeated(view View) string {
	for _, earlier := range view.ordinaryEarlier {
		if store.EnvironmentRepeated(*view.ordinaryCheck, earlier) {
			return earlier.ID
		}
	}
	return ""
}

// ordinaryNotRun returns the action for check, the capture of view's unit, which did not run: the unit reruns, unless
// an earlier check of the unit did not run for the same reason at the same commit. Nothing changed between the two, so
// the task parks for the planner, whose retry_task runs the unit again.
func ordinaryNotRun(view View, unit string, check store.NodeCheck) Action {
	next := view.Task.Build
	for _, earlier := range view.ordinaryEarlier {
		if earlier.NotRun != check.NotRun || earlier.Revision != check.Revision {
			continue
		}
		next.Held = HeldParked
		return Action{Kind: ActPark, Next: next, Reason: fmt.Sprintf(
			"%s %s %s did not run (%s), as the earlier check %s did not at the same commit, so nothing changed "+
				"between them and it was not run again",
			proofLabel(view.Task), unit, shellWords(check.Argv), check.NotRun, earlier.ID,
		)}
	}
	next.Rerun++
	return Action{Kind: ActMove, Next: next}
}

// ordinaryRedOutcome returns what a red capture that ran gives as a note: that it passed or timed out at the base,
// either of which means it does not show the change failing there, and "" when it failed there as red should.
func ordinaryRedOutcome(check store.NodeCheck) string {
	switch {
	case check.TimedOut:
		return fmt.Sprintf("the capture timed out at the base (check %s), so it does not show the change failing there",
			check.ID)
	case check.Exit == 0:
		return fmt.Sprintf("the capture passed at the base (exit 0, check %s), so it does not show the change failing "+
			"there", check.ID)
	}
	return ""
}

// ordinaryGreenFailure returns the failure of a green capture that did not pass at the commit: its command, its exit
// or its timeout, the check that holds it, and the newest lines of its output.
func ordinaryGreenFailure(check store.NodeCheck) string {
	ended := fmt.Sprintf("exited %d", check.Exit)
	if check.TimedOut {
		ended = "timed out"
	}
	failure := fmt.Sprintf("green capture %s %s at %s (check %s)", shellWords(check.Argv), ended, check.Revision,
		check.ID)
	for _, stream := range []struct{ name, text string }{{"stdout", check.Stdout}, {"stderr", check.Stderr}} {
		if tail := failtext.Tail(stream.text); tail != "" {
			failure += fmt.Sprintf("; its %s ends:\n%s", stream.name, tail)
		}
	}
	return failure
}

// nodeCheckLister lists the node checks of an epic in created order. *store.Store satisfies it; the ordinary delivery
// reads an implementer's baseline receipts through it.
type nodeCheckLister interface {
	NodeChecks(ctx context.Context, epic string) ([]store.NodeCheck, error)
}

// ordinaryBaseline returns the red receipt of each proof position of task in epic (store.OrdinaryBaseline).
func (r *Runner) ordinaryBaseline(ctx context.Context, epic string, task store.ChangeTask) ([]store.NodeCheck, error) {
	lister, ok := r.store.(nodeCheckLister)
	if !ok {
		return nil, errors.New("the build store lists no node checks, so the ordinary baseline cannot be read")
	}
	checks, err := lister.NodeChecks(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("read node checks of epic %s: %w", epic, err)
	}
	return store.OrdinaryBaseline(checks, task), nil
}

// ordinaryRedsComplete reports whether reds holds a red receipt for every proof position of task that is due before
// release.
func ordinaryRedsComplete(task store.ChangeTask, reds []store.NodeCheck) bool {
	if len(reds) != 1+len(task.AdditionalEvidence) {
		return false
	}
	for pos, red := range reds {
		at := task
		at.Build.ProofPos = int64(pos)
		if red.ID == "" && !at.RunItem(StageRed).AfterRelease {
			return false
		}
	}
	return true
}

// readOrdinary sets the parts of view an ordinary unit reads: its capture check by its derived id, and, when that
// check did not run or exited store.EnvironmentExit, the checks of the unit at each earlier rerun at the same attempt,
// which it is compared with.
func (r *Runner) readOrdinary(ctx context.Context, epic string, task store.ChangeTask, view *View) error {
	check, found, err := r.nodeCheck(ctx, ordinaryCheckID(epic, task, task.Build.Rerun))
	if err != nil || !found {
		return err
	}
	view.ordinaryCheck = &check
	if check.State != store.NodeEnded ||
		(check.NotRun == "" && !store.EnvironmentExited(check.Exit, check.TimedOut)) {
		return nil
	}
	for rerun := range task.Build.Rerun {
		earlier, ok, readErr := r.nodeCheck(ctx, ordinaryCheckID(epic, task, rerun))
		if readErr != nil {
			return readErr
		}
		if ok {
			view.ordinaryEarlier = append(view.ordinaryEarlier, earlier)
		}
	}
	return nil
}

// readOrdinaryReds sets view's ordinaryReds, the baseline receipts an ordinary task at implement needs before its
// implementer starts (checkingDue), when the task's implementer has not started and no refs snapshot is taken.
func (r *Runner) readOrdinaryReds(ctx context.Context, epic string, task store.ChangeTask, view *View) error {
	build := task.Build
	if !view.ordinary || build.Stage != StageImplement || view.Step != nil || build.Refs != "" ||
		!task.OrdinaryCaptures() {
		return nil
	}
	reds, err := r.ordinaryBaseline(ctx, epic, task)
	view.ordinaryReds = reds
	return err
}

// runOrdinaryCheck runs the capture of view's ordinary unit as the node check action names, at its revision, under
// the unit's receipt path, and reports whether it was stored. The check's end moves the epic's revision, which wakes
// the epic's flow, so the next pass decides it.
func (r *Runner) runOrdinaryCheck(ctx context.Context, epic store.ChangeRow, view View, action Action) bool {
	task := view.Task
	if r.checks == nil {
		r.failed(ctx, epic.ID, task.Seq, "run ordinary capture",
			errors.New("the runner has no checks to run an ordinary capture"))
		return false
	}
	item := task.RunItem(task.Build.Stage)
	_, err := r.checks.Run(ctx, store.NodeCheck{
		ID: action.ID, Epic: epic.ID, Revision: action.Revision, Argv: item.Capture, Limit: item.Limit,
		Path: store.OrdinaryReceiptPath(task.Seq, task.Generation, task.Build.Stage, task.Build.ProofPos),
	})
	if err != nil {
		r.failed(ctx, epic.ID, task.Seq, "run ordinary capture", err)
		return false
	}
	return true
}
