package build

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrepo"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// The states an epic's branch is in: creating while the branch is being made, and created once it exists. An epic
// whose branch state is empty has no branch yet.
const (
	branchCreating = "creating"
	branchCreated  = "created"
)

// taskOpen is the status of a task whose build a pass moves.
const taskOpen = "open"

// maxActions is the most actions a pass takes for one task, so a build whose actions keep changing it ends the pass.
const maxActions = 8

// PassTasks ensures the branch and drives the open tasks among seqs. It reports
// movement and the last wait or obstacle for each task that reached one.
func (r *Runner) PassTasks(ctx context.Context, id string, seqs []int64) store.BuildPass {
	return r.passEpic(ctx, id, func(epic store.ChangeRow) []int64 {
		return slices.DeleteFunc(openSeqs(epic), func(seq int64) bool { return !slices.Contains(seqs, seq) })
	})
}

// pass runs one pass over every build epic. An epic whose pass fails is logged and waits for the next pass.
func (r *Runner) pass(ctx context.Context) {
	ids, err := r.store.BuildEpics(ctx)
	if err != nil {
		r.logger.ErrorContext(ctx, "list build epics", "err", err)
		return
	}
	for _, id := range ids {
		r.passEpic(ctx, id, openSeqs)
	}
}

// passEpic reports the final observation of every task handed to the builder,
// including errors while constructing the view, before any action is available.
func (r *Runner) passEpic(ctx context.Context, id string, seqs func(store.ChangeRow) []int64) store.BuildPass {
	epic, err := r.store.Epic(ctx, id)
	if err != nil {
		return store.BuildPass{Problem: err.Error()}
	}
	tip, tipErr := r.branchTip(ctx, epic)
	if tipErr != nil {
		r.logger.ErrorContext(ctx, "ensure epic branch", "epic", id, "err", tipErr)
	}
	after, err := r.store.Epic(ctx, id)
	if err != nil {
		return store.BuildPass{Problem: err.Error()}
	}
	pass := store.BuildPass{Moved: after.Branch != epic.Branch || after.Parked != epic.Parked}
	d := newTaskDrive(r, after, tip, pass)
	d.run(ctx, seqs(after))
	for _, task := range d.epic.Tasks {
		o := d.observed[task.Seq]
		if o.Task == 0 {
			continue
		}
		if tipErr != nil && o.Problem != "" && o.From.Stage == "" {
			o.Problem = tipErr.Error()
		}
		d.report.Tasks = append(d.report.Tasks, o)
	}
	return d.report
}

// passTask applies one decision. The drive alone calls it, including for
// views completed by concurrent proof readers.
func (r *Runner) passTask(
	ctx context.Context, epic store.ChangeRow, task store.ChangeTask, view View, err error,
) (store.BuildObservation, bool) {
	if err != nil {
		r.logger.ErrorContext(ctx, "read task build", "epic", epic.ID, "task", task.Seq, "err", err)
		return Observation(task, epic.Base, err.Error(), ""), false
	}
	action := Decide(view)
	if r.execute(ctx, epic, view, action) {
		r.stuck.forget(epic.ID, task.Seq)
		return store.BuildObservation{}, true
	}
	problem, moved := r.afterAction(ctx, epic, view)
	if moved {
		return store.BuildObservation{}, true
	}
	wait := waitingFor(view, action)
	if wait == "" && problem == "" {
		problem = fmt.Sprintf("%s left the build unchanged without a wake", action.Kind)
	}
	return Observation(task, epic.Base, problem, wait), false
}

// openSeqs returns the seqs of the open tasks of epic, in order.
func openSeqs(epic store.ChangeRow) []int64 {
	var seqs []int64
	for _, task := range epic.Tasks {
		if task.Status == taskOpen {
			seqs = append(seqs, task.Seq)
		}
	}
	return seqs
}

// taskOf returns task seq of epic, and false when epic has no such task.
func taskOf(epic store.ChangeRow, seq int64) (store.ChangeTask, bool) {
	for _, task := range epic.Tasks {
		if task.Seq == seq {
			return task, true
		}
	}
	return store.ChangeTask{}, false
}

