package interpret

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// The roles a release step and its judge run under, read from the machine's role file.
const (
	roleRelease = "release"
	roleJudge   = "judge"
)

// releaseStepLabel starts the label a release step is named by: the word release and then its position.
const releaseStepLabel = "release "

// releaseWorktrees is the directory under the state directory that holds one directory per release step id, and
// releaseWorktree the worktree a release step runs in under its directory.
const (
	releaseWorktrees = "release-worktrees"
	releaseWorktree  = "wt"
)

// releaseDone is the end and the status a release step or judge ends done with.
const releaseDone = "done"

// releaseStepSchema is the schema a release step returns: its status, the commit HEAD is at, every commit it added and
// the evidence of its effect.
const releaseStepSchema = `{"type":"object","properties":{"status":{"type":"string","enum":["done","blocked"]},` +
	`"commit":{"type":"string"},"commits":{"type":"array","items":{"type":"string"}},"evidence":{"type":"string"}},` +
	`"required":["status"]}`

// releaseJudgeSchema is the schema the judge returns: whether the release is released, and each postcondition the
// evidence does not cover.
const releaseJudgeSchema = `{"type":"object","properties":{"status":{"type":"string","enum":["done"]},` +
	`"released":{"type":"boolean"},"uncovered":{"type":"array","items":{"type":"string"}}},` +
	`"required":["status","released","uncovered"]}`

// releaseStepResult is the structured return of a release step, as the step stores it.
type releaseStepResult struct {
	Commits  []string `json:"commits"`
	Evidence string   `json:"evidence"`
}

// releaseJudgeResult is the structured return of a release judge, as the judge stores it.
type releaseJudgeResult struct {
	Released  bool     `json:"released"`
	Uncovered []string `json:"uncovered"`
}

// releaseStepPosition returns the position of the release step label names, and whether label names one.
func releaseStepPosition(label string) (int64, bool) {
	digits, ok := strings.CutPrefix(label, releaseStepLabel)
	if !ok {
		return 0, false
	}
	position, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || position < 1 {
		return 0, false
	}
	return position, true
}

// releaseStepAt returns the release step at position of epic.
func releaseStepAt(epic store.ChangeRow, position int64) (store.EpicReleaseStep, error) {
	if position > int64(len(epic.ReleaseSteps)) {
		return store.EpicReleaseStep{}, fmt.Errorf("epic %s has no release step %d", epic.ID, position)
	}
	return epic.ReleaseSteps[position-1], nil
}

// takesProjectSteps reports whether an epic whose stored release steps are steps takes the project file's steps at each
// candidate. That is an epic whose steps all came from the project file (store.ReleaseSourceProject), and a pre-source
// epic, whose steps all have no source, that stores a kind the engine no longer carries out: its steps came from the
// project file, and the file's steps are the ones its release runs now. Any other epic keeps its stored steps, and so
// does one with no steps.
func takesProjectSteps(steps []store.EpicReleaseStep) bool {
	if len(steps) == 0 {
		return false
	}
	if allSource(steps, store.ReleaseSourceProject) {
		return true
	}
	return allSource(steps, "") && slices.ContainsFunc(steps, func(step store.EpicReleaseStep) bool {
		return kindRemoved(step.Kind)
	})
}

// keepsStoredSteps reports whether a release may go on by steps, its stored steps, when its candidate's steps cannot be
// read at a step's start: each step came from the project file, and this engine refuses none of them (refusedStep).
func keepsStoredSteps(steps []store.EpicReleaseStep) bool {
	return len(steps) > 0 && allSource(steps, store.ReleaseSourceProject) &&
		!slices.ContainsFunc(steps, func(step store.EpicReleaseStep) bool { return refusedStep(step) != "" })
}

// allSource reports whether every step of steps has source as its source.
func allSource(steps []store.EpicReleaseStep, source string) bool {
	return !slices.ContainsFunc(steps, func(step store.EpicReleaseStep) bool { return step.Source != source })
}

// kindRemoved reports whether kind is one the engine no longer carries out: a stored kind that is neither empty nor one
// of releasestep.Kinds.
func kindRemoved(kind string) bool {
	return kind != "" && !slices.Contains(releasestep.Kinds(), kind)
}

// takeProjectSteps is takeProjectStepsOn for the candidate's record, which reads the file on the epic's host.
func (r *Runner) takeProjectSteps(
	ctx context.Context, epic store.ChangeRow, act Action, candidate string, at time.Time, atStart bool,
) (store.ChangeRow, bool, error) {
	return r.takeProjectStepsOn(ctx, epic, act, candidate, at, atStart, false)
}

