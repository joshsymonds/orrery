package build

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// execute carries out action for the task of view in epic, and reports whether the store or a start changed. A write
// or start that fails is logged and reports false, so the task waits for the next pass. An action that ends the step
// its escalation holds (EndStep) ends it first, with Steps.EndEscalated, and an end that fails is logged and reports
// false, so nothing is stored and the task waits for the next pass. An ActBackoff changes nothing and arms the wake of
// the epic for when its wait ends (wakeAfter).
func (r *Runner) execute(ctx context.Context, epic store.ChangeRow, view View, action Action) bool {
	if action.EndStep != "" && !r.endEscalated(ctx, epic, view, action.EndStep) {
		return false
	}
	if action.Kind == ActResumeHeld {
		return r.resumeEscalated(ctx, epic, view, action)
	}
	return r.carryOut(ctx, epic, view, action)
}

// endEscalated ends the step its escalation holds, step, with Steps.EndEscalated, before the decision on it is carried
// out. A failed end is logged and reports false, so the decision is not carried out and the task waits for the next pass.
func (r *Runner) endEscalated(ctx context.Context, epic store.ChangeRow, view View, step string) bool {
	if err := r.steps.EndEscalated(ctx, step); err != nil {
		r.report(ctx, epic.ID, view.Task.Seq, "end escalated step", err)
		return false
	}
	return true
}

// carryOut carries out action for the task of view in epic, which execute has already ended the escalated step of, if it
// names one, and reports whether the store or a start changed, as execute does.
func (r *Runner) carryOut(ctx context.Context, epic store.ChangeRow, view View, action Action) bool {
	switch action.Kind {
	case ActBackoff:
		r.wakeAfter(epic.ID, view.Task.Seq, action.Wait)
		return false
	case ActGuard:
		return r.guardCommit(ctx, epic, view, action)
	case ActSnapshot:
		return r.snapshotRefs(ctx, epic, view)
	case ActRefs:
		return r.checkRefs(ctx, epic, view, action)
	default:
		return r.carryBuildUnit(ctx, epic, view, action)
	}
}

func (r *Runner) carryBuildUnit(ctx context.Context, epic store.ChangeRow, view View, action Action) bool {
	switch action.Kind {
	case ActStartRun:
		return r.startRun(ctx, epic, view, action)
	case ActStartStep:
		return r.startUnit(ctx, epic, view, action)
	case ActRepro:
		return r.reproduce(ctx, epic, view, action)
	case ActBaselines:
		return r.startBaselines(ctx, epic, view.baselines)
	case ActOrdinaryCheck:
		return r.runOrdinaryCheck(ctx, epic, view, action)
	case ActFail:
		return r.fail(ctx, epic, view, action)
	case ActTry:
		return r.nextTry(ctx, epic, view, action)
	case ActGrant:
		return r.grant(ctx, epic, view, action)
	case ActDecide:
		return r.decide(ctx, epic, view, action)
	case ActAsk:
		return r.ask(ctx, epic, view, action)
	case ActResume:
		return r.resume(ctx, epic, view, action)
	case ActAccept:
		return r.accept(ctx, epic, view, action)
	default:
		return r.record(ctx, epic, view, action)
	}
}