// hostOf returns the Host epic lives on, which the Runner's hosts resolves by the epic's Host. A name that resolves to
// no Host is an error that names the epic.
func (r *Runner) hostOf(epic store.ChangeRow) (hostexec.Host, error) {
	host, err := r.hosts.Host(epic.Host)
	if err != nil {
		return nil, fmt.Errorf("host of epic %s: %w", epic.ID, err)
	}
	return host, nil
}

// branchTip returns the tip of epic's branch, creating or adopting the branch as the epic's
// state allows, and "" with no error when the epic is paused or parked and has no created branch.
func (r *Runner) branchTip(ctx context.Context, epic store.ChangeRow) (string, error) {
	host, err := r.hostOf(epic)
	if err != nil {
		return "", err
	}
	if epic.Branch == branchCreated {
		return r.createdTip(ctx, host, epic)
	}
	if epic.Paused || epic.Parked != "" {
		return "", nil
	}
	tip, exists, err := BranchTip(ctx, host, epic.Repository, epic.ID)
	if err != nil {
		return "", err
	}
	if exists {
		return r.adopt(ctx, host, epic, tip)
	}
	return r.create(ctx, host, epic)
}

// createdTip returns the tip of the branch of a created epic on host. A branch that is gone parks the epic, unless the
// epic is parked already, so the owner is told once and not on every pass.
func (r *Runner) createdTip(ctx context.Context, host hostexec.Host, epic store.ChangeRow) (string, error) {
	tip, exists, err := BranchTip(ctx, host, epic.Repository, epic.ID)
	if err != nil {
		return "", err
	}
	if exists {
		return tip, nil
	}
	if epic.Parked != "" {
		return "", nil
	}
	return "", r.park(ctx, epic.ID, "epic/"+Slug(epic.ID)+" is gone")
}

// adopt returns the tip of the existing branch of an epic that has no branch state yet or is creating one. The branch
// is the epic's only when the epic left it creating at its base and nothing has it checked out; any other existing
// branch parks the epic.
func (r *Runner) adopt(ctx context.Context, host hostexec.Host, epic store.ChangeRow, tip string) (string, error) {
	if epic.Branch != branchCreating || tip != epic.Base {
		return "", r.park(ctx, epic.ID, "epic/"+Slug(epic.ID)+" exists")
	}
	checked, err := BranchCheckedOut(ctx, host, epic.Repository, epic.ID)
	if err != nil {
		return "", err
	}
	if checked {
		return "", r.park(ctx, epic.ID, "epic/"+Slug(epic.ID)+" exists")
	}
	return r.markCreated(ctx, epic.ID, tip)
}

// create makes the branch of an epic that has none: it marks the branch creating, creates it at the base, and marks it
// created. A branch that cannot be created parks the epic with the reason it could not.
func (r *Runner) create(ctx context.Context, host hostexec.Host, epic store.ChangeRow) (string, error) {
	if err := r.store.SetEpicBranch(ctx, epic.ID, branchCreating); err != nil {
		return "", fmt.Errorf("mark branch of epic %s creating: %w", epic.ID, err)
	}
	if err := r.git.CreateBranch(ctx, host, epic.Repository, epic.ID, epic.Base); err != nil {
		return "", r.park(ctx, epic.ID, "epic/"+Slug(epic.ID)+" exists: "+err.Error())
	}
	return r.markCreated(ctx, epic.ID, epic.Base)
}

// markCreated marks the branch of epic created and returns tip, the commit it names.
func (r *Runner) markCreated(ctx context.Context, epic, tip string) (string, error) {
	if err := r.store.SetEpicBranch(ctx, epic, branchCreated); err != nil {
		return "", fmt.Errorf("mark branch of epic %s created: %w", epic, err)
	}
	return tip, nil
}

// park parks epic with reason as a branch park, which the planner answers.
func (r *Runner) park(ctx context.Context, epic, reason string) error {
	if err := r.store.ParkEpic(ctx, epic, store.ParkClassBranch, reason, r.now()); err != nil {
		return fmt.Errorf("park epic %s: %w", epic, err)
	}
	return nil
}