// takeProjectStepsOn makes the release steps of epic the ones its project file holds at candidate, when epic takes the
// project file's steps (takesProjectSteps), and returns the epic with them and with the file's then. The file is read
// on the controller's host when controller is set, for a step that does the controller's work, and on the epic's host
// otherwise (hostFor). The steps are stored (store.ReplaceReleaseSteps) when they, or the then, differ from the stored
// ones; a run keeps its position, so a step already met stays met. A file that refuses, by a parse error or a kind the
// engine no longer carries out, or that holds no release table, stops the release at the run act names with its reason
// (store.StopRelease), and current is false, so the caller goes no further. A read that fails on the host
// (enginehost.ErrReleaseStepsUnread) stops the release the same way, except at a step's start (atStart) when the epic
// holds the file's steps from candidate's record and this engine refuses none of them (keepsStoredSteps): the release
// then goes on by those steps, so a host that cannot answer the read yet, as one whose build is older than the
// controller's during the release that updates it, does not stop the release that would update it. Any other epic
// returns unchanged and current.
func (r *Runner) takeProjectStepsOn(
	ctx context.Context, epic store.ChangeRow, act Action, candidate string, at time.Time, atStart, controller bool,
) (store.ChangeRow, bool, error) {
	if !takesProjectSteps(epic.ReleaseSteps) {
		return epic, true, nil
	}
	host, err := r.hostFor(epic, controller)
	if err != nil {
		return epic, false, fmt.Errorf("read release steps of epic %s at candidate %s: %w", epic.ID, candidate, err)
	}
	read := enginehost.ProjectReleaseSteps
	if controller {
		read = enginehost.ProjectReleaseStepsOnController
	}
	steps, then, found, err := read(ctx, host, epic.Repository, candidate)
	if atStart && errors.Is(err, enginehost.ErrReleaseStepsUnread) && keepsStoredSteps(epic.ReleaseSteps) {
		r.logger.WarnContext(ctx, "release goes on by its stored steps: the candidate's steps could not be read",
			"epic", epic.ID, "candidate", candidate, "err", err)
		return epic, true, nil
	}
	reason := ""
	switch {
	case err != nil:
		reason = err.Error()
	case !found:
		reason = fmt.Sprintf(
			"candidate %s has no release table in its project file, so the release has no steps to run", candidate,
		)
	}
	if reason != "" {
		if err = r.store.StopRelease(ctx, epic.ID, act.Path, act.Run.Attempt, reason, at); err != nil {
			return epic, false, fmt.Errorf("stop release of epic %s: %w", epic.ID, err)
		}
		return epic, false, nil
	}
	if sameReleaseSteps(epic.ReleaseSteps, steps) && then == epic.ReleaseThen {
		return epic, true, nil
	}
	if err = r.store.ReplaceReleaseSteps(ctx, epic.ID, steps, then); err != nil {
		return epic, false, fmt.Errorf("store release steps of epic %s from candidate %s: %w", epic.ID, candidate, err)
	}
	epic.ReleaseSteps, epic.ReleaseThen = steps, then
	return epic, true, nil
}

// takeStartSteps is takeProjectSteps for a release step that starts: it reads the candidate the release runs from only
// when epic takes the project file's steps, since an epic that keeps its stored steps needs no candidate. controller
// says the step runs on the controller (see takeProjectSteps).
func (r *Runner) takeStartSteps(
	ctx context.Context, epic store.ChangeRow, act Action, at time.Time, controller bool,
) (store.ChangeRow, bool, error) {
	if !takesProjectSteps(epic.ReleaseSteps) {
		return epic, true, nil
	}
	candidate, err := r.releaseCandidate(ctx, epic.ID)
	if err != nil {
		return epic, false, err
	}
	return r.takeProjectStepsOn(ctx, epic, act, candidate, at, true, controller)
}

// onController reports whether step does the controller's work (releasestep.OnController), so it runs on the
// controller's own host.
func onController(step store.EpicReleaseStep) bool {
	return releasestep.OnController(step.Kind, step.Params)
}

// storedOnController reports whether the release step stored at position of epic does the controller's work, which is
// whether a start at position reads the candidate's steps on the controller. The candidate's step at position is not
// known until it is read, so the stored one decides where the read is made. A position the stored steps do not hold is
// read on the epic's host.
func storedOnController(epic store.ChangeRow, position int64) bool {
	return position >= 1 && position <= int64(len(epic.ReleaseSteps)) && onController(epic.ReleaseSteps[position-1])
}

// readStartStep returns the release step at position of epic as the steps the release now holds give it, with the epic
// that holds them, and whether the step starts. The steps are read as takeStartSteps reads them, on the controller when
// the step stored at position does the controller's work (storedOnController). A candidate that holds fewer steps than
// position leaves no step to start, since the next decision walks the steps it holds. A step the engine refuses is
// recorded failed with its refusal, and does not start.
func (r *Runner) readStartStep(
	ctx context.Context, epic store.ChangeRow, act Action, position int64, at time.Time,
) (store.ChangeRow, store.EpicReleaseStep, bool, error) {
	epic, current, err := r.takeStartSteps(ctx, epic, act, at, storedOnController(epic, position))
	if err != nil || !current {
		return epic, store.EpicReleaseStep{}, false, err
	}
	if position > int64(len(epic.ReleaseSteps)) {
		return epic, store.EpicReleaseStep{}, false, nil
	}
	step := epic.ReleaseSteps[position-1]
	if refusal := refusedStep(step); refusal != "" {
		return epic, step, false, r.recordStepFailure(ctx, epic, act, position, step, at, refusal)
	}
	return epic, step, true, nil
}

// sameReleaseSteps reports whether stored and read hold the same steps in the same order, each as sameReleaseStep
// reports.
func sameReleaseSteps(stored, read []store.EpicReleaseStep) bool {
	return slices.EqualFunc(stored, read, sameReleaseStep)
}

// sameReleaseStep reports whether stored and read have the same text, kind, source and parameters.
func sameReleaseStep(stored, read store.EpicReleaseStep) bool {
	return stored.Step == read.Step && stored.Target == read.Target && stored.Undo == read.Undo &&
		stored.Kind == read.Kind && stored.Source == read.Source && sameParams(stored.Params, read.Params)
}

