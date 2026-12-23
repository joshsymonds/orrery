package interpret

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/store"
)

// turnRunning is the state of a planner turn that has not ended. A turn runs its planner step, which the epic's steps
// do not list.
const turnRunning = "running"

// evidenceEnded is the state of an evidence run that has ended. Its other states, capturing and judging, are running.
const evidenceEnded = "ended"

// triggerPending is the state of a trigger no turn has claimed yet, as the store holds it.
const triggerPending = "pending"

// stallable is an epic a pass may find stalled: one it started nothing for and that may stall. decided holds the rows
// the pass's walk of the epic last decided on, and is nil when the pass made no decision for it, as for an epic at rest.
// revision is the epic's revision (store.ChangeRow.Revision) as the pass left the epic: that of decided, or, for an epic
// the pass made no decision for, that of the row the pass listed it with.
type stallable struct {
	epic     string
	revision int64
	decided  *store.EpicFlow
}

// passStalls checks each of the stallable epics a pass covered: one that started nothing. It parks or wakes the planner
// of each idle one (see stallCheck). The open amendments are read once for the pass, and a read that fails is logged,
// so no epic is judged this pass. An epic whose check fails is logged, and a later pass judges it again.
func (r *Runner) passStalls(ctx context.Context, candidates []stallable) {
	if len(candidates) == 0 {
		return
	}
	amendments, err := r.store.OpenAmendments(ctx)
	if err != nil {
		r.logger.ErrorContext(ctx, "list open evidence amendments", "err", err)
		return
	}
	amending := make(map[string]bool, len(amendments))
	for _, amended := range amendments {
		amending[amended.Epic] = true
	}
	for _, candidate := range candidates {
		if ctx.Err() != nil {
			return
		}
		if err = r.stallCheck(ctx, candidate, amending[candidate.epic]); err != nil {
			r.logger.ErrorContext(ctx, "check epic for a stall", "epic", candidate.epic, "err", err)
		}
	}
}

// stallCheck judges the epic of candidate idle only when both the rows the pass's walk last decided on and the epic's
// flow read again now are idle (stallIdle). Work that was under way when the walk decided, and has ended since, is
// what the walk waited on, and its end wakes a pass that decides the next action, so the epic is not idle. An epic the
// pass did not walk is judged on the flow read now alone. Either way, the flow read now must be at the revision the
// pass left the epic at (stallable.revision). A write that moved the revision changed the epic after the pass decided on
// it, so no walk has decided on the rows it has now, and the epic is not judged in this pass. The planner's pass carries
// out a turn's actions between the walk and this check, so a retry_node that turned a parked run running leaves a run
// whose work the next walk prepares and starts: it has no revision, host call, check or evidence run yet, and it is not
// idle. An owner's retry that lands there leaves the same. The write wakes the epic (store.Store.ListenEpicsChanged,
// which orreryd hands Wake), so a pass follows that decides on the rows as they are, and its stall check judges them. A
// step's start and end and a host call's move no revision, so those are read as work under way, as below, and not by
// the revision. An idle epic is judged as follows. An epic with no running
// plan run is parked at once with a stall park, a planner park (see parkStall). Otherwise, when its latest stall has
// the mark the epic has now, so no task, node run or action came since that stall, it is parked with a stall park too,
// whose reason says that nothing changed since that stall: the planner settles it, with the fact in front of it. Any
// other idle epic gets its stall: a pending stall trigger whose cause says what each open task waits on (stallCause),
// so the next pass gives the plan run its turn. An epic that holds a standing wait is not idle, so it gets neither
// trigger nor park: the wait is what it waits on, and once the wait ends the next pass judges it as any other idle epic.
// An epic with no park in its slot whose open tasks are all held parked on their own task parks is waiting on the
// planner's answer to those parks, so it is not idle either, on any pass (awaitingTaskParks). An idle epic that holds a
// gathering run nothing works on has those runs sent back to its gatherers instead (releaseHeld), when the Runner has
// gatherers to wake, and is not judged for a stall in that pass. A judging run that nothing judges, idle epic or not, is
// handed to the Runner's Judges to take up again (takeUpJudging), from the rows the walk decided on when those are not
// idle, and otherwise from the rows read again, and an epic with such a run is not judged for a stall in that pass.
// amending reports whether one of the epic's amendments is checking or capturing. An epic with a host call under way is
// not judged at all: it waits on that call, and the call's end decides it (see driveHost). The call is read before the
// flow, so a call that ended has its work's writes in the flow read after it.
func (r *Runner) stallCheck(ctx context.Context, candidate stallable, amending bool) error {
	_, open, err := r.store.OpenHostCall(ctx, candidate.epic)
	if err != nil {
		return fmt.Errorf("read host call of epic %s: %w", candidate.epic, err)
	}
	if open {
		return nil
	}
	if candidate.decided != nil && !stallIdle(*candidate.decided, amending, r.judgeHeld) {
		_, err = r.takeUpJudging(ctx, *candidate.decided)
		return err
	}
	epic := candidate.epic
	flow, err := r.store.EpicFlow(ctx, epic)
	if err != nil {
		return fmt.Errorf("read epic %s: %w", epic, err)
	}
	if took, takeErr := r.takeUpJudging(ctx, flow); took || takeErr != nil {
		return takeErr
	}
	if flow.Epic.Revision != candidate.revision || !stallIdle(flow, amending, r.judgeHeld) {
		return nil
	}
	if r.gatherers != nil && slices.ContainsFunc(flow.Underway.Unserved, heldGathering) {
		return r.releaseHeld(ctx, epic)
	}
	return r.stallOf(ctx, flow)
}

