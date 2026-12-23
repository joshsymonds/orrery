package build

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/guard"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// Legacy tasks without a planned writer run under the configured implementer.
const (
	roleImplementer = "implementer"
	roleVerifier    = "verifier"
)

// reviewFloor is the task-stage reviewer whose prompt carries the notes its task's build holds and the guard's facts of
// the commit it reviews.
const reviewFloor = "floor"

// RoleError is a role file error: the role file does not name the agent a step's role runs under. The Runner parks on
// it.
type RoleError struct{ Err error }

// Error returns the text of the role file error.
func (e RoleError) Error() string { return e.Err.Error() }

// Unwrap returns the role file error.
func (e RoleError) Unwrap() error { return e.Err }

// startStep starts the step of action, under the id it carries, for the task of view in epic, and returns the id the
// engine started it under. An implement step runs the implementer's agent in its own worktree; a review step runs the
// task-stage reviewer its review gate names, read-only; a verify step runs the verifier's agent read-only on one
// finding; a reproduction judge step runs the evidence item's judge read-only at the task's revision (reproJudgeStart);
// a design step runs the design judge read-only at the task's revision; an orchestrate step runs the orchestrator's
// agent read-only on the implementer's request. An error the engine returns on start is wrapped, so errors.Is still
// matches it.
func (r *Runner) startStep(ctx context.Context, epic store.ChangeRow, view View, action Action) (string, error) {
	var (
		start enginehost.StepStart
		err   error
	)
	switch action.Unit {
	case StageImplement:
		start, err = r.implementerStart(ctx, epic, view.Task, action.ID)
	case StageReview:
		start, err = r.reviewStart(ctx, epic, view.Task, action.ID)
	case StageVerify:
		start, err = r.verifierStart(ctx, epic, view, action.ID)
	case unitReproJudge:
		start, err = r.reproJudgeStart(ctx, epic, view, action.ID)
	case StageDesign:
		start, err = r.designJudgeStart(epic, view, action.ID)
	case StageOrchestrate:
		start, err = r.orchestratorStart(ctx, epic, view, action.ID)
	default:
		return "", fmt.Errorf("unit %q has no step to start", action.Unit)
	}
	if err != nil {
		return "", err
	}
	// The engine's start runs under ctx, so a stop cancels its host calls. A start cut short after its row is committed
	// ends the row failed under the derived id with the start fault, and its cleanup and that write run without the
	// cancel, so a restart reruns the unit free (stepFault) and spends no attempt. Any other start error is handed to
	// startFault by the caller, which reruns the unit free the same way.
	id, err := r.steps.Start(ctx, start)
	if err != nil {
		return "", fmt.Errorf("start step %s: %w", start.ID, err)
	}
	return id, nil
}