// sameParams reports whether stored and read set the same parameters. A parameter that is unset and one set to nothing
// are the same, as the store holds them.
func sameParams(stored, read releasestep.Params) bool {
	return stored.Branch == read.Branch && stored.Prefix == read.Prefix && stored.On == read.On &&
		stored.Limit == read.Limit && slices.Equal(stored.Run, read.Run) && slices.Equal(stored.Check, read.Check)
}

// refusedStep returns the refusal releasestep.Problem gives step, as its field and its reason, or "" when the engine
// accepts it. A stored step of a kind the engine no longer carries out is refused at its kind, so a contract's such
// step fails at its start (startReleaseStep). A step of a kind the engine carries out whose stored parameters its kind
// refuses is not refused here: it starts with the parameters of its kind's step in the candidate's project file, or
// fails naming why there are none (startKindStep).
func refusedStep(step store.EpicReleaseStep) string {
	if step.Kind != "" && !kindRemoved(step.Kind) {
		return ""
	}
	field, reason := releasestep.Problem(step.Kind, step.Params)
	if field == "" {
		return ""
	}
	return field + ": " + reason
}

// releaseCandidate returns the candidate the release of epic runs from: the head of the latest candidate run that
// passed at an attempt after the last replan, which is the one the release kind decides its steps from.
func (r *Runner) releaseCandidate(ctx context.Context, epic string) (string, error) {
	flow, err := r.store.EpicFlow(ctx, epic)
	if err != nil {
		return "", fmt.Errorf("read epic %s: %w", epic, err)
	}
	replanned := store.LastReplan(flow.Releases)
	for _, run := range slices.Backward(flow.Releases) {
		if run.Part == store.ReleasePartCandidate && run.Passed && run.Attempt > replanned {
			return run.Head, nil
		}
	}
	return "", fmt.Errorf("epic %s has no passed candidate to start a release step from", epic)
}

// releaseStepDir returns the directory the worktree of the release step id is under. A runner with no state directory
// has nowhere to put one, so it is an error.
func (r *Runner) releaseStepDir(id string) (string, error) {
	if r.stateDir == "" {
		return "", errors.New("the runner was not given a state directory")
	}
	return filepath.Join(r.stateDir, releaseWorktrees, id), nil
}

// startReleaseStep starts the release step act names, at the start revision act names. The step is read from the
// release steps the candidate holds, when the epic takes the project file's steps (takeProjectSteps), so a release
// whose earlier steps ran under an older engine carries on by the candidate's steps from this one. A step the engine
// refuses records its refusal as the step's failure. A step that names a kind starts as the check startKindStep makes.
// Any other step starts as an unowned writing step in a worktree of its own, detached at that commit. The first step
// starts only once origin's main is verified to be in its candidate, whether the candidate was passed at an earlier
// attempt or recorded at this one, since origin's main may have moved past it while its release integrator ran. Its
// role, worktree or start refused for good records the step as failed at once, and the release stops at it on its next
// decision.
func (r *Runner) startReleaseStep(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	position, ok := releaseStepPosition(act.Items[0])
	if !ok {
		return releaseRefused(act)
	}
	if _, err := releaseStepAt(epic, position); err != nil {
		return err
	}
	start := act.Items[1]
	if position == 1 {
		current, verifyErr := r.verifyCandidate(ctx, epic, act, start, at)
		if verifyErr != nil || !current {
			return verifyErr
		}
	}
	epic, step, startable, err := r.readStartStep(ctx, epic, act, position, at)
	if err != nil || !startable {
		return err
	}
	if step.Kind != "" {
		return r.startKindStep(ctx, epic, act, position, step, at)
	}
	return r.startReleaseAgent(ctx, epic, act, position, step, at)
}

func (r *Runner) startReleaseAgent(
	ctx context.Context,
	epic store.ChangeRow,
	act Action,
	position int64,
	step store.EpicReleaseStep,
	at time.Time,
) error {
	id, start := act.IDs[0], act.Items[1]
	dir, err := r.releaseStepDir(id)
	if err != nil {
		return err
	}
	role, err := roles.Get(r.getenv, roleRelease)
	if err != nil {
		return r.failReleaseStep(ctx, epic, act, position, step, at, err)
	}
	host, err := r.hostFor(epic, onController(step))
	if err != nil {
		return r.failReleaseStep(ctx, epic, act, position, step, at, err)
	}
	wt := filepath.Join(dir, releaseWorktree)
	if err = build.AddWorktree(ctx, host, epic.Repository, wt, start); err != nil {
		return r.failReleaseStep(ctx, epic, act, position, step, at, err)
	}
	if ready, proofErr := r.releaseBarrier(ctx, epic, act, position, "", at); proofErr != nil || !ready {
		return errors.Join(proofErr, build.RemoveWorktrees(ctx, host, epic.Repository, dir))
	}
	_, err = r.steps.Start(ctx, enginehost.StepStart{
		ID: id, Agent: role.Name, Prompt: releaseStepPrompt(step, start, epic), Schema: releaseStepSchema,
		Workspace: wt, Revision: start, Unowned: true, DoneValue: releaseDone, Epic: epic.ID,
		Task: releaseStepTask(act, position, id), Purpose: fmt.Sprintf("Release step %d: %s.", position, step.Step),
		Role: "release-step",
	})
	if err == nil {
		return nil
	}
	if !refusedForGood(err) {
		return fmt.Errorf("start release step %s: %w", id, err)
	}
	return errors.Join(
		r.failReleaseStep(ctx, epic, act, position, step, at, err),
		build.RemoveWorktrees(ctx, host, epic.Repository, dir),
	)
}