// record carries out an action that is one store write of the task's build: a move, a move that wakes the planner, a
// free rerun after a fault, a settle of a checking version, a pause, a park, a review or a finding. Any other action
// does nothing and reports false.
func (r *Runner) record(ctx context.Context, epic store.ChangeRow, view View, action Action) bool {
	seq, from := view.Task.Seq, view.Task.Build
	switch action.Kind {
	case ActFault:
		err := r.store.SetTaskBuildFault(ctx, epic.ID, seq, from, action.Next, *action.Fault)
		return r.written(ctx, epic.ID, seq, "rerun unit after fault", err)
	case ActMove:
		if action.Triggers != nil {
			err := r.store.SetTaskBuildWaking(ctx, epic.ID, seq, from, action.Next, action.Triggers, r.now())
			return r.written(ctx, epic.ID, seq, "move build waking the planner", err)
		}
		if action.Notes != nil {
			err := r.store.SetTaskBuildNotes(ctx, epic.ID, seq, from, action.Next, action.Notes, action.Tells, r.now())
			return r.written(ctx, epic.ID, seq, "move build with notes", err)
		}
		return r.written(ctx, epic.ID, seq, "move build", r.store.SetTaskBuild(ctx, epic.ID, seq, from, action.Next))
	case ActSettleVersion:
		err := r.store.SettleTaskVersion(ctx, epic.ID, seq, from, action.Next, *action.Settle, r.now())
		return r.written(ctx, epic.ID, seq, "settle version", err)
	case ActPause:
		err := r.store.StopTask(ctx, epic.ID, seq, from, action.Next)
		return r.written(ctx, epic.ID, seq, "pause task", err)
	case ActPark:
		err := r.store.ParkTask(ctx, epic.ID, seq, from, action.Next, store.ParkClassTask, action.Reason, r.now())
		return r.written(ctx, epic.ID, seq, "park task", err)
	case ActReview:
		err := r.store.AddTaskReview(ctx, epic.ID, seq, from, action.Next, action.Review)
		return r.written(ctx, epic.ID, seq, "store review", err)
	case ActFinding:
		err := r.store.SetFindingResult(ctx, epic.ID, seq, from, action.Next, action.Finding)
		return r.written(ctx, epic.ID, seq, "store finding", err)
	default:
		return false
	}
}

// snapshotRefs stores the refs snapshot the implementer's step is checked against, with the tell snapshotOf gives when
// origin's default branch could not be read, in the same write.
func (r *Runner) snapshotRefs(ctx context.Context, epic store.ChangeRow, view View) bool {
	seq, from := view.Task.Seq, view.Task.Build
	host, err := r.hostOf(epic)
	if err != nil {
		r.failed(ctx, epic.ID, seq, "snapshot refs", err)
		return false
	}
	if handled, changed := r.useOffer(ctx, host, epic, view); handled {
		return changed
	}
	snap, tell, err := snapshotOf(ctx, host, r.store, epic)
	if err != nil {
		r.failed(ctx, epic.ID, seq, "snapshot refs", err)
		return false
	}
	next := from
	next.Refs = snap
	if tell != "" {
		tells := []store.Tell{{Text: taskLabel(seq) + " " + tell, Audience: store.TellOwner}}
		return r.written(ctx, epic.ID, seq, "store refs snapshot",
			r.store.SetTaskBuildTelling(ctx, epic.ID, seq, from, next, tells, r.now()))
	}
	return r.written(ctx, epic.ID, seq, "store refs snapshot", r.store.SetTaskBuild(ctx, epic.ID, seq, from, next))
}

// checkRefs stores the implementer's ref moves as the build no longer checks them, in one write with the tells of the
// moves that do not park. Each such tell is for no one (store.TellNone): it is kept in the epic's tells and routed to
// no surface. A move that parks stores the build and parks the epic with the reason, and the other tells ride that
// park.
func (r *Runner) checkRefs(ctx context.Context, epic store.ChangeRow, view View, action Action) bool {
	seq, from := view.Task.Seq, view.Task.Build
	moves := make([]store.Tell, 0, len(action.Tells))
	for _, text := range action.Tells {
		moves = append(moves, store.Tell{Text: text, Audience: store.TellNone})
	}
	var err error
	if action.Reason != "" {
		err = r.store.ParkTask(
			ctx, epic.ID, seq, from, action.Next, store.ParkClassRefMove, action.Reason, r.now(), moves...,
		)
	} else {
		err = r.store.SetTaskBuildTelling(ctx, epic.ID, seq, from, action.Next, moves, r.now())
	}
	return r.written(ctx, epic.ID, seq, "check ref moves", err)
}

