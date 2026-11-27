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

// The phases an epic ends in, or stops in, besides the closed phases and the held one. An epic in one of them is not
// live, so no stall is found for it.
const (
	phaseMetAtBase = "met_at_base"
	phaseDone      = "done"
	phaseReleased  = "released"
)

// turnRunning is the state of a planner turn that has not ended. A turn runs its planner step, which the epic's steps
// do not list.
const turnRunning = "running"

// evidenceEnded is the state of an evidence run that has ended. Its other states, capturing and judging, are running.
const evidenceEnded = "ended"

// stallable is an epic a pass may find stalled: one it started nothing for and that may stall. decided holds the rows
// the pass's walk of the epic last decided on, and is nil when the pass made no decision for it, as for an epic at rest.
type stallable struct {
	epic    string
	decided *store.EpicFlow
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
// pass did not walk is judged on the flow read now alone. An idle epic is judged as follows. An epic with no running
// plan run is parked at once with a stall park, a planner park (see parkStall). Otherwise, when its latest stall has
// the mark the epic has now, so no task, node run or action came since that stall, it is parked with a stall park too,
// whose reason says that nothing changed since that stall: the planner settles it, with the fact in front of it. Any
// other idle epic gets its stall: a pending stall trigger whose cause says what each open task waits on (stallCause),
// so the next pass gives the plan run its turn. amending reports whether one of the epic's amendments is checking or
// capturing.
func (r *Runner) stallCheck(ctx context.Context, candidate stallable, amending bool) error {
	if candidate.decided != nil && !stallIdle(*candidate.decided, amending) {
		return nil
	}
	epic := candidate.epic
	flow, err := r.store.EpicFlow(ctx, epic)
	if err != nil {
		return fmt.Errorf("read epic %s: %w", epic, err)
	}
	if !stallIdle(flow, amending) {
		return nil
	}
	return r.stallOf(ctx, flow)
}

// stallOf judges the idle epic whose rows are flow, as stallCheck gives.
func (r *Runner) stallOf(ctx context.Context, flow store.EpicFlow) error {
	epic := flow.Epic.ID
	mark, err := r.store.StallMark(ctx, epic)
	if err != nil {
		return fmt.Errorf("read stall mark of epic %s: %w", epic, err)
	}
	if !hasRunningPlan(flow.Runs) && flow.Epic.Parked == "" {
		return r.parkStall(ctx, epic, flow, mark, "no plan run was running")
	}
	latest, stalled, err := r.store.LatestStall(ctx, epic)
	if err != nil {
		return fmt.Errorf("read latest stall of epic %s: %w", epic, err)
	}
	if stalled && latest.Mark == mark && latest.Parked && flow.Epic.Parked != "" {
		// The epic holds the planner park the last stall left, and nothing came since it: no task, node run or planner
		// action. The planner was told nothing changed and took no action on it, so waking it again would change
		// nothing either.
		return nil
	}
	if stalled && latest.Mark == mark {
		return r.parkStall(ctx, epic, flow, mark, fmt.Sprintf(
			"the last stall, %d at %s, changed nothing: no task, node run or planner action came since it",
			latest.Seq, latest.At.UTC().Format(time.RFC3339)))
	}
	cause, err := r.stallCause(ctx, flow, "")
	if err != nil {
		return err
	}
	if err = r.store.WakeStall(ctx, epic, cause, mark, r.now()); err != nil {
		return fmt.Errorf("wake epic %s with a stall: %w", epic, err)
	}
	return nil
}

// parkStall parks epic with a stall park whose reason is the stall cause of flow with why, the reason the epic is
// parked. A stall park is a planner park, so the reason is the cause of the trigger that wakes the planner.
func (r *Runner) parkStall(
	ctx context.Context, epic string, flow store.EpicFlow, mark store.StallMark, why string,
) error {
	reason, err := r.stallCause(ctx, flow, why)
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
// (amending) is under way. The steps read are every step labeled with the epic, whatever its task label, so the step
// of a task integrator, a build, an evidence judge, a planner turn or a conversation's start for the epic counts, and
// the evidence runs read are every run of the epic, current or not (store.Underway). It has no pending planner action
// and no open question, and it has no pending trigger while a plan run is running. A step at stage limited has not
// ended, so it is running; a step that ended keeps its stage, so the stage is not read.
func stallIdle(flow store.EpicFlow, amending bool) bool {
	epic := flow.Epic
	if !mayStall(epic) || amending {
		return false
	}
	if flow.Actions != 0 || epic.OpenQuestions != 0 || slices.ContainsFunc(epic.Turns, turnIsRunning) {
		return false
	}
	if len(flow.Underway.Steps) != 0 || len(flow.Underway.Evidence) != 0 {
		return false
	}
	if slices.ContainsFunc(flow.Steps, stepRunning) || slices.ContainsFunc(flow.Checks, checkRunning) ||
		slices.ContainsFunc(flow.Evidence, evidenceRunning) {
		return false
	}
	if epic.Parked != "" {
		return flow.Pending == 0
	}
	return flow.Pending == 0 || !hasRunningPlan(flow.Runs)
}

// mayStall reports whether epic can be idle at all: its phase is live, it is not paused, and it is not parked or holds
// a planner park. A planner park whose trigger the planner has claimed, and whose turn took an action that did not end
// it, wakes nothing more, so such an epic is read for a stall too. A pass reads an epic for a stall only when mayStall
// holds, so no epic in a phase that ends or stops, and none whose park waits on a question, is read for one.
func mayStall(epic store.EpicRow) bool {
	return livePhase(epic.Phase) && !epic.Paused && (epic.Parked == "" || !epic.ParkClass.OpensQuestion())
}

// livePhase reports whether an epic in phase is live: it is neither closed, held, nor one of the phases it ends in or
// stops in.
func livePhase(phase string) bool {
	if store.IsClosedPhase(phase) || phase == store.PhaseHeld {
		return false
	}
	switch phase {
	case phaseMetAtBase, phaseEndedWithGaps, phaseDone, phaseReleased, store.PhaseStopped:
		return false
	}
	return true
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

// turnIsRunning reports whether turn has not ended.
func turnIsRunning(turn store.EpicTurn) bool {
	return turn.State == turnRunning
}

// hasRunningPlan reports whether runs holds a plan run that is running.
func hasRunningPlan(runs []store.NodeRun) bool {
	return slices.ContainsFunc(runs, func(run store.NodeRun) bool {
		return run.Kind == kindPlan && run.State == store.NodeRunning
	})
}

// stallCause returns the cause of a stall of the epic whose rows are flow: a line with its phase, its running node runs
// and why, when why is not empty, then one line for each open task that says why it is idle (idleTask). An epic with no
// open task says so. A task's last step is read from the store, and a read that fails is returned.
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
		cause.WriteString("\n" + planStartText(flow))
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

// planStartText says, for the epic whose rows are flow and which has no running plan run, what starts one: a plan run
// starts only when the walk of the workflow reaches a plan node, so the line names where the walk waits, each node run
// of no task that is running, parked or ended failed, and the actions that move it on. An action that starts no run,
// such as a send_back of a task no plan run builds, leaves the epic where it is, and it stalls again. With no such run,
// every node run has ended without failing, and the walk is at the workflow's end.
func planStartText(flow store.EpicFlow) string {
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
			"the workflow's end"
	}
	return "no plan run is running, and one starts only when the walk reaches a plan node; the walk waits at: " +
		strings.Join(waits, ", ") + ". retry_node of a failed or parked run there reruns it so the walk goes on, and " +
		"retry_epic grants a parked loop one more round; an action that starts no run leaves the walk where it is"
}

// idleTask returns the line of a stall cause for task, an open task of the epic whose rows are flow: T<seq> with its
// title, its build stage and rung, its hold and what the hold waits on (holdText), its last end (lastEnd), and, when it
// is on the change-of-approach rung with no change of approach standing, that it awaits the planner's change_approach
// or split.
func (r *Runner) idleTask(ctx context.Context, flow store.EpicFlow, task store.EpicTask) (string, error) {
	stage := task.Build.Stage
	if stage == "" {
		stage = "unstarted"
	}
	end, err := r.lastEnd(ctx, flow, task)
	if err != nil {
		return "", err
	}
	line := fmt.Sprintf("T%d %q: stage %s on rung %d; %s; last end: %s", task.Seq, task.Title, stage,
		store.RungOf(task.Build), holdText(flow.Epic, task), end)
	if store.RungOf(task.Build) == store.ApproachRung && !store.ApproachStands(task.Versions) {
		line += fmt.Sprintf("; awaits its change of approach: change_approach or split answers T%d-approach",
			task.Seq)
	}
	return line, nil
}

// holdText says what holds task's build in epic: no hold, a wait for the tasks its build waits on, each with its status
// and stage and the batch that claimed it, the question it asked with that question's state, a park for the owner, or
// the owner's stop.
func holdText(epic store.EpicRow, task store.EpicTask) string {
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
		if epic.Parked != "" && !epic.ParkClass.OpensQuestion() {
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
func peerText(epic store.EpicRow, seq int64) string {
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
func (r *Runner) lastEnd(ctx context.Context, flow store.EpicFlow, task store.EpicTask) (string, error) {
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