// heldGathering reports whether run, a run nothing works on, is a gathering run an ended gatherer holds, not one that
// waits and not one that is judging.
func heldGathering(run store.UnservedRun) bool {
	return !run.Waiting && !run.Judging
}

// judgeHeld reports whether run, a run the store finds nothing working on, is held by a judge all the same: it is judging
// and a judge of it is under way in this process (Judges.Judging), which the store cannot see, since a judge's start runs
// before its step is stored. A Runner with no Judges cannot tell, so it counts every judging run as its judge's.
func (r *Runner) judgeHeld(run store.UnservedRun) bool {
	return run.Judging && (r.judges == nil || r.judges.Judging(run.ID))
}

// takeUpJudging hands the judging runs of flow that nothing judges to the Runner's Judges, which takes each up again
// (Judges.TakeUpJudging), and reports whether flow held any. A run nothing judges is a judging run with no judge step whose
// end is not stored (store.UnservedRun) and no judge under way in this process (judgeHeld). The rows may be older than the
// pass's end, and the Judges reads each run again before it judges it, so a run that ended since is left as it is. A
// Runner with no Judges hands none. Each run taken up is logged with its epic.
func (r *Runner) takeUpJudging(ctx context.Context, flow store.EpicFlow) (bool, error) {
	if r.judges == nil {
		return false, nil
	}
	var orphans []string
	for _, run := range flow.Underway.Unserved {
		if run.Judging && !r.judgeHeld(run) {
			orphans = append(orphans, run.ID)
		}
	}
	if len(orphans) == 0 {
		return false, nil
	}
	taken, err := r.judges.TakeUpJudging(ctx, orphans)
	if len(taken) > 0 {
		r.logger.WarnContext(ctx, "judging evidence runs nothing judged taken up again", "epic", flow.Epic.ID,
			"runs", taken)
	}
	if err != nil {
		return true, fmt.Errorf("take up the judging runs of epic %s: %w", flow.Epic.ID, err)
	}
	return true, nil
}

// releaseHeld sends the gathering runs of epic that nothing works on back to waiting
// (store.Store.ReleaseOrphanedBriefs) and wakes the epic's gatherers, which take them. No planner action writes a
// gathering run, so a stall that named them would wake the planner for a move it does not have. The gatherer that held
// each stays in the run's history with how it ended, which the next gatherer reads. The epic is not judged for a stall
// in this pass: its runs now wait for the gatherer the wake starts, so they are under way, and a later pass reads them
// as waiting for a gatherer, which a failed start makes idle and names in the stall cause (see waitingLines).
func (r *Runner) releaseHeld(ctx context.Context, epic string) error {
	released, err := r.store.ReleaseOrphanedBriefs(ctx, epic)
	if err != nil {
		return fmt.Errorf("send the gathering runs of epic %s back to waiting: %w", epic, err)
	}
	if len(released) == 0 {
		return nil
	}
	ids := make([]string, 0, len(released))
	for _, run := range released {
		ids = append(ids, run.ID)
	}
	r.logger.WarnContext(ctx, "gathering runs nothing worked on sent back to waiting", "epic", epic, "runs", ids)
	r.gatherers.Wake(ctx, epic)
	return nil
}