// view returns the View of task, which is open in epic, with the epic's branch at tip and the epic's candidate. It
// reads the evidence run or step of the task's current unit by its derived id, and the reproduction check of a test
// item's green unit. The run is kept only while its spec is current with the item a run of the unit's phase is held to
// (store.ChangeTask.RunItem), the item the engine started it under. That item is part of the run's derived id (RunID), so
// once it changes the unit's id names another run, and the run started under the earlier item is not read. It also
// reads the runs of a red or green unit at its earlier reruns (readEarlier), so Decide can tell a run that exited
// store.EnvironmentExit the same way as an earlier one. For an ended implementer step it reads the HEAD of the
// workspace the step's row records, which is the worktree the step ran in whatever path that has, and when the step's
// refs snapshot is set, the ref moves since it. It reads what a request needs as readRequest gives, and the Runner's
// clock as the view's Now.
func (r *Runner) view(ctx context.Context, epic store.ChangeRow, task store.ChangeTask, tip string) (View, error) {
	if epic.ProofStages != nil {
		if _, ok := r.proofStages.StageService.(enginehost.TaskProofResolver); !ok {
			return View{}, fmt.Errorf("pinned task stages for %s: %w", epic.ID, proof.ErrUnavailable)
		}
	}
	view := View{
		Epic: epic.ID, Paused: epic.Paused, Parked: epic.Parked != "", TaskParked: task.Park.Parked(),
		ReviewGates: epic.ReviewGates,
		NoVerify:    noVerify(epic, task), Task: task, Branch: tip, Candidate: epic.Candidate, Now: r.now(),
	}
	unitErr := r.readUnit(ctx, epic, task, &view)
	// A serial baseline can also spend the duration of a pause in judgment.
	// Parallel judgments refresh the parent view once after all siblings return.
	if view.staged && task.Build.Stage == StageRed && !unitStopped(view) {
		if err := r.refreshBaseline(ctx, &view); err != nil || unitStopped(view) {
			return view, err
		}
	}
	if unitErr != nil {
		return View{}, unitErr
	}
	if err := r.readRequest(ctx, epic, task, &view); err != nil {
		return View{}, err
	}
	if task.Build.Stage != StageImplement || view.Step == nil || view.Step.End == "" {
		return view, nil
	}
	if err := r.readHandoff(ctx, epic, &view); err != nil {
		return View{}, err
	}
	return view, nil
}

// readUnit sets the parts of view that describe task's current unit: its evidence run or step by the derived id of the
// unit, the judge step of an evidence run that ended with no verdict (runJudge), the reproduction check of a test
// item's green unit with the judge steps of a reproduction that exited 0 without timing out, and the runs of the unit
// at its earlier reruns (readEarlier). A capture unit reads its check and any bound proof stages (readOrdinary), and
// an ordinary task at implement reads its baseline receipts (readOrdinaryReds).
func (r *Runner) readUnit(ctx context.Context, epic store.ChangeRow, task store.ChangeTask, view *View) error {
	if task.ParallelBaseline() {
		return r.readBaselines(ctx, view)
	}
	if ordinaryUnit(*view) {
		if _, checking := task.Checking(); checking && task.Build.ProofPos > 0 &&
			task.Build.ProofPos == int64(len(task.AdditionalEvidence)) {
			reds, err := r.ordinaryBaseline(ctx, epic.ID, task)
			if err != nil {
				return err
			}
			view.ordinaryReds = reds
		}
		return r.readOrdinary(ctx, epic.ID, task, view)
	}
	runID, stepID := unitIDs(unitScope(epic.ID, task), task, task.Build)
	if runID != "" {
		if err := r.readUnitEvidence(ctx, view, runID); err != nil {
			return err
		}
	}
	if stepID != "" {
		row, ok, err := r.stepRow(ctx, stepID)
		if err != nil {
			return err
		}
		if ok {
			view.Step = &row
		}
	}
	if err := r.readOrdinaryReds(ctx, epic.ID, task, view); err != nil {
		return err
	}
	if view.staged {
		return r.readEarlier(ctx, epic, task, view)
	}
	err := r.readRepro(ctx, epic, task, view)
	if err != nil {
		return err
	}
	return r.readEarlier(ctx, epic, task, view)
}

func (r *Runner) readUnitEvidence(ctx context.Context, view *View, runID string) error {
	run, ok, err := r.evidenceRun(ctx, runID)
	if err != nil {
		return err
	}
	if ok && evidence.Current(run.Spec, view.Task.RunItem(view.Task.Build.Stage)) {
		view.Run = &run
	}
	if stageErr := r.readTaskProof(ctx, view, runID); stageErr != nil {
		return stageErr
	}
	if view.staged && ok && view.Run == nil {
		return fmt.Errorf("stale task evidence %s", runID)
	}
	return r.runJudge(ctx, view)
}