// startKindStep starts the release step at position of epic, which names a kind, as a check of the release run act
// names, stored under act's id, so the release reads the check as the step's work. The check runs `orrery release-step`
// with the step's kind and parameters (releasestep.Argv) under a holder, in a worktree of the epic's repository detached
// at act's start, within the kind's limit (releasestep.Limit). A kind that does the controller's work runs on the
// controller's own host (releasestep.OnController), and any other on the epic's host. The argv names Orrery's binary as
// hostexec.Orrery, so the host the check runs on runs its own orrery, never a path only the controller has. That command
// carries out the step's mechanics and checks its postcondition in code, and the step passes when it exits 0
// (recordKindStep). The command names the epic's title as the change. A step whose stored parameters its kind refuses
// (releasestep.Problem) runs with the parameters of the step of its kind in the project file at act's start
// (candidateKindParams), and its text, target and undo stay as stored; when that file gives none the kind accepts, the
// step is recorded failed naming the stored refusal and why the file gave none.
func (r *Runner) startKindStep(
	ctx context.Context, epic store.ChangeRow, act Action, position int64, step store.EpicReleaseStep, at time.Time,
) error {
	start := act.Items[1]
	params := step.Params
	if field, reason := releasestep.Problem(step.Kind, params); field != "" {
		candidate, err := r.candidateKindParams(ctx, epic, start, position, step)
		if err != nil {
			return r.failReleaseStep(ctx, epic, act, position, step, at, fmt.Errorf(
				"its stored parameters are refused by its kind %s (%s: %s), and %w", step.Kind, field, reason, err))
		}
		params = candidate
	}
	check := store.NodeCheck{
		ID: act.IDs[0], Epic: epic.ID, Path: act.Path, Revision: start,
		Argv:         releasestep.Argv(step.Kind, params, start, epic.Title),
		Limit:        int64(releasestep.Limit(step.Kind, params) / time.Second),
		OnController: releasestep.OnController(step.Kind, params),
	}
	if ready, err := r.releaseBarrier(ctx, epic, act, position, params.Branch, at); err != nil || !ready {
		return err
	}
	if _, err := r.checks.Run(ctx, check); err != nil {
		return fmt.Errorf("start release step %d of epic %s: %w", position, epic.ID, err)
	}
	return nil
}

// candidateKindParams returns the parameters of the release step of step's kind at position in the project file of
// epic's repository at start, the release candidate, read on the host the step runs on (hostFor): the controller's for
// a step that does the controller's work, which fetches the candidate there
// (enginehost.ReadProjectReleaseStepOnController), and the epic's otherwise (enginehost.ReadProjectReleaseStep). It
// returns why it gives none when the host or the file cannot be read, the file does not parse, the file holds no step
// of that kind to take, or the kind refuses that step's parameters too.
func (r *Runner) candidateKindParams(
	ctx context.Context, epic store.ChangeRow, start string, position int64, step store.EpicReleaseStep,
) (releasestep.Params, error) {
	kind, controller := step.Kind, onController(step)
	host, err := r.hostFor(epic, controller)
	if err != nil {
		return releasestep.Params{}, fmt.Errorf("the candidate's project file could not be read: %w", err)
	}
	read := enginehost.ReadProjectReleaseStep
	if controller {
		read = enginehost.ReadProjectReleaseStepOnController
	}
	params, found, err := read(ctx, host, epic.Repository, start, position, kind)
	if err != nil {
		return releasestep.Params{}, fmt.Errorf("the candidate's project file at %s gives none: %w", start, err)
	}
	if !found {
		return releasestep.Params{}, fmt.Errorf(
			"the candidate %s holds no project file with a %s step at position %d or as its only %s step",
			start, kind, position, kind)
	}
	if field, reason := releasestep.Problem(kind, params); field != "" {
		return releasestep.Params{}, fmt.Errorf(
			"the %s step of the candidate's project file at %s is refused too (%s: %s)", kind, start, field, reason)
	}
	return params, nil
}

// releaseStepTask returns the task the start of the release step at position, under id, carries. The rows of a release
// read a step under its run's id, so a step under any other id, such as the first step of a candidate prepared again,
// carries the release run's path as its task, as the release reviewer's start does, and is read under that path. Any
// other step carries no task.
func releaseStepTask(act Action, position int64, id string) string {
	own := store.NodeWorkID(act.Run.ID, act.Run.Attempt, fmt.Sprintf("%s%d", releaseStepLabel, position))
	if id == own {
		return ""
	}
	return act.Path
}

// failReleaseStep records the release step act names as a failed run of its attempt, with the reason it did not start.
func (r *Runner) failReleaseStep(
	ctx context.Context, epic store.ChangeRow, act Action, position int64, step store.EpicReleaseStep, at time.Time,
	cause error,
) error {
	return r.recordStepFailure(ctx, epic, act, position, step, at, "the step did not start: "+cause.Error())
}

// recordStepFailure records the release step at position, which act starts, as a failed run of its attempt with reason.
// The release stops at the step on its next decision.
func (r *Runner) recordStepFailure(
	ctx context.Context, epic store.ChangeRow, act Action, position int64, step store.EpicReleaseStep, at time.Time,
	reason string,
) error {
	run := store.ReleaseRun{
		Part: store.ReleasePartStep, Position: position, Attempt: act.Run.Attempt, Step: step.Step, Start: act.Items[1],
		Reason: reason, At: at,
	}
	if err := r.store.RecordRelease(ctx, epic.ID, run); err != nil {
		return fmt.Errorf("record release step %d of epic %s: %w", position, epic.ID, err)
	}
	return nil
}