// stallOf judges the idle epic whose rows are flow, as stallCheck gives.
func (r *Runner) stallOf(ctx context.Context, flow store.EpicFlow) error {
	epic := flow.Epic.ID
	mark, err := r.store.StallMark(ctx, epic)
	if err != nil {
		return fmt.Errorf("read stall mark of epic %s: %w", epic, err)
	}
	if flow.Epic.Parked != "" {
		return r.parkedStall(ctx, flow, mark)
	}
	if !hasRunningPlan(flow.Runs) {
		return r.parkStall(ctx, epic, flow, mark, "no plan run was running")
	}
	latest, stalled, err := r.store.LatestStall(ctx, epic)
	if err != nil {
		return fmt.Errorf("read latest stall of epic %s: %w", epic, err)
	}
	if stalled && latest.Mark == mark {
		return r.parkStall(ctx, epic, flow, mark, fmt.Sprintf(
			"the last stall, %d at %s, changed nothing: no task, node run or planner action came since it",
			latest.Seq, latest.At.UTC().Format(time.RFC3339)))
	}
	cause, err := r.stallText(ctx, flow, mark, "")
	if err != nil {
		return err
	}
	if err = r.store.WakeStall(ctx, epic, cause, mark, r.now()); err != nil {
		return fmt.Errorf("wake epic %s with a stall: %w", epic, err)
	}
	return nil
}

// parkedStall judges the idle epic whose rows are flow, which holds a planner park nothing wakes, by its structure
// (store.StallMark.SameStructure): its tasks, node runs, park and stored base, compared with every earlier stall of the
// park it holds, since a planner action, taken or refused, moves none of them. A structure no earlier stall of the park
// had gets a stall trigger, which wakes the planner with the cause. One an earlier stall of the park had is no progress
// since the planner was woken for it, so waking it again would change nothing: the stall is recorded halted, and the
// steerer is told what moves the epic, once for the structure, since a halted stall of it stops the check there.
func (r *Runner) parkedStall(ctx context.Context, flow store.EpicFlow, mark store.StallMark) error {
	epic := flow.Epic.ID
	stalls, err := r.store.StallsOfPark(ctx, epic, mark.Park)
	if err != nil {
		return fmt.Errorf("read stalls of epic %s: %w", epic, err)
	}
	var earlier *store.EpicStall
	for i := range stalls {
		if !stalls[i].Mark.SameStructure(mark) {
			continue
		}
		if stalls[i].Halted {
			return nil
		}
		if earlier == nil {
			earlier = &stalls[i]
		}
	}
	if earlier == nil {
		cause, causeErr := r.stallText(ctx, flow, mark, "")
		if causeErr != nil {
			return causeErr
		}
		if err = r.store.WakeStall(ctx, epic, cause, mark, r.now()); err != nil {
			return fmt.Errorf("wake epic %s with a stall: %w", epic, err)
		}
		return nil
	}
	if err = r.store.HaltStall(ctx, epic, haltText(flow.Epic, *earlier), mark, r.now()); err != nil {
		return fmt.Errorf("halt the stall of epic %s: %w", epic, err)
	}
	return nil
}

// haltText is the steerer's tell of a halted stall of epic, whose structure earlier, a stall of the same park, already
// had: the park, that nothing structural came since the planner was woken for that stall, that nothing wakes the
// planner again until something moves, and the calls that move the epic.
func haltText(epic store.ChangeRow, earlier store.EpicStall) string {
	return fmt.Sprintf(
		"epic %s holds its %s park and is idle with nothing changed since stall %d woke its planner: no "+
			"task, node run, stored base or park came since, so the stall check wakes it no more. change_kick wakes the "+
			"planner with your words, orrery change retry ends the park, and change_close closes the epic. The park: %s",
		epic.ID,
		epic.ParkClass,
		earlier.Seq,
		firstLine(epic.Parked),
	)
}

// parkStall parks epic with a stall park whose reason is the stall cause of flow with why, the reason the epic is
// parked. A stall park is a planner park, so the reason is the cause of the trigger that wakes the planner.
func (r *Runner) parkStall(
	ctx context.Context, epic string, flow store.EpicFlow, mark store.StallMark, why string,
) error {
	reason, err := r.stallText(ctx, flow, mark, why)
	if err != nil {
		return err
	}
	if err = r.store.ParkStall(ctx, epic, reason, mark, r.now()); err != nil {
		return fmt.Errorf("park epic %s with a stall: %w", epic, err)
	}
	return nil
}