// runJudge sets the judge step of view's evidence run as the view's RunJudge, when the run ended with no verdict and
// names a judge step that is stored: how that judge ended is part of the run's no verdict (runNoVerdictKey).
func (r *Runner) runJudge(ctx context.Context, view *View) error {
	run := view.Run
	if run == nil || run.Ended.IsZero() || run.Verdict != "" || run.JudgeStep == "" {
		return nil
	}
	row, ok, err := r.stepRow(ctx, run.JudgeStep)
	if err != nil || !ok {
		return err
	}
	view.RunJudge = &row
	return nil
}

// readRequest sets the parts of view a request reads. An asked build reads whether its question is answered (answered). A
// waiting build reads the epic's tasks as peers, the base the next integrate batch composes on: the epic's candidate
// when it has one, and its stored base otherwise, and the ids of the epic's lost-dependency triggers, in any state. An implement unit whose step ended needs_context reads the peers a
// rule grant of its files is checked against. An orchestrate unit reads what readOrchestrate gives.
func (r *Runner) readRequest(ctx context.Context, epic store.ChangeRow, task store.ChangeTask, view *View) error {
	build := task.Build
	switch {
	case build.Held == HeldAsked:
		view.Answered = answered(epic.Questions, build.Question)
		return nil
	case build.Held == HeldWaiting:
		view.NewBase = epic.StoredBase
		if epic.Candidate != "" {
			view.NewBase = epic.Candidate
		}
		peers, err := r.peers(ctx, epic)
		view.Peers = peers
		if err != nil {
			return err
		}
		view.Woken, err = r.store.TriggerIDs(ctx, epic.ID, lostTriggerPrefix)
		if err != nil {
			return fmt.Errorf("read lost-dependency triggers of epic %s: %w", epic.ID, err)
		}
		return nil
	case build.Stage == StageImplement:
		if view.Step == nil || view.Step.End != endReturned || view.Step.Status != statusNeedsContext {
			return nil
		}
		peers, err := r.peers(ctx, epic)
		view.Peers = peers
		return err
	case build.Stage != StageOrchestrate:
		return nil
	}
	return r.readOrchestrate(ctx, epic, build, view)
}

// readOrchestrate sets the parts of view an orchestrate unit reads: the implementer step it decides, by the build's
// step, and once its own step has ended, the HEAD of the worktree that implementer step ran in, which the keys of its
// decision and of an end that decided nothing hold (decisionKey, orchestratorNoDecisionKey), and once it has ended
// done, the peers its decision is checked against.
func (r *Runner) readOrchestrate(ctx context.Context, epic store.ChangeRow, build store.TaskBuild, view *View) error {
	if build.Step != "" {
		row, ok, err := r.stepRow(ctx, build.Step)
		if err != nil {
			return err
		}
		if ok {
			view.Returned = &row
		}
	}
	if view.Step == nil {
		return r.readFailedCapture(ctx, epic.ID, view)
	}
	if view.Step.End == "" {
		return nil
	}
	if view.Returned != nil {
		view.Head = r.head(ctx, epic, view.Returned.Workspace)
		view.Tree = r.tree(ctx, epic, view.Returned.Workspace, view.Step.ID)
	}
	if view.Step.End != endDone {
		return nil
	}
	peers, err := r.peers(ctx, epic)
	view.Peers = peers
	return err
}

// readFailedCapture sets whether view's failed try ended on a green capture that ran and failed, from the receipts at
// the revision the try ended on.
func (r *Runner) readFailedCapture(ctx context.Context, epic string, view *View) error {
	ended, ok := failedTry(view.Task)
	if !ok || ended.Signature == "" || !view.Task.OrdinaryCaptures() {
		return nil
	}
	checks, err := r.store.OrdinaryChecks(ctx, epic, view.Task, StageGreen, ended.Tree)
	if err != nil {
		return fmt.Errorf("read receipts of failed try %d: %w", ended.Rung, err)
	}
	view.failedCapture = failedCaptureOf(checks, view.Task, ended)
	return nil
}