// startRun starts the evidence run action names. A run of a unit past its first run, as a planner's retry_epic of a
// held build reruns it, is started retried, so its judge rules afresh rather than an earlier run's verdict standing for
// it. A run the evidence refuses started nothing, and is handled as startFault decides.
func (r *Runner) startRun(ctx context.Context, epic store.ChangeRow, view View, action Action) bool {
	seq := view.Task.Seq
	// All proofs share a task label. Request a fresh ruling even if another proof used identical inputs.
	fresh := view.staged || view.Task.Build.Rerun > 0 || len(view.Task.AdditionalEvidence) > 0
	_, err := r.evidence.RunTask(ctx, action.ID, epic.ID, seq, action.Revision, action.Phase, fresh)
	if errors.Is(err, enginehost.ErrEvidenceRefused) {
		return r.execute(ctx, epic, view, startFault(view, err))
	}
	return r.written(ctx, epic.ID, seq, "start evidence run", err)
}

// startUnit starts the step action names and records its id as the build's step. An orchestrate unit records nothing,
// since its build's step is the implementer step it decides, and its own step is found by its derived id. A
// reproduction judge step records nothing either, for the same reason: each judge is found by its derived id. A role
// error parks the epic as an orchestrator park, which stops every task, and holds the task's build parked, so the
// build releases once the epic's park is retried. A reproduction judge that does not start is a note, and the green
// run starts once it is kept (reproJudgeRefused). Any other start error started nothing, and is handled as startFault
// decides.
func (r *Runner) startUnit(ctx context.Context, epic store.ChangeRow, view View, action Action) bool {
	seq, from := view.Task.Seq, view.Task.Build
	id, err := r.startStep(ctx, epic, view, action)
	var roleErr RoleError
	switch {
	case errors.Is(err, store.ErrChangePaused):
		// Resume wakes the same unit, including any pending reproduction judge.
		return false
	case err == nil && (action.Unit == StageOrchestrate || action.Unit == unitReproJudge):
		return true
	case err == nil:
		next := from
		next.Step = id
		return r.written(ctx, epic.ID, seq, "record step", r.store.SetTaskBuild(ctx, epic.ID, seq, from, next))
	case errors.As(err, &roleErr):
		if !r.written(ctx, epic.ID, seq, "park epic on role error",
			r.store.ParkEpic(ctx, epic.ID, store.ParkClassOrchestrator, err.Error(), r.now())) {
			return false
		}
		next := from
		next.Held = HeldParked
		hold := r.store.SetTaskBuild(ctx, epic.ID, seq, from, next)
		return r.written(ctx, epic.ID, seq, "hold build on role error", hold)
	case action.Unit == unitReproJudge:
		return r.execute(ctx, epic, view, reproJudgeRefused(view, err))
	default:
		return r.execute(ctx, epic, view, startFault(view, err))
	}
}

// fail ends the try the task's unit failed in, with action's failure, in one write (store.Store.EndTry). The try's outcome
// records the cause, the gate, the assertion, the step, the tree the failure came from and its signature (sign), and the
// Engineer receives a confirmed defect with the same assignment (CorrectTry).
// A failure that repeats an earlier try of the task
// at the same tree, with the same signature, hands the task to the planner instead: the build holds
// parked and the epic parks with a reason that names those tries. An action with a Park hands the task to the planner
// in the same write too. A decision's record is written in the same write, and counts one more decision on the build,
// as every decision does.
func (r *Runner) fail(ctx context.Context, epic store.ChangeRow, view View, action Action) bool {
	seq, from := view.Task.Seq, view.Task.Build
	cause := store.ClimbCause(action.Reason, action.Decision != nil)
	to := from
	if from.Stage == StageGreen && view.Run != nil && len(view.Task.AdditionalEvidence) > 0 {
		// Keep the failing run alongside the earlier greens for the next ruling.
		to.KeepProof(view.Run.ID)
	}
	to = endedBuild(to, cause)
	if action.Decision != nil {
		to.Decisions++
	}
	move := action.Move
	if move.MovedBy == "" {
		move.MovedBy = store.MovedByUnit
	}
	move.Cause = cause
	move.Step = from.Step
	move.Tree = tryTree(view, from)
	if action.retained != nil {
		// The try the receipt first failed names its revision, as every green does.
		move.Tree = action.retained.check.Revision
	}
	move.NeedsFiles = action.NeedsFiles
	move, repeat, err := r.sign(ctx, epic, view, action, move)
	if err != nil {
		r.failed(ctx, epic.ID, seq, "sign failure", err)
		return false
	}
	park := action.Park
	if repeat != "" {
		park = repeat
	}
	if park == "" && correctionDue(view, action, move) {
		return r.correctTry(ctx, epic, view, move)
	}
	err = r.store.EndTry(ctx, epic.ID, seq, from, to, move, park, action.Decision, r.now())
	return r.written(ctx, epic.ID, seq, "end try", err)
}