// stallIdle reports whether the epic whose rows are flow is idle, so the pass that read them left it as it was. Its
// phase is live, it is neither paused nor parked, and no step, node check, evidence run, planner turn or amendment
// (amending) is under way. It holds no standing wait (flow.Waiting), which is work it waits on. The steps read are every
// step labeled with the epic, whatever its task label, so the step of a task integrator, a build, an evidence judge, a
// planner turn or a conversation's start for the epic counts, and the evidence runs read are every run of the epic,
// current or not, that something works on (store.Underway). A run that nothing works on, a brief held by a gatherer
// that has ended with no capture in flight for it, or one that waits from before the epic's last failed gatherer start
// while no gatherer runs (store.UnservedRun), is not under way, so it leaves the epic idle and the stall's cause names
// it. A judging run with no judge step whose end is not stored is under way only while held reports a judge of it under
// way in this process, as a judge's start, which stores no step until it has started, is (see Runner.judgeHeld). It has
// no pending planner action and no open question, and it has no pending trigger while a plan run is running. A step at
// stage limited has not ended, so it is running; a step that ended keeps its stage, so the stage is not read. An epic
// whose open tasks all wait on their own task parks is not idle (see awaitingTaskParks).
func stallIdle(flow store.EpicFlow, amending bool, held func(store.UnservedRun) bool) bool {
	epic := flow.Epic
	if !mayStall(epic) || amending || flow.Waiting {
		return false
	}
	if flow.Actions != 0 || epic.OpenQuestions != 0 || slices.ContainsFunc(epic.Turns, turnIsRunning) {
		return false
	}
	if workUnderway(flow, held) {
		return false
	}
	if epic.Parked != "" {
		return flow.Pending == 0
	}
	if awaitingTaskParks(epic) {
		return false
	}
	return flow.Pending == 0 || !hasRunningPlan(flow.Runs)
}

// workUnderway reports whether the epic whose rows are flow has a step, node check or evidence run under way, as
// stallIdle reads them: a step or evidence run the store holds under way (store.Underway), a run the store finds nothing
// working on that held finds held all the same, or a step, check or evidence run of the rows its decisions read that is
// running.
func workUnderway(flow store.EpicFlow, held func(store.UnservedRun) bool) bool {
	if len(flow.Underway.Steps) != 0 || len(flow.Underway.Evidence) != 0 ||
		slices.ContainsFunc(flow.Underway.Unserved, held) {
		return true
	}
	served := func(run store.EvidenceRun) bool { return evidenceServed(flow, run, held) }
	return slices.ContainsFunc(flow.Steps, stepRunning) || slices.ContainsFunc(flow.Checks, checkRunning) ||
		slices.ContainsFunc(flow.Evidence, served)
}

// awaitingTaskParks reports whether epic, which holds no park in its slot, has open tasks and each of them is held
// parked on its own task park (taskParked), so the epic waits on the planner's answer to those parks. An epic with no
// open task is not waiting on one.
func awaitingTaskParks(epic store.ChangeRow) bool {
	open := false
	for _, task := range epic.Tasks {
		if task.Status != taskOpen {
			continue
		}
		if !taskParked(task) {
			return false
		}
		open = true
	}
	return open
}

// taskParked reports whether task is held parked on its own task park: its build is held parked, and the task holds a
// park. A task whose build is held by the epic's park, or by nothing, is not.
func taskParked(task store.ChangeTask) bool {
	return task.Build.Held == build.HeldParked && task.Park.Parked()
}

// mayStall reports whether epic can be idle at all: its phase is live, it is not paused, and it is not parked or holds
// a planner park. A planner park whose trigger the planner has claimed, and whose turn took an action that did not end
// it, wakes nothing more, so such an epic is read for a stall too. A pass reads an epic for a stall only when mayStall
// holds, so no epic in a phase that ends or stops, and none whose park waits on a question, is read for one.
func mayStall(epic store.ChangeRow) bool {
	return store.LivePhase(epic.Phase) && !epic.Paused && (epic.Parked == "" || !epic.ParkClass.HeldFromPlanner())
}

// stepRunning reports whether step has not ended.
func stepRunning(step store.StepRow) bool {
	return step.End == ""
}