// answered reports whether the owner has answered question seq among questions: it is answered, or the question that
// replaced it, followed to the last replacement, is. A question that is not stored, and one that was overtaken, which
// its epic moved on from without its answer, have no answer to wait for, so each counts as answered.
func answered(questions []store.EpicQuestion, seq int64) bool {
	for range questions {
		i := slices.IndexFunc(questions, func(question store.EpicQuestion) bool { return question.Seq == seq })
		if i < 0 {
			return true
		}
		if questions[i].State != store.QuestionReplaced || questions[i].ReplacedBy == 0 {
			return questions[i].State == store.QuestionAnswered || questions[i].State == store.QuestionOvertaken
		}
		seq = questions[i].ReplacedBy
	}
	return false
}

// peers returns the tasks of epic as a request reads them, with the integration each has by the epic's node runs.
func (r *Runner) peers(ctx context.Context, epic store.ChangeRow) ([]Peer, error) {
	host, err := r.hostOf(epic)
	if err != nil {
		return nil, err
	}
	runs, err := r.store.NodeRuns(ctx, epic.ID)
	if err != nil {
		return nil, fmt.Errorf("read node runs of epic %s: %w", epic.ID, err)
	}
	return peersOf(ctx, host, epic, runs)
}

// noVerify reports whether the task-stage reviewer at task's gate position has verify off. The gate positions are the
// task-stage reviewers in their merged order, so a position no task-stage reviewer holds has verify on.
func noVerify(epic store.ChangeRow, task store.ChangeTask) bool {
	stage := reviewers.ForStage(epic.Reviewers, reviewers.StageTask)
	pos := task.Build.GatePos
	return pos >= 0 && pos < int64(len(stage)) && !stage[pos].Verify
}

// unitIDs returns the derived ids of the evidence run and of the step of the unit build is on, of task in scope, the
// unit scope of the task (unitScope). A red or green unit has a run and no step, a review, verify or design unit a step
// and no run, and an implement unit a step. A run's id is held to the item its phase is held to (RunID). An orchestrate
// unit's step counts the decisions made on the task where a review step has its gate position. A unit a build is not on
// has neither, so both ids are empty.
func unitIDs(scope string, task store.ChangeTask, build store.TaskBuild) (string, string) {
	seq := task.Seq
	switch build.Stage {
	case StageRed:
		return RunID(scope, task, StageRed, build.Attempt, build.Rerun), ""
	case StageGreen:
		return RunID(scope, task, StageGreen, build.Attempt, build.Rerun), ""
	case StageImplement:
		return "", StepID(scope, seq, StageImplement, build.Attempt, build.Rerun, 0, 0)
	case StageOrchestrate:
		return "", StepID(scope, seq, StageOrchestrate, build.Attempt, build.Rerun, build.Decisions, 0)
	case StageReview:
		return "", StepID(scope, seq, StageReview, build.Attempt, build.Rerun, build.GatePos, 0)
	case StageVerify:
		return "", StepID(scope, seq, StageVerify, build.Attempt, build.Rerun, build.GatePos, build.FindingPos)
	case StageDesign:
		return "", StepID(scope, seq, StageDesign, build.Attempt, build.Rerun, 0, 0)
	}
	return "", ""
}

// evidenceRun returns the stored evidence run with id, and false with no error when no run has that id.
func (r *Runner) evidenceRun(ctx context.Context, id string) (store.EvidenceRun, bool, error) {
	run, err := r.store.EvidenceRun(ctx, id)
	if errors.Is(err, store.ErrNoEvidenceRun) {
		return store.EvidenceRun{}, false, nil
	}
	if err != nil {
		return store.EvidenceRun{}, false, fmt.Errorf("read evidence run %s: %w", id, err)
	}
	return run, true, nil
}

// stepRow returns the row of the step with id, and false with no error when no step has that id.
func (r *Runner) stepRow(ctx context.Context, id string) (store.StepRow, bool, error) {
	row, err := r.steps.Status(ctx, id)
	if errors.Is(err, store.ErrNoStep) {
		return store.StepRow{}, false, nil
	}
	if err != nil {
		return store.StepRow{}, false, fmt.Errorf("read step %s: %w", id, err)
	}
	return row, true, nil
}