// implementerStart returns the start of the implementer step id for task of epic. The step runs the roles file's
// implementer agent in the task's implement worktree (ImplementWorktree), added on a new task branch (TaskBranchRef) at
// the task's base when it does not exist and kept as it is when it does, so a later attempt or rerun continues from the
// earlier work on its branch. The step is checked from the task's base, with the brief, the task's files, and the
// command gate the epic names for the task, and the previous implementer step's handoff and the orchestrator's answer
// to it (previousAttempt). A gate that is an agent gate is an error. The step is unjudged: its done
// return is judged by the build's own units, green and the review gates, which read the whole change, so no Haiku judge
// reads it first. A versioned writer takes precedence over the planned one on every try.
func (r *Runner) implementerStart(
	ctx context.Context, epic store.ChangeRow, task store.ChangeTask, id string,
) (enginehost.StepStart, error) {
	profiles, err := roles.Read(r.getenv)
	if err != nil {
		return enginehost.StepStart{}, RoleError{Err: err}
	}
	policy, err := roles.ReadRouting(profiles.Path)
	if err != nil {
		return enginehost.StepStart{}, RoleError{Err: err}
	}
	writer := policy.Implementation(task.Writer, task.DirectAssignment())
	var role roles.Role
	if writer == "" {
		role, err = profiles.Get(roleImplementer)
	} else {
		role, err = profiles.Writer(writer)
	}
	if err != nil {
		return enginehost.StepStart{}, RoleError{Err: err}
	}
	host, err := r.hostOf(epic)
	if err != nil {
		return enginehost.StepStart{}, err
	}
	gate, err := ResolveGate(ctx, host, epic, task.Gate)
	if err != nil {
		return enginehost.StepStart{}, err
	}
	if gate.Agent != "" {
		return enginehost.StepStart{}, fmt.Errorf("gate %s is an agent gate, not a command gate", task.Gate)
	}
	head, err := r.commissionHead(ctx, epic, task)
	if err != nil {
		return enginehost.StepStart{}, err
	}
	path := ImplementWorktree(r.stateDir, epic.ID, task)
	err = r.git.AddTaskWorktree(ctx, host, epic.Repository, epic.ID, task.Seq, path, head)
	if err != nil {
		return enginehost.StepStart{}, fmt.Errorf("prepare worktree: %w", err)
	}
	known, knownErr := r.store.KnownFailures(ctx, epic.ID)
	previous, err := r.previousAttempt(ctx, epic, task)
	if err != nil {
		return enginehost.StepStart{}, err
	}
	brief, err := r.implementerBrief(ctx, epic, task, gate, previous, head)
	if err != nil {
		return enginehost.StepStart{}, err
	}
	prompt := brief + "\n" + knownFailuresBlock(known, knownErr)
	start := enginehost.StepStart{
		ID:          id,
		Agent:       role.Name,
		Prompt:      prompt,
		Schema:      ImplementerSchema,
		ReturnCheck: implementerCheck,
		Workspace:   path,
		Revision:    task.Build.Base,
		Owned:       task.Files,
		Unjudged:    true,
		TriageGate:  true,
		DoneValue:   "done",
		Epic:        epic.ID,
		Task:        taskLabel(task.Seq),
		Purpose:     fmt.Sprintf("Implement %s: %s.", taskLabel(task.Seq), task.Title),
		Role:        roleImplementer,
	}
	if bindErr := r.bindTaskGate(ctx, &start, task, gate); bindErr != nil {
		return enginehost.StepStart{}, bindErr
	}
	if start.CommandGate != nil && integrationOwnsGate(epic, task, gate) {
		start.CommandGate = nil
	}
	return start, nil
}

// integrationOwnsGate moves a single independent Task's unbound command
// to its mandatory Done check. A Task proof binding, a downstream consumer,
// or a discretionary Done gate still needs the original Task check.
func integrationOwnsGate(epic store.ChangeRow, task store.ChangeTask, gate gates.Gate) bool {
	return gate.Always && gate.Name == task.Gate && task.OrdinaryCaptures() &&
		len(epic.Tasks) == 1 && epic.Tasks[0].Seq == task.Seq && len(epic.ReviewGates) == 0 &&
		slices.Contains(epic.DoneGates, gate.Name)
}

// implementerBrief returns the brief of an implementer step of task in epic: for
// a task whose every proof is a capture, the ordinary brief with the engine's baseline receipts (OrdinaryBrief), and
// otherwise the brief with the task's red evidence run (BriefAfter).
func (r *Runner) implementerBrief(
	ctx context.Context, epic store.ChangeRow, task store.ChangeTask, gate gates.Gate,
	previous PreviousAttempt, head string,
) (string, error) {
	// The brief describes the checkout selected for this comparison.
	if task.DirectAssignment() {
		epic.StoredBase = head
	}
	if task.OrdinaryCaptures() {
		reds, err := r.ordinaryBaseline(ctx, epic.ID, task)
		if err != nil {
			return "", err
		}
		return OrdinaryBrief(epic, task, gate, reds, task.Build.Failure, previous), nil
	}
	red, redLog, redStderr := r.redEvidence(ctx, task)
	return BriefAfter(epic, task, gate, red, redLog, redStderr, task.Build.Failure, previous), nil
}