// checkRunning reports whether check is running, which a done gate's check is too.
func checkRunning(check store.NodeCheck) bool {
	return check.State == store.NodeRunning
}

// evidenceRunning reports whether run has not ended.
func evidenceRunning(run store.EvidenceRun) bool {
	return run.State != evidenceEnded
}

// evidenceServed reports whether run, an evidence run of the epic whose rows are flow, is under way: it has not ended,
// and it is not among the runs that nothing works on (store.Underway.Unserved), unless held finds it held all the same.
func evidenceServed(flow store.EpicFlow, run store.EvidenceRun, held func(store.UnservedRun) bool) bool {
	return evidenceRunning(run) && !slices.ContainsFunc(flow.Underway.Unserved, func(idle store.UnservedRun) bool {
		return idle.ID == run.ID && !held(idle)
	})
}

// turnIsRunning reports whether turn has not ended.
func turnIsRunning(turn store.EpicTurn) bool {
	return turn.State == turnRunning
}

// hasRunningPlan reports whether runs holds a plan run that is running.
func hasRunningPlan(runs []store.NodeRun) bool {
	return slices.ContainsFunc(runs, func(run store.NodeRun) bool {
		return (run.Kind == kindPlan || run.Kind == store.EngineerRun) && run.State == store.NodeRunning
	})
}

// stallCause returns the cause of a stall of the epic whose rows are flow: a line with its phase, its running node runs
// and why, when why is not empty, then a line for each evidence run that nothing works on (unservedLines), then one
// line for each open task that says why it is idle (idleTask). An epic with no open task says so. A task's last step is
// read from the store, and a read that fails is returned.
func (r *Runner) stallCause(ctx context.Context, flow store.EpicFlow, why string) (string, error) {
	runs := make([]string, 0, len(flow.Runs))
	for _, run := range flow.Runs {
		if run.State == store.NodeRunning {
			runs = append(runs, run.Path)
		}
	}
	var cause strings.Builder
	fmt.Fprintf(&cause, "no progress since the last pass; phase %s; running node runs: %s", flow.Epic.Phase,
		listOrNone(runs))
	if why != "" {
		cause.WriteString("; " + why)
	}
	if flow.Epic.Parked != "" {
		fmt.Fprintf(&cause, "\nthe epic holds its %s park, which no pending trigger wakes: the turn that answered it "+
			"took an action that did not end it; the park: %s", flow.Epic.ParkClass, firstLine(flow.Epic.Parked))
	}
	if !hasRunningPlan(flow.Runs) {
		start, err := r.planStartText(ctx, flow)
		if err != nil {
			return "", err
		}
		cause.WriteString("\n" + start)
	}
	for _, line := range unservedLines(flow.Underway.Unserved) {
		cause.WriteString("\n" + line)
	}
	var tasks []string
	for _, task := range flow.Epic.Tasks {
		if task.Status != taskOpen {
			continue
		}
		line, err := r.idleTask(ctx, flow, task)
		if err != nil {
			return "", err
		}
		tasks = append(tasks, line)
	}
	if len(tasks) == 0 {
		cause.WriteString("\nopen tasks: none")
		return cause.String(), nil
	}
	cause.WriteString("\nopen tasks, each with why it is idle:")
	for _, line := range tasks {
		cause.WriteString("\n- " + line)
	}
	return cause.String(), nil
}

// unservedLines returns the lines of a stall cause that name the evidence runs nothing works on: the gathering runs an
// ended gatherer holds (heldLines), then the runs that wait for a gatherer that failed to start (waitingLines). None
// gives no lines. A judging run gives none: the stall check takes it up, or counts it as its judge's, before it judges
// the epic stalled (see Runner.takeUpJudging).
func unservedLines(runs []store.UnservedRun) []string {
	var held, waiting []store.UnservedRun
	for _, run := range runs {
		if run.Judging {
			continue
		}
		if run.Waiting {
			waiting = append(waiting, run)
			continue
		}
		held = append(held, run)
	}
	return append(heldLines(held), waitingLines(waiting)...)
}