// releaseStepPrompt returns the prompt of a release step: the one step, its target and undo, the release's
// postconditions then, the commit it starts at, what it may not do, that it never moves a target back past the commit
// (releaseHeldRule), how a judge decides the postconditions from the evidence the step returns, and the epic's
// Decisions section (withDecisions).
func releaseStepPrompt(step store.EpicReleaseStep, start string, epic store.ChangeRow) string {
	return withDecisions(fmt.Sprintf("Carry out this one release step and no other: %s.\n\n"+
		"Its target is %s, and its undo is %s.\n\n"+
		"The release promises: %s\n\n"+
		"This worktree is checked out detached at %s, the commit the step starts from.\n\n"+
		"Do only this step. Do not carry out any other release step.\n\n"+
		"Use the shell directly for lightweight inspection when permitted. Use command_start for builds, suites and substantial or uncertain load unless the owner explicitly authorizes direct execution within scope. Continue independently until command_end or block with command_wait, "+
		"then read command_result. Estimates guide admission only.\n"+
		"To stream scheduled work use `orrery command run --limit S -- "+
		"COMMAND ARGS...` from this worktree, the command written as it is in a shell there and S its limit in seconds. "+
		"`orrery command run` waits for a machine with room, prints the command's output and exits with the command's "+
		"exit status. "+
		"Estimate unfamiliar work before `--` with optional `--cores N --memory BYTES --gpus N --vram BYTES`; "+
		"omit unknowns and revise from prior pairs, completion errors (actual minus submitted) and `run_estimates`.\n\n"+
		releaseHeldRule+" So when the step's target already holds or runs a commit or build that contains the commit "+
		"the step starts from, the step's postcondition is met: carry out nothing that would replace it with an "+
		"older one, such as installing or deploying the step's own build over a newer one, and return status done with "+
		"evidence naming what the target holds and that it contains the start commit.\n\n"+
		"When the step is carried out, return status done. Return commits as the full id of every commit you "+
		"added on top of %s, and an empty list when you added none. Return commit as the full id of HEAD. "+
		"Return evidence showing the effect of the step: what changed and where it can be seen. If you cannot "+
		"carry out the step, return status blocked with evidence of why.\n\n"+
		"A judge then decides whether the release met its postconditions from the evidence its steps return and "+
		"read-only checks of its own. So the evidence this step returns should show each postcondition this step "+
		"affects, with the output that proves it, such as the command this step ran and that command's output.",
		step.Step, step.Target, step.Undo, epic.ReleaseThen, start, start), epic)
}

// withDecisions returns text with the epic's Decisions section after it: a line break, then a blank line, then the
// `## Decisions` heading and each line planner.DecisionsSummary gives of epic, or None. when there is none. It is the
// section the release integrator's prompt has (release_integrator_prompt.go), and a release prompt holds it from the
// decisions the epic has when the prompt is made, so a decision made after a step started does not reach that step.
func withDecisions(text string, epic store.ChangeRow) string {
	var out strings.Builder
	out.WriteString(text)
	out.WriteString("\n")
	planner.WriteSection(&out, "Decisions", planner.DecisionsSummary(epic, math.MaxInt64, ""))
	return out.String()
}

// releaseHeldRule is how a release step and the judge read a postcondition that names the released commit: a target
// that has moved past the commit still holds it, since another release may have shipped a newer commit that contains
// it while this one ran.
const releaseHeldRule = "A postcondition that names the released commit is met by any commit or build that contains " +
	"it: origin's main, a tag or a running build that has moved past the released commit still holds it, since a " +
	"later release may have shipped a newer commit that contains it."

// recordReleaseStep records the release step act names once its work has ended. A step that names a kind is recorded
// from its check (recordKindStep). Any other step passes only when it ended done and HEAD descends from its start.
// Otherwise it is recorded failed with the reason named. Its worktree is removed once the run is recorded. The first
// step's failure is not recorded when origin's main has moved past the candidate it started from, since that is no
// failure of the release: redoCandidate marks the candidate stale instead. A check of origin's main that errors records
// the failure with the error named, and the release stops.
func (r *Runner) recordReleaseStep(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	position, ok := releaseStepPosition(act.Items[0])
	if !ok {
		return releaseRefused(act)
	}
	step, err := releaseStepAt(epic, position)
	if err != nil {
		return err
	}
	if step.Kind != "" {
		return r.recordKindStep(ctx, epic, act, position, step, at)
	}
	id, start := act.IDs[0], act.Items[1]
	row, err := r.storedStep(ctx, epic.ID, id)
	if err != nil {
		return err
	}
	dir, err := r.releaseStepDir(id)
	if err != nil {
		return err
	}
	host, err := r.hostOf(epic)
	if err != nil {
		return err
	}
	wt := filepath.Join(dir, releaseWorktree)
	result, decodeReason := decodeReturn[releaseStepResult](row.Result)
	head, reason, err := releaseStepEnd(ctx, host, wt, start, row, decodeReason)
	if err != nil {
		return err
	}
	if position == 1 && reason != "" {
		var stale bool
		if reason, stale, err = r.staleFirstStep(ctx, host, epic, act, start, reason, at); err != nil || stale {
			return errors.Join(err, removeReleaseWorktree(ctx, host, epic, act, dir))
		}
	}
	run := store.ReleaseRun{
		Part:     store.ReleasePartStep,
		Position: position,
		Attempt:  act.Run.Attempt,
		Step:     step.Step,
		Start:    start,
		Head:     head,
		End:      row.End,
		Commits:  result.Commits,
		Evidence: result.Evidence,
		Passed:   reason == "",
		Reason:   reason,
		At:       at,
	}
	if err = r.store.RecordRelease(ctx, epic.ID, run); err != nil {
		return fmt.Errorf("record release step %d of epic %s: %w", position, epic.ID, err)
	}
	return removeReleaseWorktree(ctx, host, epic, act, dir)
}