// previousAttempt returns what the brief of an implementer step of task in epic carries of the implementer step before
// it: its outcome (previousReturn) and the orchestrator's answer to it (answerTo). The step is read by the id
// previousStepID names. A first attempt names none, and so does a step that is not an implementer's or has not ended,
// which gives the zero PreviousAttempt.
func (r *Runner) previousAttempt(
	ctx context.Context, epic store.ChangeRow, task store.ChangeTask,
) (PreviousAttempt, error) {
	id := previousStepID(epic.ID, task)
	if id == "" {
		return PreviousAttempt{}, nil
	}
	row, err := r.steps.Status(ctx, id)
	switch {
	case errors.Is(err, store.ErrNoStep):
		return PreviousAttempt{}, nil
	case err != nil:
		return PreviousAttempt{}, fmt.Errorf("read previous step %s: %w", id, err)
	case !implementerStep(row) || row.End == "":
		return PreviousAttempt{}, nil
	}
	// An interruption before the replacement's first gate must not erase
	// the diagnosis. Stay within this task version and implementation try.
	previous := PreviousAttempt{Outcome: previousReturn(row, task.Build.Failure), Answer: answerTo(epic, task, row)}
	if row.ID != failureStep(task, task.Build.Failure) {
		previous.Step = row.ID
	}
	for task.Build.Rerun > 1 && lastGate(row).Name == "" {
		task.Build.Rerun--
		row, err = r.steps.Status(ctx, previousStepID(epic.ID, task))
		if errors.Is(err, store.ErrNoStep) {
			break
		}
		if err != nil {
			return PreviousAttempt{}, fmt.Errorf("read interrupted writer: %w", err)
		}
		if !implementerStep(row) || row.End == "" {
			break
		}
		if check := lastGate(row); !check.OK && check.Detail != "" {
			previous.Outcome = strings.TrimPrefix(previous.Outcome+". Last gate diagnosis: "+check.Detail, ". ")
		}
	}
	return previous, nil
}

// previousStepID returns the id of the implementer step before the one task's build is on, or "" when the build names
// none. A build rerun within its try (Rerun above 0) follows the step one rerun before at the same attempt: each
// decision or fault that reruns it answered that step, and the rerun is one more than it had. A build that has not
// rerun on a try after the first follows the step whose failure moved it onto that try, which the try's rung stores as
// its step (store.StartTry copies it from the try the failure ended). The first try's rung names no step.
func previousStepID(epic string, task store.ChangeTask) string {
	build := task.Build
	if build.Rerun > 0 {
		return StepID(unitScope(epic, task), task.Seq, StageImplement, build.Attempt, build.Rerun-1, 0, 0)
	}
	try := store.RungOf(build)
	for _, stored := range task.Rungs {
		if stored.Rung == try {
			return stored.Step
		}
	}
	return ""
}

// previousReturn reports controller facts, including the last failed gate
// even when a later interruption prevented the repair from finishing.
func previousReturn(row store.StepRow, cause string) string {
	outcome := row.End
	if ret, ok := parseImplementerReturn(row.Result); ok && row.End == endReturned {
		outcome = returnedFail(&row, ret).Reason
	} else if row.Reason != "" {
		outcome += ": " + row.Reason
	}
	// The retry cause already carries the request, sometimes followed
	// by the grant decision. Keep any independent checks below.
	if outcome == cause || row.End == endReturned && strings.HasPrefix(cause, outcome+"; ") {
		outcome = ""
	}
	if head := row.CheckedHead(); head != "" {
		outcome += ". Checked HEAD " + head
		if diff := row.Lines; diff.Counted {
			outcome += fmt.Sprintf(" (%d files, +%d/-%d)", diff.Files, diff.Added, diff.Removed)
		}
	}
	if check := lastGate(row); check.Name != "" {
		if !check.OK && check.Detail != "" {
			outcome += ". Last gate diagnosis: " + check.Detail
		} else if check.OK && check.Round == row.LoopRound {
			outcome += fmt.Sprintf(". Gate passed in round %d", check.Round)
		}
	}
	return strings.TrimPrefix(outcome, ". ")
}