// waitingLines returns the lines of a stall cause that name the runs that wait for a gatherer: a heading, then one line
// for each run with its item, phase and commit, and when the epic's last gatherer start failed and why, cut to its first
// line. None gives no lines.
func waitingLines(runs []store.UnservedRun) []string {
	if len(runs) == 0 {
		return nil
	}
	lines := []string{
		"evidence runs that wait for a gatherer: the last start of a gatherer for the epic failed after " +
			"each was filed, no gatherer has started since, and the gatherers try the start again:",
	}
	for _, run := range runs {
		lines = append(lines, fmt.Sprintf("- %s (%s, %s, at %s): the start failed at %s: %s",
			run.ID, run.Item, run.Phase, run.Revision, run.StartFailed.UTC().Format(time.RFC3339),
			startFailureLine(run.StartFailure)))
	}
	return lines
}

// heldLines returns the lines of a stall cause that name the gathering runs nothing works on: a heading, then one line
// for each run with its item, phase and commit, the gatherer that held it and how that gatherer ended, cut to its first
// line. None gives no lines.
func heldLines(runs []store.UnservedRun) []string {
	if len(runs) == 0 {
		return nil
	}
	lines := []string{"evidence runs nothing works on: each is held by a gatherer that has ended, and no capture is " +
		"running for it or waiting to be settled, so no judge starts for it:"}
	for _, run := range runs {
		end := "no gatherer is recorded under that step"
		switch {
		case run.Recorded && run.GathererEnd != "":
			end = "it ended " + firstLine(run.GathererEnd)
		case run.Recorded:
			end = "it ended with no reason recorded"
		}
		lines = append(lines, fmt.Sprintf("- %s (%s, %s, at %s): held by gatherer %s; %s",
			run.ID, run.Item, run.Phase, run.Revision, run.Gatherer, end))
	}
	return lines
}

// planStartText says, for the epic whose rows are flow and which has no running plan run, what starts one: a plan run
// starts only when the walk of the workflow reaches a plan node, so the line names where the walk waits, each node run
// of no task that is running, parked or ended failed, then the actions the engine carries out that move it, read from
// the store as a retry's refusal names them (store.Store.RetryableRuns): the runs retry_node reruns by path, and the
// parked loops retry_epic grants a round. A run neither moves is named for where the walk waits, with no action. With no
// such run, every node run has ended without failing, and the walk is at the workflow's end.
func (r *Runner) planStartText(ctx context.Context, flow store.EpicFlow) (string, error) {
	var waits []string
	for _, run := range flow.Runs {
		failed := run.State == store.NodeEnded && run.Outcome == outcomeFailed
		if run.Task != 0 || (run.State == store.NodeEnded && !failed) {
			continue
		}
		state := run.State
		if failed {
			state = "ended failed"
		}
		waits = append(waits, fmt.Sprintf("%s (%s, %s)", run.Path, run.Kind, state))
	}
	if len(waits) == 0 {
		return "no plan run is running, and none starts: every node run has ended without failing, so the walk is at " +
			"the workflow's end", nil
	}
	rerun, loops, err := r.store.RetryableRuns(ctx, flow.Epic.ID)
	if err != nil {
		return "", fmt.Errorf("read the retryable runs of epic %s: %w", flow.Epic.ID, err)
	}
	var moves []string
	if len(rerun) != 0 {
		moves = append(moves, "retry_node of one of these paths reruns it: "+strings.Join(rerun, ", "))
	}
	if len(loops) != 0 {
		moves = append(moves, "retry_epic grants one more round to the parked loop "+strings.Join(loops, ", "))
	}
	if len(moves) == 0 {
		moves = append(moves, "no run there is one a retry reruns, so no retry moves the walk")
	}
	return "no plan run is running, and one starts only when the walk reaches a plan node; the walk waits at: " +
		strings.Join(waits, ", ") + "; " + strings.Join(moves, "; "), nil
}

// idleTask returns the line of a stall cause for task, an open task of the epic whose rows are flow: T<seq> with its
// title, its build stage and rung, its hold and what the hold waits on (holdText), and its last end (lastEnd).
func (r *Runner) idleTask(ctx context.Context, flow store.EpicFlow, task store.ChangeTask) (string, error) {
	stage := task.Build.Stage
	if stage == "" {
		stage = "unstarted"
	}
	end, err := r.lastEnd(ctx, flow, task)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("T%d %q: stage %s on rung %d; %s; last end: %s", task.Seq, task.Title, stage,
		store.RungOf(task.Build), holdText(flow.Epic, task), end), nil
}