// Keep the existing workspace and comparison base on an assignment.
// Planned work may need to carry its changes onto a new integration base.
func (r *Runner) correctTry(ctx context.Context, epic store.ChangeRow, view View, move store.RungMove) bool {
	task := view.Task
	next := store.ClimbedBuild(task.Build, store.RungOf(task.Build)+1, correction(view, move.Cause))
	next.Decided = sampled(task.Build.Decided)
	var version *store.TaskVersionInput
	if !task.DirectAssignment() {
		carried, note, ok := r.carry(ctx, epic, view, next)
		if !ok {
			return false
		}
		next = carried
		if note != "" {
			kept := withCarryNote(
				store.TaskVersionInput{Source: store.SourceCarry, Reason: "the engineer corrects its failed try"},
				task.Deliverable,
				note,
			)
			version = &kept
		}
	}
	err := r.store.CorrectTry(ctx, epic.ID, task.Seq, task.Build, next, move, version, r.now())
	return r.written(ctx, epic.ID, task.Seq, "return defect to engineer", err)
}

// endedBuild returns the build a try ends on, from the build it was on, with cause as its failure: the orchestrate unit
// decides it, with no verdicts and no hold. fail and an orchestrator-written try after a request both end a try so.
func endedBuild(from store.TaskBuild, cause string) store.TaskBuild {
	to := from
	to.Stage = StageOrchestrate
	to.Failure = cause
	to.NoVerdicts = ""
	to.Held = ""
	return to
}

// sign signs the unit failure action ends view's try with, move being the try's move: the signature of the facts
// unitFailureKind names, and the park reason of the earlier tries of the task it repeats at the same tree (repeatPark),
// "" when it repeats none. A failure with no kind of facts is unsigned, so no try repeats it.
func (r *Runner) sign(
	ctx context.Context, epic store.ChangeRow, view View, action Action, move store.RungMove,
) (store.RungMove, string, error) {
	facts, signed, err := r.unitFacts(ctx, view, action)
	if err != nil || !signed {
		return move, "", err
	}
	move.Signature = signatureOf(facts)
	repeat, err := r.repeatPark(ctx, epic, view, move)
	return move, repeat, err
}

// unitFacts returns the facts of the unit failure action ends view's try with, as unitFailureKind names its kind, and
// whether it has any. A green run's facts include its capture's log, so a log that cannot be read is an error, and the
// try is not ended until the log can be read.
func (r *Runner) unitFacts(ctx context.Context, view View, action Action) (failureFacts, bool, error) {
	switch unitFailureKind(view, action) {
	case failureCheck:
		return checkFacts(*view.Step), true, nil
	case failureGreen:
		if kept := action.retained; kept != nil {
			return captureFacts(kept.check, kept.pos), true, nil
		}
		if check := view.ordinaryCheck; check != nil {
			return captureFacts(*check, view.Task.Build.ProofPos), true, nil
		}
		log, err := r.runLog(ctx, *view.Run)
		if err != nil {
			return failureFacts{}, false, err
		}
		facts := greenFacts(*view.Run, log)
		facts.Proof = view.Task.Build.ProofPos
		return facts, true, nil
	case failureFinding:
		return findingFacts(action.Move.Gate), true, nil
	}
	return failureFacts{}, false, nil
}

// runLog returns the log run left on its stdout, read when the run kept one, and "" when it kept none.
func (r *Runner) runLog(ctx context.Context, run store.EvidenceRun) (string, error) {
	if run.LogHash == "" {
		return "", nil
	}
	data, _, err := r.evidence.Artifact(ctx, run.ID, "")
	if err != nil {
		return "", fmt.Errorf("read log of run %s: %w", run.ID, err)
	}
	return string(data), nil
}