// reproOf returns the reproduction check of a test item's green unit, and false with no error when the task is at no
// such unit or the check is not stored.
func (r *Runner) reproOf(
	ctx context.Context,
	epic store.ChangeRow,
	task store.ChangeTask,
) (store.NodeCheck, bool, error) {
	if task.Build.Stage != StageGreen || task.RunItem(StageGreen).Kind != evidence.KindTest {
		return store.NodeCheck{}, false, nil
	}
	return r.nodeCheck(ctx, RunID(unitScope(epic.ID, task), task, unitRepro, task.Build.Attempt, task.Build.Rerun))
}

// nodeCheck returns the stored node check with id, and false with no error when no check has that id.
func (r *Runner) nodeCheck(ctx context.Context, id string) (store.NodeCheck, bool, error) {
	check, err := r.store.NodeCheck(ctx, id)
	if errors.Is(err, store.ErrNoNodeCheck) {
		return store.NodeCheck{}, false, nil
	}
	if err != nil {
		return store.NodeCheck{}, false, fmt.Errorf("read node check %s: %w", id, err)
	}
	return check, true, nil
}

// readEarlier sets the parts of view a run that exited store.EnvironmentExit is compared with, when the current run or
// reproduction of the red or green unit task's build is on exited so: Earlier, the evidence runs of the unit at each
// rerun before its current one at the same attempt, read under their derived ids and kept only while their spec is
// current, as the current run is; and ReproEarlier, a test item's reproductions there. Every earlier rerun is read, so
// a failure that comes back after another one is caught too. A unit at its first run, a unit whose current run did not
// exit so, and any other unit read none.
func (r *Runner) readEarlier(ctx context.Context, epic store.ChangeRow, task store.ChangeTask, view *View) error {
	build := task.Build
	if (build.Stage != StageRed && build.Stage != StageGreen) || build.Rerun == 0 {
		return nil
	}
	if view.Repro != nil && store.EnvironmentExited(view.Repro.Exit, view.Repro.TimedOut) {
		repros, err := r.earlierRepros(ctx, epic, task)
		if err != nil {
			return err
		}
		view.ReproEarlier = repros
	}
	if view.Run == nil || !store.EnvironmentExited(view.Run.Exit, view.Run.TimedOut) {
		return nil
	}
	runs, err := r.earlierRuns(ctx, epic, task)
	if err != nil {
		return err
	}
	view.Earlier = runs
	return nil
}

// earlierRepros returns the stored reproductions of the green unit task's build is on, at each rerun before its
// current one at the same attempt, in rerun order.
func (r *Runner) earlierRepros(
	ctx context.Context,
	epic store.ChangeRow,
	task store.ChangeTask,
) ([]store.NodeCheck, error) {
	build := task.Build
	scope := unitScope(epic.ID, task)
	var repros []store.NodeCheck
	for rerun := range build.Rerun {
		check, found, err := r.nodeCheck(ctx, RunID(scope, task, unitRepro, build.Attempt, rerun))
		if err != nil {
			return nil, err
		}
		if found {
			repros = append(repros, check)
		}
	}
	return repros, nil
}

// earlierRuns returns the stored evidence runs of the red or green unit task's build is on, at each rerun before its
// current one at the same attempt, in rerun order, each kept only while its spec is current with the item a run of the
// unit's phase is held to (store.ChangeTask.RunItem).
func (r *Runner) earlierRuns(
	ctx context.Context,
	epic store.ChangeRow,
	task store.ChangeTask,
) ([]store.EvidenceRun, error) {
	build := task.Build
	scope := unitScope(epic.ID, task)
	var runs []store.EvidenceRun
	for rerun := range build.Rerun {
		runID, _ := unitIDs(scope, task, store.TaskBuild{Stage: build.Stage, Attempt: build.Attempt, Rerun: rerun})
		run, ok, err := r.evidenceRun(ctx, runID)
		if err != nil {
			return nil, err
		}
		if ok && evidence.Current(run.Spec, task.RunItem(task.Build.Stage)) {
			runs = append(runs, run)
		}
	}
	return runs, nil
}

// head returns the commit HEAD names in the worktree at dir on epic's host. A worktree that cannot be read has no head:
// the error is logged and "" is returned, so the implementer's return must then name its commit.
func (r *Runner) head(ctx context.Context, epic store.ChangeRow, dir string) string {
	var head string
	host, err := r.hostOf(epic)
	if err == nil {
		head, err = runGit(ctx, host, dir, "rev-parse", "HEAD")
	}
	if err != nil {
		r.logger.WarnContext(ctx, "read implementer head", "dir", dir, "err", err)
		return ""
	}
	return head
}