// removeReleaseWorktree removes the worktree of the release step act names, which is under dir.
func removeReleaseWorktree(
	ctx context.Context,
	host hostexec.Host,
	epic store.ChangeRow,
	act Action,
	dir string,
) error {
	if err := build.RemoveWorktrees(ctx, host, epic.Repository, dir); err != nil {
		return fmt.Errorf("remove worktree of release step %s: %w", act.IDs[0], err)
	}
	return nil
}

// staleFirstStep handles the first release step act names, which failed for reason from the candidate start, and
// returns the reason the step is recorded failed with and whether it is not recorded at all. When origin's main has
// moved past the candidate, the failure is no failure of the release, so no failed run is recorded for it: the
// candidate is marked stale at act's attempt, and the release prepares it again, merged with origin's main, gates,
// reviews and starts its first step under a new generation. When origin's main is in the candidate, the step's failure
// stands as reason gives it. A check of origin's main that errors adds the error to the reason, and the failure stands.
func (r *Runner) staleFirstStep(
	ctx context.Context, host hostexec.Host, epic store.ChangeRow, act Action, start, reason string, at time.Time,
) (string, bool, error) {
	contained, failure := r.originHeld(ctx, host, epic, start, act.Run.Attempt)
	switch {
	case failure != "":
		return reason + "; origin's main could not be checked against the step's start: " + failure, false, nil
	case contained:
		return reason, false, nil
	}
	stale := fmt.Sprintf("release step 1 failed after origin's main moved past candidate %s: %s", start, reason)
	if err := r.store.MarkCandidateStale(ctx, epic.ID, act.Path, act.Run.Attempt, start, stale, at); err != nil {
		return "", false, fmt.Errorf("mark candidate %s of epic %s stale: %w", start, epic.ID, err)
	}
	return reason, true, nil
}

// originHeld checks the exact selection for an active release. A failed
// push can lose its lease to a commit already contained in the candidate.
func (r *Runner) originHeld(
	ctx context.Context, host hostexec.Host, epic store.ChangeRow, start string, attempt int64,
) (bool, string) {
	policy, err := r.store.ReleasePolicy(ctx, epic.ID)
	if err != nil {
		return false, err.Error()
	}
	if policy != nil {
		flow, readErr := r.store.EpicFlow(ctx, epic.ID)
		if readErr != nil {
			return false, readErr.Error()
		}
		selection, selectionErr := store.ReleaseProofSelection(flow.Releases, attempt, start)
		if selectionErr != nil {
			return false, selectionErr.Error()
		}
		target, current, fetchErr := r.fetchOrigin(ctx, host, epic, releaseRef(epic, "origin"))
		if fetchErr != nil {
			return false, fetchErr.Error()
		}
		return selection.Target == target && (current == selection.Origin || current == start), ""
	}
	contained, err := r.candidateContainsOrigin(ctx, host, epic, start)
	if err != nil {
		return false, err.Error()
	}
	return contained, ""
}

// releaseCheckFailed is the end a release step that names a kind is recorded with when its check did not pass. One that
// passed is recorded with releaseDone.
const releaseCheckFailed = "failed"

// recordKindStep records the release step at position of epic, which names a kind, once its check has ended. The step
// passes when the check ran, did not time out and exited 0, which `orrery release-step` does only once it has checked
// the step's postcondition in code and found it held. Its evidence is what the check wrote to its stdout, the facts that
// show the postcondition. A tag step that passed also records the tag its facts name (releasestep.ReleasedTag). It
// added no commit, so its head is its start. Otherwise it is recorded failed with the reason kindStepReason names. The
// first step's failure is handled as staleFirstStep does.
func (r *Runner) recordKindStep(
	ctx context.Context, epic store.ChangeRow, act Action, position int64, step store.EpicReleaseStep, at time.Time,
) error {
	start := act.Items[1]
	check, err := r.store.NodeCheck(ctx, act.IDs[0])
	if err != nil {
		return fmt.Errorf("read the check of release step %d of epic %s: %w", position, epic.ID, err)
	}
	reason := kindStepReason(check)
	if position == 1 && reason != "" {
		host, hostErr := r.hostOf(epic)
		if hostErr != nil {
			return hostErr
		}
		var stale bool
		if reason, stale, err = r.staleFirstStep(ctx, host, epic, act, start, reason, at); err != nil || stale {
			return err
		}
	}
	end := releaseDone
	if reason != "" {
		end = releaseCheckFailed
	}
	run := store.ReleaseRun{
		Part: store.ReleasePartStep, Position: position, Attempt: act.Run.Attempt, Step: step.Step, Start: start,
		Head: start, End: end, Evidence: strings.TrimSpace(check.Stdout), Passed: reason == "", Reason: reason, At: at,
	}
	if step.Kind == releasestep.KindTag && run.Passed {
		run.Tag, _ = releasestep.ReleasedTag(check.Stdout)
	}
	if err = r.store.RecordRelease(ctx, epic.ID, run); err != nil {
		return fmt.Errorf("record release step %d of epic %s: %w", position, epic.ID, err)
	}
	return nil
}