func lastGate(row store.StepRow) store.StepCheck {
	for _, check := range slices.Backward(row.Checks) {
		if check.Name == gateCheck {
			return check
		}
	}
	return store.StepCheck{}
}

// answerTo returns the text of the latest request decision epic recorded on task, when that decision was recorded at or
// after the implementer step row ended, and "" otherwise: when the step drew no decision, the answer is an older
// decision on an earlier step. A decision and a step's end are both dated to the second, so a decision recorded in the
// second the step ended is after it.
func answerTo(epic store.ChangeRow, task store.ChangeTask, row store.StepRow) string {
	prefix := taskLabel(task.Seq) + "-request-"
	for _, decision := range slices.Backward(epic.Decisions) {
		if !strings.HasPrefix(decision.ID, prefix) {
			continue
		}
		if decision.Time.Before(row.Ended) {
			return ""
		}
		return decision.Text
	}
	return ""
}

// redEvidence returns the red run of task, the stdout log the run left, and the stderr log it left. A log the run does
// not have is not read, and a log that cannot be read is logged and left empty, so the brief carries the run without
// that log.
func (r *Runner) redEvidence(ctx context.Context, task store.ChangeTask) (store.EvidenceRun, []byte, []byte) {
	if task.Red == nil {
		return store.EvidenceRun{}, nil, nil
	}
	var redLog, redStderr []byte
	if task.Red.LogHash != "" {
		data, _, err := r.evidence.Artifact(ctx, task.Red.ID, "")
		if err != nil {
			r.logger.WarnContext(ctx, "read red log", "run", task.Red.ID, "err", err)
		} else {
			redLog = data
		}
	}
	if task.Red.StderrHash != "" {
		data, _, err := r.evidence.StderrLog(ctx, task.Red.ID)
		if err != nil {
			r.logger.WarnContext(ctx, "read red stderr log", "run", task.Red.ID, "err", err)
		} else {
			redStderr = data
		}
	}
	return *task.Red, redLog, redStderr
}

// reviewStart returns the start of the review step id for task of epic: the epic's task-stage reviewer named by the
// review gate at the task's gate position, run read-only at the revision the task's build reached. A model reviewer
// carries its inline agent, and an agent reviewer's prompt heads the review prompt. The prompt of a reviewer that sets
// gate_output carries the output of the gate the implementer's commit passed (passedGate) and the epic's base run
// (readBaseRuns). The floor reviewer's prompt carries the gate check the implementer's commit passed, as what the build
// already proved, and the facts guard.Check gives the commit between the task's base and revision, read now; a check
// that errs fails the start, as a git error does at any other start.
func (r *Runner) reviewStart(
	ctx context.Context, epic store.ChangeRow, task store.ChangeTask, id string,
) (enginehost.StepStart, error) {
	pos := task.Build.GatePos
	if pos < 0 || pos >= int64(len(epic.ReviewGates)) {
		return enginehost.StepStart{}, fmt.Errorf("review gate %d of epic %s is not defined", pos, epic.ID)
	}
	name := epic.ReviewGates[pos]
	taskReviewers := reviewers.ForStage(epic.Reviewers, reviewers.StageTask)
	i := slices.IndexFunc(taskReviewers, func(rev reviewers.Reviewer) bool { return rev.Name == name })
	if i < 0 {
		return enginehost.StepStart{}, fmt.Errorf(
			"review gate %s of epic %s is not a task-stage reviewer", name, epic.ID)
	}
	rev := taskReviewers[i]
	agents, err := rev.Agents()
	if err != nil {
		return enginehost.StepStart{}, fmt.Errorf("review gate %s: %w", name, err)
	}
	gate := rev.Gate()
	base, revision := task.Build.Base, task.Build.Revision
	var gateRun store.StepCheck
	var baseRuns []reviewers.GateRun
	if rev.GateOutput {
		gateRun = r.passedGate(ctx, epic.ID, task)
		baseRuns = r.readBaseRuns(ctx, epic.ID)
	}
	var facts []string
	if name == reviewFloor {
		if gateRun.Name == "" {
			gateRun = r.passedGate(ctx, epic.ID, task)
		}
		host, hostErr := r.hostOf(epic)
		if hostErr != nil {
			return enginehost.StepStart{}, fmt.Errorf("guard facts of %s: %w", taskLabel(task.Seq), hostErr)
		}
		judgments, factErr := guard.Check(ctx, host, epic.Repository, base, revision, guardSpec(epic, task))
		if factErr != nil {
			return enginehost.StepStart{}, fmt.Errorf("guard facts of %s: %w", taskLabel(task.Seq), factErr)
		}
		facts = guard.FactLines(judgments)
	}
	prompt := ReviewPrompt(epic, task, name, base, revision, gateRun, baseRuns, facts...)
	if rev.Agent != "" && rev.Prompt != "" {
		prompt = rev.Prompt + "\n\n" + prompt
	}
	return enginehost.StepStart{
		ID:        id,
		ReadOnly:  true,
		Workspace: epic.Repository,
		Revision:  revision,
		AgentGate: &gate,
		Agents:    agents,
		Prompt:    prompt,
		Epic:      epic.ID,
		Task:      taskLabel(task.Seq),
		Purpose:   fmt.Sprintf("Review %s as %s.", taskLabel(task.Seq), name),
		Role:      "review-gate",
	}, nil
}