// repeatPark returns the park reason of the failure move ends when an earlier try of view's task, in its current
// generation, failed with the same signature at the same tree, and "" when none did. The reason names each such try by
// its number, its step and its cause, and says the failure repeats them at that tree, so the planner decides.
func (r *Runner) repeatPark(ctx context.Context, epic store.ChangeRow, view View, move store.RungMove) (string, error) {
	seq, rung := view.Task.Seq, store.RungOf(view.Task.Build)
	var earlier []store.TaskRung
	for _, try := range view.Task.Rungs {
		if try.Rung < rung {
			earlier = append(earlier, try)
		}
	}
	repeats := repeatedTries(earlier, move.Tree, move.Signature)
	if len(repeats) == 0 {
		return "", nil
	}
	named := make([]string, 0, len(repeats))
	for _, try := range repeats {
		failure, err := r.store.TryFailureOf(ctx, epic.ID, seq, try.Rung)
		if err != nil {
			return "", fmt.Errorf("read the failure of try %d of task %d of epic %s: %w", try.Rung, seq, epic.ID, err)
		}
		step := ""
		if failure.Step != "" {
			step = "step " + failure.Step + ": "
		}
		named = append(named, fmt.Sprintf("try %d (%s%s)", try.Rung, step, try.Reason))
	}
	return fmt.Sprintf(
		"%s try %d: the failure repeats %s at the same tree %s, so the planner decides",
		taskLabel(seq), rung, strings.Join(named, "; "), move.Tree,
	), nil
}

// tryTree returns the tree a failure of the build from ran against: the HEAD tree the view read of the implementer step
// the failure came from, or the build's revision when the view reads no step's tree.
func tryTree(view View, from store.TaskBuild) string {
	if view.Tree != "" {
		return view.Tree
	}
	return from.Revision
}

// nextTry starts the task's next try, action's Next, in one write (store.Store.StartTry). The kind of the try is an
// ordinary attempt for the current writer or an orchestrator-directed try when the version changes the writer.
// The kept work moves onto the base the try lands on first (carry), and when git keeps the work rather than moving it,
// the try's version names the ref it is kept on (withCarryNote). A carry that fails writes nothing, and the next pass
// tries again. A task whose try is still open is a request, which the orchestrator's writer hands on: that try ends
// first, in its own write (EndTry), as a unit's failure with action's Reason as its cause, and the orchestrator's try
// starts from the build it leaves. A try that ended is started as it is.
func (r *Runner) nextTry(ctx context.Context, epic store.ChangeRow, view View, action Action) bool {
	seq, from := view.Task.Seq, view.Task.Build
	next, note, carried := r.carry(ctx, epic, view, action.Next)
	if !carried {
		return false
	}
	version := action.Version
	if note != "" {
		version = withCarryNote(version, view.Task.Deliverable, note)
	}
	kind := store.RungAttempt
	if version.Writer != "" {
		kind = store.RungOrchestrator
	}
	if !endedTry(view.Task) {
		cause := store.ClimbCause(action.Reason, true)
		ended := endedBuild(from, cause)
		move := store.RungMove{MovedBy: store.MovedByUnit, Cause: cause, Step: from.Step, Tree: tryTree(view, from)}
		if err := r.store.EndTry(ctx, epic.ID, seq, from, ended, move, "", nil, r.now()); err != nil {
			return r.written(ctx, epic.ID, seq, "end try", err)
		}
		from = ended
	}
	err := r.store.StartTry(ctx, epic.ID, seq, from, next, kind, &version, action.Decision, r.now())
	return r.written(ctx, epic.ID, seq, "start next try", err)
}

// withCarryNote returns version with note added to the deliverable it stores: the deliverable version gives, or
// deliverable, the task's own when version gives none, then a blank line and note. The task's spec names the ref the
// kept work is on this way, as the reviewers and every later try read it.
func withCarryNote(version store.TaskVersionInput, deliverable, note string) store.TaskVersionInput {
	text := deliverable
	if version.Deliverable != nil {
		text = *version.Deliverable
	}
	text += "\n\n" + note
	version.Deliverable = &text
	return version
}