// kindStepReasonLines is how many of the newest non-blank lines of each of a failed check's stdout and stderr its reason
// keeps.
const kindStepReasonLines = 20

// kindStepReason returns why the check of a release step that names a kind did not pass, or "" when it did: the reason
// it did not run, its limit when it ran past it, or the status it exited with, then the newest lines it wrote to its
// stdout and to its stderr, where the command says why the step failed. A check that ran past its limit also names the
// command it ran, its argv, which for a command step holds its check and its run, under a line that starts command:. A
// stream with no line to show is left out.
func kindStepReason(check store.NodeCheck) string {
	switch {
	case check.NotRun != "":
		return "the step did not run: " + check.NotRun
	case check.TimedOut:
		return fmt.Sprintf("the step ran past its limit of %ds", check.Limit) + commandLine(check.Argv) +
			outputBlock("stdout", check.Stdout) + outputBlock("stderr", check.Stderr)
	case check.Exit != 0:
		return fmt.Sprintf("the step exited %d", check.Exit) +
			outputBlock("stdout", check.Stdout) + outputBlock("stderr", check.Stderr)
	}
	return ""
}

// commandLine returns the line that names the command a check ran: argv as one line, each element separated by a space,
// under a newline. It is "" when argv is empty.
func commandLine(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	return "\ncommand: " + strings.Join(argv, " ")
}

// outputBlock returns the block of a failed check's reason that shows the newest kindStepReasonLines non-blank lines of
// text, which the check wrote to the stream name, under a line that names the stream. It is "" when text holds no
// non-blank line.
func outputBlock(name, text string) string {
	lines := lastLines(text, kindStepReasonLines)
	if lines == "" {
		return ""
	}
	return "\n" + name + ":\n" + lines
}

// releaseStepEnd returns the HEAD of the release step whose row is row, which ran in worktree wt on host from start, and
// why it did not pass, or "" when it did. A step that did not end done is named by its end, and its HEAD is not read. A
// step that ended done whose worktree cannot be read is named as lost, with HEAD "".
func releaseStepEnd(
	ctx context.Context, host hostexec.Host, wt, start string, row store.StepRow, decodeReason string,
) (string, string, error) {
	if row.End != releaseDone {
		return "", releaseEndReason("step", row), nil
	}
	head, err := gitOutput(ctx, host, wt, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", fmt.Sprintf("step ended done, but its worktree is gone, so HEAD cannot be read: %v", err), nil
	}
	head = strings.TrimSpace(head)
	reason, err := releaseStepReason(ctx, host, wt, start, head, decodeReason)
	return head, reason, err
}

// releaseStepReason returns why the release step that ended done, ran in worktree wt on host from start and has HEAD
// head did not pass. decodeReason says why its return did not decode, or is "" when it did. It returns "" when the step
// passed. Otherwise the first check it fails is named.
func releaseStepReason(ctx context.Context, host hostexec.Host, wt, start, head, decodeReason string) (string, error) {
	if decodeReason != "" {
		return decodeReason, nil
	}
	descends, err := isAncestor(ctx, host, wt, start, head)
	if err != nil {
		return "", err
	}
	if !descends {
		return fmt.Sprintf("HEAD %s does not descend from the step's start %s", head, start), nil
	}
	return "", nil
}

// releaseEndReason names the end of a row that is not done, for who, which is "step" or "judge": the end, the status it
// returned, the reason it stored, or else the first check it failed.
func releaseEndReason(who string, row store.StepRow) string {
	reason := who + " ended " + row.End
	if row.Status != "" {
		reason += " with status " + row.Status
	}
	if row.Reason != "" {
		reason += ": " + row.Reason
	}
	if i := slices.IndexFunc(row.Checks, func(check store.StepCheck) bool { return !check.OK }); i >= 0 {
		reason += ", failed check " + row.Checks[i].Name
	}
	return reason
}

// startJudge starts the release judge act names, read-only at the candidate act names, in the repository. The judge
// decides the postconditions from the release steps that have passed. Its role or start refused for good records it
// failed at once.
func (r *Runner) startJudge(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	id, candidate := act.IDs[0], act.Items[1]
	role, err := roles.Get(r.getenv, roleJudge)
	if err != nil {
		return r.failJudge(ctx, epic, act, at, err)
	}
	flow, err := r.store.EpicFlow(ctx, epic.ID)
	if err != nil {
		return fmt.Errorf("read epic %s: %w", epic.ID, err)
	}
	_, err = r.steps.Start(ctx, enginehost.StepStart{
		ID: id, Agent: role.Name, Prompt: releaseJudgePrompt(epic, flow.Releases),
		Schema: releaseJudgeSchema, Workspace: epic.Repository, Revision: candidate, ReadOnly: true, Epic: epic.ID,
		Purpose: fmt.Sprintf("Judge %s's release.", build.Slug(epic.ID)), Role: "release-judge",
	})
	if err == nil {
		return nil
	}
	if !refusedForGood(err) {
		return fmt.Errorf("start judge %s: %w", id, err)
	}
	return r.failJudge(ctx, epic, act, at, err)
}

// failJudge records the release judge act names as a failed run of its attempt, with the reason it did not start.
func (r *Runner) failJudge(ctx context.Context, epic store.ChangeRow, act Action, at time.Time, cause error) error {
	run := store.ReleaseRun{
		Part:    store.ReleasePartJudge,
		Attempt: act.Run.Attempt,
		Reason:  "the judge did not start: " + cause.Error(),
		At:      at,
	}
	if err := r.store.RecordRelease(ctx, epic.ID, run); err != nil {
		return fmt.Errorf("record judge of epic %s: %w", epic.ID, err)
	}
	return nil
}