// holdText says what holds task's build in epic: no hold, a wait for the tasks its build waits on, each with its status
// and stage and the batch that claimed it, the question it asked with that question's state, a park for the owner, the
// owner's stop, or a park the task holds, named with its class and the first line of its reason.
func holdText(epic store.ChangeRow, task store.ChangeTask) string {
	held := task.Build
	switch held.Held {
	case "":
		return "no hold"
	case build.HeldWaiting:
		peers := make([]string, 0)
		for _, seq := range build.AfterSeqs(held.After) {
			peers = append(peers, peerText(epic, seq))
		}
		return "held waiting for " + listOrNone(peers) + " to be integrated"
	case build.HeldAsked:
		state := "not found"
		for _, question := range epic.Questions {
			if question.Seq == held.Question {
				state = question.State
			}
		}
		return fmt.Sprintf("held asked: waits on the answer to Q%d, which is %s", held.Question, state)
	case build.HeldParked:
		if task.Park.Parked() {
			return fmt.Sprintf(
				"held parked: its build parked the task, whose %s park the planner answers; the park: %s",
				task.Park.Class, firstLine(task.Park.Reason),
			)
		}
		if epic.Parked != "" && !epic.ParkClass.HeldFromPlanner() {
			return "held parked: its build parked the epic, whose " + string(
				epic.ParkClass,
			) + " park the planner answers"
		}
		return "held parked: its build parked and waits for the park's answer"
	case build.HeldStopped:
		return "held stopped: the owner stopped its build"
	}
	return "held " + held.Held
}

// peerText names task seq of epic for a hold that waits on it: T<seq> with its status, its build stage and the batch
// that claimed it, or that the epic has no such task.
func peerText(epic store.ChangeRow, seq int64) string {
	for _, peer := range epic.Tasks {
		if peer.Seq != seq {
			continue
		}
		stage := peer.Build.Stage
		if stage == "" {
			stage = "unstarted"
		}
		batch := peer.Batch
		if batch == "" {
			batch = "no batch"
		}
		return fmt.Sprintf("T%d (%s, stage %s, %s)", seq, peer.Status, stage, batch)
	}
	return fmt.Sprintf("T%d (no such task)", seq)
}

// lastEnd says how task's build last ended: the end of its build's step as the store holds it, with its reason and
// when it ended, or that the step has not ended, and otherwise the latest node run of the task that ended, with its
// outcome. The build's failure follows, cut to its first line, when it has one. A task with none of these has not ended
// anything. A step the store does not hold reads as that.
func (r *Runner) lastEnd(ctx context.Context, flow store.EpicFlow, task store.ChangeTask) (string, error) {
	var end string
	if id := task.Build.Step; id != "" {
		step, err := r.store.Step(ctx, id)
		switch {
		case errors.Is(err, store.ErrNoStep):
			end = "step " + id + " is not stored"
		case err != nil:
			return "", fmt.Errorf("read step %s of task T%d: %w", id, task.Seq, err)
		case step.End == "":
			end = "step " + id + " has not ended"
		default:
			end = fmt.Sprintf("step %s ended %s at %s", id, step.End, step.Ended.UTC().Format(time.RFC3339))
			if step.Reason != "" {
				end += " (" + firstLine(step.Reason) + ")"
			}
		}
	}
	if end == "" {
		var latest store.NodeRun
		for _, run := range flow.Runs {
			if run.Task == task.Seq && run.State == store.NodeEnded && run.Ended.After(latest.Ended) {
				latest = run
			}
		}
		if latest.Path != "" {
			end = fmt.Sprintf("node run %s ended %s at %s", latest.Path, latest.Outcome,
				latest.Ended.UTC().Format(time.RFC3339))
		}
	}
	if end == "" {
		end = "none"
	}
	if task.Build.Failure != "" {
		end += "; last failure: " + firstLine(task.Build.Failure)
	}
	return end, nil
}

// firstLine returns the first line of text, cut to failureLineMax bytes at a rune start.
func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	if len(line) <= failureLineMax {
		return line
	}
	cut := failureLineMax
	for cut > 0 && !utf8.RuneStart(line[cut]) {
		cut--
	}
	return line[:cut] + "…"
}

// failureLineMax is the most bytes of a reason or failure line a stall cause holds for one task, so each task's line
// stays one readable line. The cause reaches the planner whole, as the park trigger's cause.
const failureLineMax = 120

// listOrNone joins items with commas, or returns none when there are no items.
func listOrNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}