// passedGate returns the gate check the task's newest implementer step ran last, the gate run its commit passed, with the
// kept tails of the gate's stdout and stderr. It returns the zero check when no implementer step of the task ran its
// gate. A store read that fails is logged and returns the zero check, so the review runs without the gate's output.
func (r *Runner) passedGate(ctx context.Context, epic string, task store.ChangeTask) store.StepCheck {
	rows, err := r.store.LabelledSteps(ctx, epic, taskLabel(task.Seq))
	if err != nil {
		r.logger.WarnContext(ctx, "read task steps", "epic", epic, "task", task.Seq, "err", err)
		return store.StepCheck{}
	}
	for _, row := range slices.Backward(rows) {
		if !implementerStep(row) {
			continue
		}
		check := lastGate(row)
		if row.Schema == ImplementerSchema && (row.End != endDone || !check.OK ||
			check.Round != row.LoopRound || task.Build.Revision == "" || row.CheckedHead() != task.Build.Revision) {
			return store.StepCheck{}
		}
		if check.Name != "" {
			return check
		}
	}
	return store.StepCheck{}
}

// readBaseRuns returns the epic's base run: each of its cost checks as a gate run (checkRuns). A store read that fails
// is logged and returns nil, so the review's gate output says the epic has no base run.
func (r *Runner) readBaseRuns(ctx context.Context, epic string) []reviewers.GateRun {
	checks, err := r.store.BaseCost(ctx, epic)
	if err != nil {
		r.logger.WarnContext(ctx, "read base run", "epic", epic, "err", err)
		return nil
	}
	return checkRuns(checks)
}

// checkRuns returns each check as a gate run in order, labeled with its command line when the row holds one and with
// its id otherwise, and holding its kept stdout and stderr.
func checkRuns(checks []store.NodeCheck) []reviewers.GateRun {
	runs := make([]reviewers.GateRun, len(checks))
	for i, check := range checks {
		label := check.ID
		if len(check.Argv) > 0 {
			label = shellWords(check.Argv)
		}
		runs[i] = reviewers.GateRun{Label: check.SampleLabel(label), Stdout: check.Stdout, Stderr: check.Stderr}
	}
	return runs
}