// carry carries the kept work of the task of view onto the base the try next starts on: the epic's candidate, or its
// stored base when it has none, as readRequest reads a waiting build's base. A base that is empty or is the task's own
// base carries nothing, when the checkout is on it too (checkoutBase). When git merges the implement worktree's work
// onto that base and cuts the task's next branch there (moveWork), next moves onto that base (onBase). When the move is
// refused, the work is kept on CarryRef, and next takes the base the checkout is on, with the note that names the ref
// returned for the try's version (withCarryNote). It returns next, the note, and true. A move left unfinished and a keep
// that fails are reported, and carry returns false, so nothing is written and the next pass tries again.
func (r *Runner) carry(
	ctx context.Context, epic store.ChangeRow, view View, next store.TaskBuild,
) (store.TaskBuild, string, bool) {
	seq, from := view.Task.Seq, view.Task.Build
	if view.Task.SubmissionFinding() != "" && epic.Candidate == "" {
		// The correction is already on the integrated tip. Keep its checkout
		// and original receipts across a ruling as on a direct retry.
		return next, "", true
	}
	newBase := epic.Candidate
	if newBase == "" {
		newBase = epic.StoredBase
	}
	host, base, err := r.checkout(ctx, epic, view)
	if err != nil {
		r.failed(ctx, epic.ID, seq, "carry work", err)
		return next, "", false
	}
	if newBase == "" || (newBase == base && base == from.Base) {
		return onBase(view.Task, next, base), "", true
	}
	path, wip := ImplementWorktree(r.stateDir, epic.ID, view.Task), WipRef(epic.ID, seq)
	moveErr := r.moveWork(ctx, host, epic, view, base, newBase)
	if moveErr == nil {
		return onBase(view.Task, next, newBase), "", true
	}
	if errors.Is(moveErr, errMoveUnfinished) {
		r.failed(ctx, epic.ID, seq, "carry work", moveErr)
		return next, "", false
	}
	ref := CarryRef(epic.ID, seq, next.Attempt)
	commit, keepErr := r.git.KeepWork(ctx, host, path, wip, ref)
	if keepErr != nil {
		r.failed(ctx, epic.ID, seq, "keep work", keepErr)
		return next, "", false
	}
	note := fmt.Sprintf(
		"orreryd could not carry %s's work onto the epic's branch at %s: %v. The work of the earlier tries stays in "+
			"this task's worktree on its base %s, and is kept at %s (commit %s).",
		taskLabel(seq), newBase, moveErr, base, ref, commit,
	)
	return onBase(view.Task, next, base), note, true
}

// checkout returns epic's host and the base the implement worktree of view's task is on (checkoutBase).
func (r *Runner) checkout(ctx context.Context, epic store.ChangeRow, view View) (hostexec.Host, string, error) {
	host, err := r.hostOf(epic)
	if err != nil {
		return nil, "", err
	}
	path := ImplementWorktree(r.stateDir, epic.ID, view.Task)
	base, err := checkoutBase(ctx, host, path, epic.ID, view.Task.Seq, view.Task.Build.Base)
	return host, base, err
}

// errMoveUnfinished is a move that failed with the checkout already on its new base, or where that cannot be read. The
// build must then record neither base. The move is whole once it runs again.
var errMoveUnfinished = errors.New("the move did not finish")

// moveWork moves the implement worktree of view's task, which is on base, onto to, keeping its work (MoveTaskWorktree).
// It refuses a to that lacks base (checkBaseKept). An error is a refusal that left the checkout on base, unless it is
// errMoveUnfinished.
func (r *Runner) moveWork(
	ctx context.Context, host hostexec.Host, epic store.ChangeRow, view View, base, to string,
) error {
	seq, path := view.Task.Seq, ImplementWorktree(r.stateDir, epic.ID, view.Task)
	wip := WipRef(epic.ID, seq)
	err := checkBaseKept(ctx, host, path, wip, base, to)
	if errors.Is(err, errBaseWithdrawn) {
		return err
	}
	if err == nil {
		err = r.git.MoveTaskWorktree(ctx, host, path, wip, epic.ID, seq, to)
	}
	if err == nil {
		return nil
	}
	moved, readErr := isAncestor(ctx, host, path, to, headRef)
	if moved || readErr != nil {
		return errors.Join(errMoveUnfinished, err, readErr)
	}
	return fmt.Errorf("move work: %w", err)
}

