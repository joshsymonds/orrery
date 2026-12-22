package build

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/failtext"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// For tasks with executable captures, the engine records immutable checks at the
// base and candidate. Supplied files need the evidence service to collect them.
// Bound proof stages assess the checks before the task can advance.

// ordinaryUnit reports whether view's build is at a red or green unit the ordinary delivery runs as a node check.
func ordinaryUnit(view View) bool {
	stage := view.Task.Build.Stage
	return (stage == StageRed || stage == StageGreen) && view.Task.OrdinaryCaptures()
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
	return task.CaptureCheckID(epic, rerun)
}

// decideOrdinary returns the action for an ordinary red or green unit. An item due after release advances with no
// capture. A unit with no check runs its capture, unless the unit is stopped, and a running check waits. A check lost
// at a restart reruns free (restartUnit). A check that did not run, or that exited store.EnvironmentExit, reruns the
// unit unless it repeats an earlier run of the unit at the same commit, which parks the task for the planner. Red is
// reassessed if it passes or times out. A failed or timed-out green ends the try.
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
// consume. A checking version still needs its own failing baseline before
// settlement. In either case retry_task starts a fresh capture.
func reassessBaseline(view View, build store.TaskBuild, check store.NodeCheck) Action {
	outcome := ordinaryRedOutcome(check)
	_, checking := view.Task.Checking()
	if check.TimedOut || (checking && !checkingMeasurement(view.Task, check)) {
		if want := view.Task.RunItem(
			StageRed,
		).BaselineShows; checking && build.ProofPos > 0 && want != "" &&
			!check.TimedOut {
			outcome = unexpectedControl(want, check)
		}
		build.Held = HeldParked
		return Action{
			Kind: ActPark,
			Next: build,
			Reason: fmt.Sprintf(
				"%s red: %s. Reassess the remaining work. retry_task repeats the capture.",
				proofLabel(view.Task),
				outcome,
			),
		}
	}
	// The planner can predict a successful measurement on the unedited
	// base. This is a routing decision only. Witnesses and candidates have
	// separate decisions.
	if checking {
		return redAdvance(view, build, "")
	}
	if want := view.Task.RunItem(StageRed).BaselineShows; want != "" {
		if predictedSuccess(check, want) {
			return redAdvance(view, build, "")
		}
		outcome = unexpectedControl(want, check)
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

// Require a failing primary for the new version. An additional proof
// cannot change with the approach. Recheck its original prediction.
func checkingMeasurement(task store.ChangeTask, check store.NodeCheck) bool {
	if want := task.RunItem(StageRed).BaselineShows; task.Build.ProofPos > 0 && want != "" {
		return predictedSuccess(check, want)
	}
	return check.Exit != 0
}

func unexpectedControl(want string, check store.NodeCheck) string {
	return fmt.Sprintf("expected exit 0 showing %q, observed exit %d (check %s)", want, check.Exit, check.ID)
}

func predictedSuccess(check store.NodeCheck, want string) bool {
	return !check.TimedOut && check.Exit == 0 &&
		(strings.Contains(check.Stdout, want) || strings.Contains(check.Stderr, want))
}

// A park may have advanced to a sibling whose original measurement is
// still waiting for assessment. Preserve its identity on release. Refused
// measurements and checking versions require a fresh capture instead.
func retainedBaseline(view View) bool {
	task, check := view.Task, view.ordinaryCheck
	if task.Build.Stage != StageRed || task.Build.ProofPos == 0 || check == nil ||
		!task.MatchesCapture(view.Epic, *check) {
		return false
	}
	_, checking := task.Checking()
	_, refused := repeatOf(task.Build.NoVerdicts, baselineRefusalKey(view))
	return !checking && !refused
}

func baselineRefusalKey(view View) string {
	return noVerdictKey(view, StageRed, view.ordinaryCheck.ID, "refused")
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

// The holder session and its worktree include the new check ID on every
// attempt. Preserve the host, executable and error details for comparison.
func captureFailure(check store.NodeCheck) string {
	if check.ID == "" {
		return check.NotRun
	}
	return strings.ReplaceAll(check.NotRun, check.ID, "<check>")
}

// ordinaryNotRun returns the action for check, the capture of view's unit, which did not run: the unit reruns, unless
// an earlier check of the unit did not run for the same reason at the same commit. Nothing changed between the two, so
// the task parks for the planner, whose retry_task runs the unit again.
func ordinaryNotRun(view View, unit string, check store.NodeCheck) Action {
	next := view.Task.Build
	reason := captureFailure(check)
	for _, earlier := range view.ordinaryEarlier {
		if earlier.Revision != check.Revision || captureFailure(earlier) != reason {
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

// ordinaryBaseline returns the red receipt of each proof position of task in epic (store.OrdinaryBaseline).
func (r *Runner) ordinaryBaseline(ctx context.Context, epic string, task store.ChangeTask) ([]store.NodeCheck, error) {
	checks, err := r.store.OrdinaryChecks(ctx, epic, task, StageRed, task.Build.Base)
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
		if (red.ID == "" || red.TimedOut) && !at.RunItem(StageRed).AfterRelease {
			return false
		}
	}
	return true
}

// readOrdinary sets the parts of view an ordinary unit reads: its capture check by its derived id, and, when that
// check did not run or exited store.EnvironmentExit, the checks of the unit at each earlier rerun at the same attempt,
// which it is compared with.
func (r *Runner) readOrdinary(ctx context.Context, epic string, task store.ChangeTask, view *View) error {
	if task.Build.Stage == StageRed && task.RunItem(StageRed).AfterRelease {
		return checkPriorBaselines(*view)
	}
	check, found, err := r.nodeCheck(ctx, ordinaryCheckID(epic, task, task.Build.Rerun))
	if err != nil || !found {
		return err
	}
	view.ordinaryCheck = &check
	if check.State != store.NodeEnded {
		return nil
	}
	if resultErr := r.readOrdinaryResult(ctx, view); resultErr != nil {
		return resultErr
	}
	// A serial continuation must consume the same receipt that will
	// appear in the brief, just like the original parallel decision.
	if task.Build.Stage != StageRed || task.Build.ProofPos == 0 || task.Build.Held != "" || unitStopped(*view) {
		return nil
	}
	reds, err := r.ordinaryBaseline(ctx, epic, task)
	if err != nil {
		return err
	}
	view.ordinaryReds = reds
	if stale := currentBaseline(*view, reds[task.Build.ProofPos]); stale != nil {
		return stale
	}
	return checkPriorBaselines(*view)
}

func (r *Runner) readOrdinaryResult(ctx context.Context, view *View) error {
	task, epic, check := view.Task, view.Epic, *view.ordinaryCheck
	if check.NotRun == "" && !store.EnvironmentExited(check.Exit, check.TimedOut) {
		if check.TimedOut || (task.Build.Stage == StageGreen && check.Exit != 0) {
			return nil
		}
		if !task.MatchesCapture(epic, check) {
			return fmt.Errorf("task capture %s: %w", check.ID, proof.ErrStale)
		}
		return r.readTaskProof(ctx, view, check.ID)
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
	if build.Stage != StageImplement || view.Step != nil || build.Refs != "" ||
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