// verifierStart returns the start of the verifier step id for the finding at the task's finding position in the
// review of view. The step runs the roles file's verifier agent read-only at the revision the task's build reached,
// with the verifier schema and its return check, and its prompt carries the test runs the review's step ran. A read of
// those runs that fails is an error, and the next pass starts the step again.
func (r *Runner) verifierStart(
	ctx context.Context, epic store.ChangeRow, view View, id string,
) (enginehost.StepStart, error) {
	role, err := roles.Get(r.getenv, roleVerifier)
	if err != nil {
		return enginehost.StepStart{}, RoleError{Err: err}
	}
	review, found := currentReview(view)
	pos := view.Task.Build.FindingPos
	if !found || pos < 0 || pos >= int64(len(review.Findings)) {
		return enginehost.StepStart{}, fmt.Errorf("finding %d of the review of T%d is not defined", pos, view.Task.Seq)
	}
	runs, err := r.store.StepNodeChecks(ctx, review.Step)
	if err != nil {
		return enginehost.StepStart{}, fmt.Errorf("test runs of review step %s: %w", review.Step, err)
	}
	task := view.Task
	subject := Subject{Epic: epic, Task: &task, Base: task.Build.Base, Revision: task.Build.Revision}
	return VerifierStart(subject, review.Findings[pos], runs, id, role.Name), nil
}

// designJudgeStart returns the start of the design judge step id for the design task of view in epic. The step runs the
// roles file's verifier agent read-only at the revision the task's build reached, in the epic's repository, with the
// design judge's prompt, schema and return check.
func (r *Runner) designJudgeStart(epic store.ChangeRow, view View, id string) (enginehost.StepStart, error) {
	role, err := roles.Get(r.getenv, roleVerifier)
	if err != nil {
		return enginehost.StepStart{}, RoleError{Err: err}
	}
	task := view.Task
	return enginehost.StepStart{
		ID:          id,
		Agent:       role.Name,
		ReadOnly:    true,
		Workspace:   epic.Repository,
		Revision:    task.Build.Revision,
		Prompt:      DesignJudgePrompt(epic, task),
		Schema:      DesignJudgeSchema,
		ReturnCheck: DesignJudgeCheck,
		DoneValue:   statusDone,
		Epic:        epic.ID,
		Task:        taskLabel(task.Seq),
		Purpose:     fmt.Sprintf("Judge %s's design.", taskLabel(task.Seq)),
		Role:        "design-judge",
	}, nil
}

// orchestratorStart returns the start of the orchestrator step id that decides the request of view's task. The step runs
// the role file's orchestrator agent, or the planner's when the role file has no orchestrator key, read-only at the
// task's base in the epic's repository, with the orchestrator's prompt, schema and return check, which checks the
// return against the epic's tasks as they stand at the start.
func (r *Runner) orchestratorStart(
	ctx context.Context, epic store.ChangeRow, view View, id string,
) (enginehost.StepStart, error) {
	profiles, err := roles.Read(r.getenv)
	if err != nil {
		return enginehost.StepStart{}, RoleError{Err: err}
	}
	role, err := profiles.GetOr(roleOrchestrator, rolePlanner)
	if err != nil {
		return enginehost.StepStart{}, RoleError{Err: err}
	}
	host, err := r.hostOf(epic)
	if err != nil {
		return enginehost.StepStart{}, err
	}
	peers, err := r.peers(ctx, epic)
	if err != nil {
		return enginehost.StepStart{}, err
	}
	prompt, err := r.orchestratorPrompt(ctx, host, epic, view, peers)
	if err != nil {
		return enginehost.StepStart{}, err
	}
	task := view.Task
	return enginehost.StepStart{
		ID:          id,
		Agent:       role.Name,
		ReadOnly:    true,
		Workspace:   epic.Repository,
		Revision:    task.Build.Base,
		Prompt:      prompt + "\n## Writer profiles\n" + strings.Join(profiles.WriterLines(), "\n") + "\n",
		Schema:      OrchestratorSchema,
		ReturnCheck: orchestratorCheck(task, peers, profiles, host, epic, false),
		DoneValue:   statusDone,
		Epic:        epic.ID,
		Task:        taskLabel(task.Seq),
		Purpose:     fmt.Sprintf("Decide %s's request.", taskLabel(task.Seq)),
		Role:        "orchestrator",
	}, nil
}