// grant gives the task the files action names and stores action's build, which runs its implementer again in the same
// worktree.
func (r *Runner) grant(ctx context.Context, epic store.ChangeRow, view View, action Action) bool {
	seq := view.Task.Seq
	err := r.store.GrantTaskFiles(ctx, epic.ID, seq, view.Task.Build, action.Next, store.TaskVersionInput{
		Source: store.SourceGrant, Step: view.Task.Build.Step, Reason: action.Next.Failure, Files: action.NeedsFiles,
	}, r.now())
	return r.written(ctx, epic.ID, seq, "grant files", err)
}

// decide carries out an orchestrator's rerun, grant or re-brief: in one write the task's version, action's Version, is
// stored with the files it adds and removes, its build moves to action's, and the decision is recorded
// (store.Store.RerunTask). It moves no work. The build takes the base the checkout is on, which an interrupted handoff
// can have left unrecorded (checkoutBase).
func (r *Runner) decide(ctx context.Context, epic store.ChangeRow, view View, action Action) bool {
	seq := view.Task.Seq
	_, base, err := r.checkout(ctx, epic, view)
	if err != nil {
		r.failed(ctx, epic.ID, seq, "carry out decision", err)
		return false
	}
	next := onBase(view.Task, action.Next, base)
	err = r.store.RerunTask(ctx, epic.ID, seq, view.Task.Build, next, action.Version, *action.Decision, r.now())
	return r.written(ctx, epic.ID, seq, "carry out decision", err)
}

// resumeEscalated carries out an orchestrator's ruling that resumes the implementer step action names, which its
// escalation holds: the step is sent action's Reason as its engine nudge, when the hold still stands (StepHeld), and
// then the build is stored back on implement under the same step and rerun, with the decision recorded
// (store.Store.RerunTask). The ruling changes no spec, so the store stores no version. A nudge the engine refuses is
// logged and stores nothing, so the task waits for the next pass.
func (r *Runner) resumeEscalated(ctx context.Context, epic store.ChangeRow, view View, action Action) bool {
	seq := view.Task.Seq
	if action.StepHeld {
		if err := r.steps.ResumeEscalated(ctx, action.ID, action.Reason); err != nil {
			r.report(ctx, epic.ID, seq, "resume escalated step", err)
			return false
		}
	}
	err := r.store.RerunTask(
		ctx, epic.ID, seq, view.Task.Build, action.Next, store.TaskVersionInput{}, *action.Decision, r.now(),
	)
	return r.written(ctx, epic.ID, seq, "resume escalated step", err)
}

// ask opens the owner question an orchestrator's ask names, with the tell that carries it, holds the build on it and
// records the decision, in one write (store.Store.AskTask). A question the store refuses decides nothing: the
// orchestrator runs again, or the task parks for the planner when the refusal repeats, with the refusal as what it
// was refused for (orchestratorRerun), and no try is ended.
func (r *Runner) ask(ctx context.Context, epic store.ChangeRow, view View, action Action) bool {
	seq := view.Task.Seq
	err := r.store.AskTask(
		ctx, epic.ID, seq, view.Task.Build, action.Next, *action.Question, action.Reason, *action.Decision, r.now(),
	)
	if errors.Is(err, store.ErrBadQuestion) && view.Step != nil {
		return r.execute(ctx, epic, view, orchestratorRerun(
			view, view.Step.End, []string{err.Error()}, []string{askRefusedClass},
		))
	}
	return r.written(ctx, epic.ID, seq, "ask owner", err)
}

// askRefusedClass is what a no-decision key holds of a question the store refused, in place of the refusal's text, which
// may quote the orchestrator's question.
const askRefusedClass = "ask: the store refused the question"