// tree returns the tree that HEAD of the worktree at dir holds. A tree that cannot be read is logged and returned as
// `unread at step <step>`, step being the step whose end the pass decides: each run of a unit has a step id of its own,
// so an unread tree never matches an earlier key, and two failed reads are never taken for a repeat. A worktree whose
// tree stays unreadable is gone or broken, so the unit's next start fails, and the infrastructure-failure keys, which
// compare the fault's kind, settle it (faultRerun).
func (r *Runner) tree(ctx context.Context, epic store.ChangeRow, dir, step string) string {
	var tree string
	host, err := r.hostOf(epic)
	if err == nil {
		tree, err = runGit(ctx, host, dir, "rev-parse", "HEAD^{tree}")
	}
	if err != nil {
		r.logger.WarnContext(ctx, "read implementer tree", "dir", dir, "err", err)
		return treeUnread + step
	}
	return tree
}

// treeUnread opens the Tree of a view whose tree could not be read, before the id of the step whose end it decides.
const treeUnread = "unread at step "

// refMoves returns the ref moves between the snapshot before and a snapshot of epic's repository now that the implementer
// made. The implementer's commits are those between base, the commit its step started at, and head, the HEAD of its
// worktree. ScopeMoves keeps only the moves of the epic's own refs and the moves whose target holds one of those
// commits, so a move another worktree or the primary checkout made is no move of the step's. Without a head to read the
// commits from, only the epic's own refs are kept.
func (r *Runner) refMoves(ctx context.Context, epic store.ChangeRow, before, base, head string) ([]RefMove, error) {
	host, err := r.hostOf(epic)
	if err != nil {
		return nil, err
	}
	after, err := localSnapshotOf(ctx, host, r.store, epic)
	if err != nil {
		return nil, err
	}
	moves, err := Compare(before, after)
	if err != nil {
		return nil, fmt.Errorf("compare refs of epic %s: %w", epic.ID, err)
	}
	moves, err = ScopeMoves(ctx, host, epic.Repository, epic.ID, moves, base, head)
	if err != nil {
		return nil, fmt.Errorf("scope ref moves of epic %s: %w", epic.ID, err)
	}
	return moves, nil
}

// snapshotOf returns the refs snapshot of epic's repository on host that its implementer's step is checked against,
// leaving out the branch of every epic in that repository. The move guard protects origin's default branch, so a
// repository that records none first has it read from origin and recorded (hostrepo.EnsureDefaultBranch). A read that
// fails, as when origin cannot be reached or its HEAD names no branch, does not stop the step: the snapshot is taken
// protecting no branch by that name, and the second return is the tell that says so, with the read's error, for the
// epic's planner and steerer. It is "" when the branch was read or recorded.
func snapshotOf(ctx context.Context, host hostexec.Host, st Store, epic store.ChangeRow) (string, string, error) {
	var tell string
	if _, ensureErr := hostrepo.EnsureDefaultBranch(ctx, host, epic.Repository); ensureErr != nil {
		tell = "the ref guard could not read origin's default branch, so this step's ref moves park only on the " +
			"primary checkout's branch and HEAD, and each move is still told; the next snapshot reads origin again: " +
			ensureErr.Error()
	}
	snap, err := localSnapshotOf(ctx, host, st, epic)
	if err != nil {
		return "", "", err
	}
	return snap, tell, nil
}

// localSnapshotOf returns the refs snapshot of epic's repository on host, leaving out the branch of every epic in that
// repository, with origin's default branch as the repository records it. It reads no remote: the snapshot an
// implementer's step ends with is compared with the one it started with, which names the branch (Compare).
func localSnapshotOf(ctx context.Context, host hostexec.Host, s Store, epic store.ChangeRow) (string, error) {
	epics, err := s.Epics(ctx)
	if err != nil {
		return "", fmt.Errorf("list epics: %w", err)
	}
	var exclude []string
	for _, other := range epics {
		if other.Repository == epic.Repository {
			exclude = append(exclude, BranchRef(other.ID))
		}
	}
	return Snapshot(ctx, host, epic.Repository, exclude)
}