// releaseJudgePrompt returns the prompt of a release judge: the release's promise, how a postcondition that names the
// released commit is read (releaseHeldRule), the step, commits and evidence of each agent step of epic's release steps
// that passed after the last replan, and the step and evidence of each such step that names a kind, whose
// postcondition code checked and found held, so the judge takes it as met. The judge decides from that and from
// read-only checks of the repository, and the epic's Decisions section follows (withDecisions).
func releaseJudgePrompt(epic store.ChangeRow, runs []store.ReleaseRun) string {
	var prompt strings.Builder
	prompt.WriteString(
		"Judge whether this release met its postconditions, from the evidence below and read-only checks of the " +
			"repository.\n\n",
	)
	fmt.Fprintf(&prompt, "The release promised:\n%s\n\n%s\n\n", epic.ReleaseThen, releaseHeldRule)
	var agentRuns, kindRuns []store.ReleaseRun
	since := store.LastReplan(runs)
	steps := epic.ReleaseSteps
	for _, run := range runs {
		if run.Part != store.ReleasePartStep || !run.Passed || run.Attempt <= since {
			continue
		}
		if run.Position >= 1 && run.Position <= int64(len(steps)) && steps[run.Position-1].Kind != "" {
			kindRuns = append(kindRuns, run)
		} else {
			agentRuns = append(agentRuns, run)
		}
	}
	prompt.WriteString("The release steps that passed, each with the commits it added and the evidence it returned:\n")
	for _, run := range agentRuns {
		fmt.Fprintf(&prompt, "- %s\n  commits: %s\n  evidence: %s\n",
			run.Step, strings.Join(run.Commits, ", "), run.Evidence)
	}
	if len(kindRuns) > 0 {
		prompt.WriteString(
			"\nThese release steps ran as code, which checked each one's postcondition against origin and " +
				"the machine after the step and found it held. Take the postconditions they show as met, and do not check " +
				"them again:\n",
		)
		for _, run := range kindRuns {
			fmt.Fprintf(&prompt, "- %s\n  evidence: %s\n", run.Step, run.Evidence)
		}
	}
	prompt.WriteString(
		"\nYou may run read-only commands, such as git ls-remote or git log, to check each postcondition the evidence " +
			"does not cover. For each postcondition still uncovered, list it in uncovered.\n\n",
	)
	prompt.WriteString("Return status done. Return released true only when the evidence covers every postcondition, " +
		"and then uncovered is empty. Return released false otherwise, with uncovered naming each postcondition the " +
		"evidence does not cover.")
	return withDecisions(prompt.String(), epic)
}

// recordJudge records the release judge act names once its end is stored. The judge passes only when it ended done,
// released the epic and left no postcondition uncovered. Otherwise it is recorded failed with the reason named.
func (r *Runner) recordJudge(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	row, err := r.storedStep(ctx, epic.ID, act.IDs[0])
	if err != nil {
		return err
	}
	result, decodeReason := decodeReturn[releaseJudgeResult](row.Result)
	reason := releaseJudgeReason(row, result, decodeReason)
	run := store.ReleaseRun{
		Part:    store.ReleasePartJudge,
		Attempt: act.Run.Attempt,
		End:     row.End,
		Passed:  reason == "",
		Reason:  reason,
		At:      at,
	}
	if err = r.store.RecordRelease(ctx, epic.ID, run); err != nil {
		return fmt.Errorf("record judge of epic %s: %w", epic.ID, err)
	}
	return nil
}

// releaseJudgeReason returns why the judge whose row is row did not pass, or "" when it passed. decodeReason says why its
// return did not decode into result, or is "" when it did.
func releaseJudgeReason(row store.StepRow, result releaseJudgeResult, decodeReason string) string {
	switch {
	case row.End != releaseDone:
		return releaseEndReason("judge", row)
	case decodeReason != "":
		return decodeReason
	case len(result.Uncovered) > 0:
		return "uncovered postconditions: " + strings.Join(result.Uncovered, "; ")
	case !result.Released:
		return "the judge did not release the epic"
	}
	return ""
}

// storedStep returns the stored step row with id of epic, read from the epic's rows (stepIn).
func (r *Runner) storedStep(ctx context.Context, epic, id string) (store.StepRow, error) {
	flow, err := r.store.EpicFlow(ctx, epic)
	if err != nil {
		return store.StepRow{}, fmt.Errorf("read epic %s: %w", epic, err)
	}
	return stepIn(flow, id)
}

// stepIn returns the step row with id among the rows flow holds of its epic. A step flow does not hold is an error.
func stepIn(flow store.EpicFlow, id string) (store.StepRow, error) {
	i := slices.IndexFunc(flow.Steps, func(row store.StepRow) bool { return row.ID == id })
	if i < 0 {
		return store.StepRow{}, fmt.Errorf("step %s of epic %s is not stored", id, flow.Epic.ID)
	}
	return flow.Steps[i], nil
}

// decodeReturn decodes the structured return a release step or judge stored as raw JSON. It returns why raw is not a
// JSON object of T, or "" when it is one.
func decodeReturn[T any](raw string) (T, string) {
	var value T
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return value, "the return is not a JSON object: " + err.Error()
	}
	return value, ""
}