// resume moves a waiting build's implement worktree onto action's revision, keeping its work, as a new task branch
// that holds the work merged into the revision (moveWork), then stores action's build. A refused move ends the try
// through fail, with `T<seq> could not move onto the new base <base>: <error>` as its failure, and the orchestrator
// decides the next try, which carries the work onto its base (nextTry). A move left unfinished is reported and writes
// nothing, so the next pass finishes it. One that fails the same way again ends the try too (afterAction).
func (r *Runner) resume(ctx context.Context, epic store.ChangeRow, view View, action Action) bool {
	seq, from := view.Task.Seq, view.Task.Build
	host, base, err := r.checkout(ctx, epic, view)
	if err != nil {
		r.failed(ctx, epic.ID, seq, "resume build", err)
		return false
	}
	err = r.moveWork(ctx, host, epic, view, base, action.Revision)
	if errors.Is(err, errMoveUnfinished) {
		r.failed(ctx, epic.ID, seq, "resume build", err)
		return false
	}
	if err != nil {
		reason := fmt.Sprintf("%s could not move onto the new base %s: %v", taskLabel(seq), action.Revision, err)
		return r.fail(ctx, epic, view, Action{Kind: ActFail, Reason: reason})
	}
	return r.written(ctx, epic.ID, seq, "resume build", r.store.SetTaskBuild(ctx, epic.ID, seq, from, action.Next))
}

// accept pins the task's revision under refs/orrery, accepts the task with its review, then removes its worktrees.
func (r *Runner) accept(ctx context.Context, epic store.ChangeRow, view View, action Action) bool {
	seq, from := view.Task.Seq, view.Task.Build
	ref := refsOrreryPrefix + Slug(epic.ID) + "/" + taskLabel(seq)
	host, err := r.hostOf(epic)
	if err == nil {
		err = r.git.Pin(ctx, host, epic.Repository, ref, from.Revision)
	}
	if err != nil {
		r.failed(ctx, epic.ID, seq, "pin accepted task", err)
		return false
	}
	err = r.store.AcceptTask(ctx, epic.ID, seq, from, action.Reason)
	if !r.written(ctx, epic.ID, seq, "accept task", err) {
		return false
	}
	r.removeWorktrees(ctx, epic, seq)
	return true
}

// wakeAfter arms one wake of epic's flow for task seq, whose unit waits out wait before its free rerun starts: once wait
// has passed, the Runner's Wake is called with epic, so the pass that then reads the task starts the unit. A task whose
// wake is armed arms no second, and the wake clears its mark before it calls Wake, so a later wait arms its own. A
// Runner with no Wake arms nothing.
func (r *Runner) wakeAfter(epic string, seq int64, wait time.Duration) {
	if r.wake == nil {
		return
	}
	key := epic + "\x00" + taskLabel(seq)
	r.waitMu.Lock()
	defer r.waitMu.Unlock()
	if r.waking[key] {
		return
	}
	r.waking[key] = true
	r.afterFunc(wait, func() {
		r.waitMu.Lock()
		delete(r.waking, key)
		r.waitMu.Unlock()
		r.wake([]string{epic})
	})
}

// removeWorktrees removes the worktrees of task seq. The task's state is stored before this runs, so a failure is
// logged and the task stays as it is.
func (r *Runner) removeWorktrees(ctx context.Context, epic store.ChangeRow, seq int64) {
	host, err := r.hostOf(epic)
	if err == nil {
		err = r.git.RemoveWorktrees(ctx, host, epic.Repository, TaskDir(r.stateDir, epic.ID, seq))
	}
	r.report(ctx, epic.ID, seq, "remove task worktrees", err)
}

// report logs err, the failure of action for task seq of epic.
func (r *Runner) report(ctx context.Context, epic string, seq int64, action string, err error) {
	if err != nil {
		r.logger.ErrorContext(ctx, "build action failed", "action", action, "epic", epic, "task", seq, "err", err)
	}
}

// written reports whether a write that returned err changed the store, and logs its failure otherwise.
func (r *Runner) written(ctx context.Context, epic string, seq int64, action string, err error) bool {
	r.report(ctx, epic, seq, action, err)
	return err == nil
}
