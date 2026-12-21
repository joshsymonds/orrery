package build

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/taskspec"
)

// exceptionalRole is the role text of an exceptional-run ruling step: the read-only step that rules on one long run of
// a task, and whose choice the engine carries out.
//
//go:embed exceptional.md
var exceptionalRole string

// exceptionalPoll is how long a ruling waits between reads of its step while the step runs.
const exceptionalPoll = 5 * time.Second

// exceptionalMaxCheckSeconds is the longest delay a let_run can name: the whole seconds a time.Duration holds.
const exceptionalMaxCheckSeconds = math.MaxInt64 / int64(time.Second)

// exceptionalRuling is a ruling on a grant's run that is under way. done closes once the ruling is carried out, and err
// is what carrying it out returned.
type exceptionalRuling struct {
	done chan struct{}
	err  error
}

// exceptionalReturn is a ruling step's return as the step gives it: the choice and the arguments of the choice it
// names.
type exceptionalReturn struct {
	Choice           enginehost.ExceptionalChoice `json:"choice"`
	Reason           string                       `json:"reason"`
	NextCheckSeconds int64                        `json:"nextCheckSeconds"`
	Host             string                       `json:"host"`
}

// Exceptional rules on run, a granted run that has passed one of its exceptional points. It starts one read-only step
// under exceptional (falling back to orchestrator, then planner) in the epic's repository at its
// stored base, waits for the step to end, and carries out the choice the step returns. The schema offers only the
// choices run offers, with stop offered only for a run of a task. A let_run, rerun or move is carried out through the
// run control. A stop ends the run as stopped through the run control, and once the stopped run's end is recorded, or
// the granted run has ended on its own, it ends the run's task's try, handing the task to the planner with the reason
// and the run's output (sendBack). Each
// ruling is recorded as an epic decision (rulingID) naming the run, the choice and the reason. A step that
// ends with no choice is recorded the same way, as no choice with why, and nothing is stopped. A call for a grant whose
// ruling is under way waits for that ruling and returns its error, so one step rules on the run.
func (r *Runner) Exceptional(ctx context.Context, run enginehost.ExceptionalRun) error {
	if r.runs == nil {
		return errors.New("no run control is configured, so no ruling on an exceptional run can be carried out")
	}
	grant := run.Run.Grant
	ruling, claimed := r.claimRuling(grant)
	if !claimed {
		select {
		case <-ruling.done:
			return ruling.err
		case <-ctx.Done():
			return fmt.Errorf("wait for the ruling on run %s: %w", grant, ctx.Err())
		}
	}
	ruling.err = r.rule(ctx, run)
	r.releaseRuling(grant)
	close(ruling.done)
	return ruling.err
}

// claimRuling returns the ruling on grant and whether the caller claims it. The first call for a grant claims it and
// starts its step; a call while that ruling is under way gets the same ruling and does not claim it.
func (r *Runner) claimRuling(grant string) (*exceptionalRuling, bool) {
	r.rulingMu.Lock()
	defer r.rulingMu.Unlock()
	if ruling, under := r.rulings[grant]; under {
		return ruling, false
	}
	ruling := &exceptionalRuling{done: make(chan struct{})}
	r.rulings[grant] = ruling
	return ruling, true
}

// releaseRuling forgets the ruling on grant, once it is carried out, so a later call for the grant starts a new one.
func (r *Runner) releaseRuling(grant string) {
	r.rulingMu.Lock()
	defer r.rulingMu.Unlock()
	delete(r.rulings, grant)
}

// rule starts the ruling step on run, waits for it to end, and carries out the choice its return makes, or records that
// it made none. It returns an error when the step cannot start or its end cannot be read, or when the choice or its
// record cannot be written.
func (r *Runner) rule(ctx context.Context, run enginehost.ExceptionalRun) error {
	epic, task, err := r.rulingEpic(ctx, run)
	if err != nil {
		return err
	}
	if task != nil {
		run.OfferFleet(ctx, r.fleet, r.now())
	}
	offered, err := offeredChoices(run, task != nil)
	if err != nil {
		return err
	}
	id, err := r.startRuling(ctx, epic, task, run, offered)
	if err != nil {
		return err
	}
	row, err := r.awaitStep(ctx, id)
	if err != nil {
		return err
	}
	ret, why := rulingOfStep(row)
	// The step ran for as long as it took, so the epic and the run's task are read as they stand now.
	epic, task, err = r.rulingEpic(ctx, run)
	if err != nil {
		return err
	}
	decision := store.TaskDecision{ID: rulingID(epic, run)}
	if why != "" {
		decision.Text = noChoiceText(run, why)
		return r.recordRuling(ctx, epic.ID, decision)
	}
	if refused := exceptionalRefusals(ret, run, offered, r.hosts); len(refused) != 0 {
		return fmt.Errorf("run ruling refused: %s", strings.Join(refused, "; "))
	}
	if ret.Choice == enginehost.ExceptionalHandoff {
		return r.handFleet(ctx, epic, run, id, ret, decision)
	}
	decision.Text = rulingText(run, ret)
	asked := r.now()
	if err = r.carryRuling(run.Run.Grant, ret); err != nil {
		return fmt.Errorf("carry out the ruling on run %s: %w", run.Run.Grant, err)
	}
	r.recordRunRuling(ctx, epic.ID, run, ret)
	if ret.Choice == enginehost.ExceptionalStop {
		return r.sendBack(ctx, epic, task, decision, run.Run.Grant, ret.Reason, asked)
	}
	return r.recordRuling(ctx, epic.ID, decision)
}

// handFleet keeps the step identity in the decision as well as the incident,
// so redelivery of a completed ruling cannot move its look forward.
func (r *Runner) handFleet(
	ctx context.Context,
	epic store.ChangeRow,
	run enginehost.ExceptionalRun,
	step string,
	ret exceptionalReturn,
	decision store.TaskDecision,
) error {
	prefix := fmt.Sprintf("Fleet handoff by step %q on grant %q: ", step, run.Run.Grant)
	for _, prior := range epic.Decisions {
		if strings.HasPrefix(prior.Text, prefix) {
			return nil
		}
	}
	at := r.now()
	record := store.RunRuling{
		Grant:  run.Run.Grant,
		Epic:   epic.ID,
		Task:   run.Run.Task,
		At:     at,
		Who:    "task ruling",
		Woke:   wokenText(run.Run, run.Woken),
		Choice: string(ret.Choice),
		Reason: ret.Reason,
	}
	var err error
	if !r.runs.Running(record.Grant) {
		record.Reason = "completion race: run ended before handoff; " + record.Reason
	} else {
		record.NextLook = at.Add(time.Duration(ret.NextCheckSeconds) * time.Second)
		record, err = run.DeliverFleet(ctx, r.fleet, r.runs, step, record)
	}
	decision.Text = prefix + record.Reason
	if !record.NextLook.IsZero() {
		if err == nil {
			decision.Text += "; " + choiceText(ret)
		}
		decision.Text += "; next look " + record.NextLook.UTC().Format(time.RFC3339)
	}
	_, writeErr := r.store.AddRunRuling(ctx, record)
	return errors.Join(err, writeErr, r.recordRuling(ctx, epic.ID, decision))
}

// rulingEpic returns the epic run is for as the store holds it, and the task of that epic run is for, nil when it is
// for none. A run that belongs to no epic has no step to rule with, and a run whose task the epic does not hold is an
// error.
func (r *Runner) rulingEpic(
	ctx context.Context, run enginehost.ExceptionalRun,
) (store.ChangeRow, *store.ChangeTask, error) {
	if run.Run.Epic == "" {
		return store.ChangeRow{}, nil, fmt.Errorf("run %s belongs to no epic, so no step rules on it", run.Run.Grant)
	}
	epic, err := r.store.Epic(ctx, run.Run.Epic)
	if err != nil {
		return store.ChangeRow{}, nil, fmt.Errorf("read epic %s: %w", run.Run.Epic, err)
	}
	if run.Run.Task == "" {
		return epic, nil, nil
	}
	for i := range epic.Tasks {
		if taskLabel(epic.Tasks[i].Seq) == run.Run.Task {
			return epic, &epic.Tasks[i], nil
		}
	}
	return store.ChangeRow{}, nil, fmt.Errorf(
		"run %s is for task %s, which epic %s does not hold", run.Run.Grant, run.Run.Task, run.Run.Epic,
	)
}

// offeredChoices returns the choices a ruling on run may make, in the order run gives them. A stop is offered only
// when the run is for a task, since only a task's try can end with it. An unknown choice is an
// error, and so is a run that offers none, since its ruling would have no choice to return.
func offeredChoices(run enginehost.ExceptionalRun, hasTask bool) ([]enginehost.ExceptionalChoice, error) {
	var offered []enginehost.ExceptionalChoice
	for _, choice := range run.Choices {
		switch choice {
		case enginehost.ExceptionalHandoff:
			if !hasTask || run.Process == nil {
				continue
			}
		case enginehost.ExceptionalStop:
			if !hasTask {
				continue
			}
		case enginehost.ExceptionalLetRun, enginehost.ExceptionalRerun, enginehost.ExceptionalMove:
		default:
			return nil, fmt.Errorf("choice %q of run %s is not an exceptional choice", choice, run.Run.Grant)
		}
		if !slices.Contains(offered, choice) {
			offered = append(offered, choice)
		}
	}
	if len(offered) == 0 {
		return nil, fmt.Errorf("run %s offers no choice, so no ruling is asked for it", run.Run.Grant)
	}
	return offered, nil
}

// startRuling starts the read-only ruling step at the epic's stored base and returns its id. Its schema offers only
// the choices in offered.
func (r *Runner) startRuling(
	ctx context.Context, epic store.ChangeRow, task *store.ChangeTask, run enginehost.ExceptionalRun,
	offered []enginehost.ExceptionalChoice,
) (string, error) {
	role, err := roles.GetOr(r.getenv, roleExceptional, roleOrchestrator, rolePlanner)
	if err != nil {
		return "", fmt.Errorf("ruling agent of run %s: %w", run.Run.Grant, err)
	}
	schema, err := exceptionalSchema(offered)
	if err != nil {
		return "", err
	}
	prompt, err := exceptionalPrompt(epic, task, run, offered, r.now())
	if err != nil {
		return "", fmt.Errorf("prompt of the ruling on run %s: %w", run.Run.Grant, err)
	}
	id, err := r.steps.Start(ctx, enginehost.StepStart{
		Agent:       role.Name,
		ReadOnly:    true,
		Workspace:   epic.Repository,
		Revision:    epic.StoredBase,
		Prompt:      prompt,
		Schema:      schema,
		ReturnCheck: exceptionalCheck(run, offered, r.hosts),
		DoneValue:   statusDone,
		Unjudged:    true,
		Epic:        epic.ID,
		Task:        run.Run.Task,
		Purpose:     fmt.Sprintf("Rule on the exceptional run %s.", run.Run.Grant),
		Role:        "exceptional-ruling",
		Guidance: &enginehost.GuidanceSources{
			Repositories: []enginehost.GuidanceSource{
				{Host: epic.Host, Repository: epic.Repository, Grant: run.Run.Grant},
			},
		},
	})
	if err != nil {
		return "", fmt.Errorf("start the ruling on run %s: %w", run.Run.Grant, err)
	}
	return id, nil
}

// awaitStep returns the row of step id once it ends. While the step runs, each read of it is followed by a wait of
// exceptionalPoll through the Runner's afterFunc. It fails when ctx ends first, or when the step has no row.
func (r *Runner) awaitStep(ctx context.Context, id string) (store.StepRow, error) {
	for {
		row, err := r.steps.Status(ctx, id)
		if err != nil {
			return store.StepRow{}, fmt.Errorf("read ruling step %s: %w", id, err)
		}
		if row.End != "" {
			return row, nil
		}
		woke := make(chan struct{})
		r.afterFunc(exceptionalPoll, func() { close(woke) })
		select {
		case <-ctx.Done():
			return store.StepRow{}, fmt.Errorf("wait for ruling step %s: %w", id, ctx.Err())
		case <-woke:
		}
	}
}

// exceptionalCheck returns the return check of a ruling on run that offers offered, which refuses a return that is not
// a ruling the run offers (exceptionalRefusals).
func exceptionalCheck(
	run enginehost.ExceptionalRun, offered []enginehost.ExceptionalChoice, hosts hostexec.Hosts,
) func(context.Context, json.RawMessage) []string {
	return func(_ context.Context, value json.RawMessage) []string {
		ret, err := decodeExceptionalReturn(value, "")
		if err != nil {
			return []string{err.Error()}
		}
		return exceptionalRefusals(ret, run, offered, hosts)
	}
}

// exceptionalRefusals returns the reasons ret is not a ruling on run that offers offered: a send_back, which is no
// longer a choice, a choice that is not offered, a reason that is empty, a let_run that names no delay above zero, or a
// move that names no host, names the run's own host, or names a host the Runner does not resolve. It returns nil when
// ret is a ruling the run offers.
func exceptionalRefusals(
	ret exceptionalReturn, run enginehost.ExceptionalRun, offered []enginehost.ExceptionalChoice, hosts hostexec.Hosts,
) []string {
	if ret.Choice == retiredSendBack {
		return []string{"send_back is no longer a choice: stop ends the run now and hands the task to the planner"}
	}
	if !slices.Contains(offered, ret.Choice) {
		return []string{fmt.Sprintf("choice %q is not one the run offers", ret.Choice)}
	}
	var refusals []string
	if strings.TrimSpace(ret.Reason) == "" {
		refusals = append(refusals, "reason is empty")
	}
	switch ret.Choice {
	case enginehost.ExceptionalRecovery:
		return []string{"fleet_recovery is for a taskless run"}
	case enginehost.ExceptionalLetRun, enginehost.ExceptionalHandoff:
		if ret.NextCheckSeconds <= 0 || ret.NextCheckSeconds > exceptionalMaxCheckSeconds {
			refusals = append(refusals, fmt.Sprintf(
				"%s names nextCheckSeconds %d, which is not above zero and at most %d", ret.Choice,
				ret.NextCheckSeconds, exceptionalMaxCheckSeconds,
			))
		}
	case enginehost.ExceptionalMove:
		refusals = append(refusals, moveRefusals(ret.Host, run.Host, hosts)...)
	case enginehost.ExceptionalRerun, enginehost.ExceptionalStop:
		// None names an argument, so a reason is all any needs.
	}
	return refusals
}

// retiredSendBack is the choice send_back, which a ruling may no longer return: a stop ends the run and hands its task
// to the planner in its place. Its return is refused (exceptionalRefusals).
const retiredSendBack = "send_back"

// moveRefusals returns why host, the host a move names, is not a host a run on runHost can move to: no host is named,
// it is the run's own host, or the Runner's hosts does not resolve it. It returns nil when host is one the run can move
// to.
func moveRefusals(host, runHost string, hosts hostexec.Hosts) []string {
	if host == "" {
		return []string{"move names no host"}
	}
	if host == runHost {
		return []string{fmt.Sprintf("move names host %s, which is the run's own host", host)}
	}
	if hosts == nil {
		return []string{"no hosts available for move"}
	}
	if _, err := hosts.Host(host); err != nil {
		return []string{fmt.Sprintf("move names host %s, which orreryd does not resolve", host)}
	}
	return nil
}

// carryRuling carries out ret, the ruling on the run granted as grant, through the run control: let_run looks at the
// run again after its delay, rerun stops it to run again on its own host, move stops it to run again on the host ret
// names, and stop ends it for good as stopped.
func (r *Runner) carryRuling(grant string, ret exceptionalReturn) error {
	var err error
	switch ret.Choice {
	case enginehost.ExceptionalLetRun:
		err = r.runs.LookAgain(grant, time.Duration(ret.NextCheckSeconds)*time.Second)
	case enginehost.ExceptionalRerun:
		err = r.runs.StopRun(grants.RunStop{Grant: grant, Reason: ret.Reason})
	case enginehost.ExceptionalMove:
		err = r.runs.StopRun(grants.RunStop{Grant: grant, Host: ret.Host, Reason: ret.Reason})
	case enginehost.ExceptionalStop:
		err = r.runs.StopRun(grants.RunStop{Grant: grant, End: true, Reason: ret.Reason})
	default:
		return fmt.Errorf("choice %q has no carry-out", ret.Choice)
	}
	if err != nil {
		return fmt.Errorf("the run control refused %s: %w", ret.Choice, err)
	}
	return nil
}

// sendBack ends the try of task, whose run grant a ruling stopped with reason at asked, as the orchestrator's fail
// decision ends one (ActFail with MovedByFailDecision). It waits until the stopped run's end is known (awaitStopped), and
// then the try fails with the reason and the stopped run's output (stoppedFailure), the task is handed to the planner
// with it, and decision is written with the try. The view is read with no branch tip, since only Decide reads the tip
// and a fail does not reach it.
func (r *Runner) sendBack(
	ctx context.Context,
	epic store.ChangeRow,
	task *store.ChangeTask,
	decision store.TaskDecision,
	grant, reason string,
	asked time.Time,
) error {
	if task == nil {
		return errors.New("the run has no task whose try a stop ends")
	}
	stopped, onItsOwn, err := r.awaitStopped(ctx, grant, asked)
	if err != nil {
		return err
	}
	view, err := r.view(ctx, epic, *task, "")
	if err != nil {
		return fmt.Errorf("read %s to end its try: %w", taskLabel(task.Seq), err)
	}
	text := stoppedFailure(reason, stopped, onItsOwn)
	action := Action{
		Kind: ActFail, Reason: text, Park: text, Decision: &decision,
		Move: store.RungMove{MovedBy: store.MovedByFailDecision},
	}
	if !r.fail(ctx, epic, view, action) {
		return fmt.Errorf("end the try of %s after its stop: its try did not end, as the log says", taskLabel(task.Seq))
	}
	return nil
}

// awaitStopped returns the process run that the stop of grant, asked at asked, ended, and whether that run ended on its
// own before the stop reached it. The stopped run's row is returned once the store records it. While the store does not
// hold it and the run control says grant still runs, each read is followed by a wait of exceptionalPoll through the
// Runner's afterFunc, as awaitStep does. Once grant no longer runs, the wait ends at once (endedRun): the grant's end is
// the only way out of it besides the row, so no count or time limit ends it. It fails when ctx ends first, or when the
// store or the run control cannot be read.
func (r *Runner) awaitStopped(ctx context.Context, grant string, asked time.Time) (store.ProcessRun, bool, error) {
	for {
		stopped, ok, err := r.store.StoppedRun(ctx, grant)
		if err != nil {
			return store.ProcessRun{}, false, fmt.Errorf("read the stopped run of grant %s: %w", grant, err)
		}
		if ok {
			return stopped, false, nil
		}
		if !r.runs.Running(grant) {
			return r.endedRun(ctx, grant, asked)
		}
		woke := make(chan struct{})
		r.afterFunc(exceptionalPoll, func() { close(woke) })
		select {
		case <-ctx.Done():
			return store.ProcessRun{}, false, fmt.Errorf("wait for the stopped run of grant %s: %w", grant, ctx.Err())
		case <-woke:
		}
	}
}

// endedRun returns how the stop of grant, asked at asked, ended once grant no longer runs. It reads the stopped run's row
// once more, and when the store holds none, the grant's newest run: a run that ended at or after asked ended on its own
// as the stop arrived, and is returned with true. Otherwise the run kept no output, and is returned as NoOutput.
func (r *Runner) endedRun(ctx context.Context, grant string, asked time.Time) (store.ProcessRun, bool, error) {
	stopped, ok, err := r.store.StoppedRun(ctx, grant)
	if err != nil {
		return store.ProcessRun{}, false, fmt.Errorf("read the stopped run of grant %s: %w", grant, err)
	}
	if ok {
		return stopped, false, nil
	}
	last, ok, err := r.store.GrantRun(ctx, grant)
	if err != nil {
		return store.ProcessRun{}, false, fmt.Errorf("read the newest run of grant %s: %w", grant, err)
	}
	if ok && !last.Ended.Before(asked) {
		return last, true, nil
	}
	return store.ProcessRun{NoOutput: true}, false, nil
}

// stoppedFailure returns the failure a try ends with when a stop ended its run with reason: the reason, then, when the
// run ended on its own before the stop reached it (onItsOwn), a line that says so with its exit, then the stopped run's
// key lines, its newest stdout and its newest stderr, each part that holds any. A run that kept no output says that no
// output was kept instead, and a run that kept none of those is the reason alone.
func stoppedFailure(reason string, stopped store.ProcessRun, onItsOwn bool) string {
	parts := []string{reason}
	if onItsOwn {
		parts = append(parts, endedOnItsOwnLine(stopped))
	}
	if stopped.NoOutput {
		return strings.Join(append(parts, "No output was kept from the stopped run."), "\n")
	}
	if len(stopped.KeyLines) > 0 {
		parts = append(parts, "Key lines:\n"+strings.Join(stopped.KeyLines, "\n"))
	}
	if stopped.Stdout != "" {
		parts = append(parts, "Newest stdout:\n"+stopped.Stdout)
	}
	if stopped.Stderr != "" {
		parts = append(parts, "Newest stderr:\n"+stopped.Stderr)
	}
	return strings.Join(parts, "\n")
}

// endedOnItsOwnLine returns the line a failure carries when the stopped run ended on its own before the stop reached it:
// the run's exit, or that none was recorded.
func endedOnItsOwnLine(stopped store.ProcessRun) string {
	exit := "no exit recorded"
	if stopped.Exit != nil {
		exit = fmt.Sprintf("exit %d", *stopped.Exit)
	}
	return fmt.Sprintf("The run ended on its own before the stop reached it, with %s.", exit)
}

// recordRuling writes decision as a decision of epic, which moves no task.
func (r *Runner) recordRuling(ctx context.Context, epic string, decision store.TaskDecision) error {
	if err := r.store.RecordDecision(ctx, epic, decision, r.now()); err != nil {
		return fmt.Errorf("record the ruling %s of epic %s: %w", decision.ID, epic, err)
	}
	return nil
}

// recordRunRuling writes the ruling ret made on run, of epic, as a run ruling once it is carried out. It is made by a
// task ruling at the Runner's time, and a let_run's next look is its delay after that time. A failed write is logged,
// and changes nothing about the ruling carried out.
func (r *Runner) recordRunRuling(
	ctx context.Context, epic string, run enginehost.ExceptionalRun, ret exceptionalReturn,
) {
	at := r.now()
	ruling := store.RunRuling{
		Grant: run.Run.Grant, Epic: epic, Task: run.Run.Task, At: at, Who: "task ruling",
		Woke: wokenText(run.Run, run.Woken), Choice: string(ret.Choice), Reason: ret.Reason,
	}
	if ret.Choice == enginehost.ExceptionalLetRun {
		ruling.NextLook = at.Add(time.Duration(ret.NextCheckSeconds) * time.Second)
	}
	if _, err := r.store.AddRunRuling(ctx, ruling); err != nil {
		r.logger.ErrorContext(ctx, "record a ruling on a run", "epic", epic, "grant", run.Run.Grant, "err", err)
	}
}

// rulingID returns the id of the decision that records a ruling on run: the run's task label and the number of the
// ruling, one more than the rulings the epic's decisions already hold for that task, as T<n>-run-<k>. A run for no task
// is numbered as run-<k>.
func rulingID(epic store.ChangeRow, run enginehost.ExceptionalRun) string {
	prefix := "run"
	if run.Run.Task != "" {
		prefix = run.Run.Task + "-run"
	}
	next := int64(1)
	for _, decision := range epic.Decisions {
		rest, found := strings.CutPrefix(decision.ID, prefix+"-")
		if !found {
			continue
		}
		if k, err := strconv.ParseInt(rest, 10, 64); err == nil && k >= next {
			next = k + 1
		}
	}
	return prefix + "-" + strconv.FormatInt(next, 10)
}

// rulingText returns the text of the decision that records ruling on run: the run, its command, what the choice does
// and the reason.
func rulingText(run enginehost.ExceptionalRun, ret exceptionalReturn) string {
	return fmt.Sprintf(
		"The ruling on run %s (%s): %s. %s",
		run.Run.Grant,
		commandText(run),
		choiceText(ret),
		ret.Reason,
	)
}

// choiceText returns what the choice ret makes does, in the words of a decision.
func choiceText(ret exceptionalReturn) string {
	switch ret.Choice {
	case enginehost.ExceptionalLetRun:
		return fmt.Sprintf("it goes on, to be looked at again in %s", time.Duration(ret.NextCheckSeconds)*time.Second)
	case enginehost.ExceptionalRerun:
		return "it is stopped and reruns on its own host"
	case enginehost.ExceptionalMove:
		return "it is stopped and reruns on host " + ret.Host
	case enginehost.ExceptionalHandoff, enginehost.ExceptionalRecovery:
		return "it continues under fleet review"
	case enginehost.ExceptionalStop:
		return "it is ended now, and its task goes to the planner"
	}
	return string(ret.Choice)
}

// noChoiceText returns the text of the decision that records a ruling on run that made no choice, because why: nothing
// is stopped.
func noChoiceText(run enginehost.ExceptionalRun, why string) string {
	return fmt.Sprintf(
		"The ruling on run %s (%s) made no choice, so nothing is stopped: %s",
		run.Run.Grant,
		commandText(run),
		why,
	)
}

// rulingOfStep returns the return of the ruling step row, and "" as the reason when the step made a choice. A step that
// ended with an end other than done, or whose return does not decode, made no choice, and the reason says why.
func rulingOfStep(row store.StepRow) (exceptionalReturn, string) {
	if row.End != endDone {
		why := "the step ended " + row.End
		if row.Reason != "" {
			why += ": " + row.Reason
		}
		return exceptionalReturn{}, why
	}
	ret, err := decodeExceptionalReturn([]byte(row.Result), row.Schema)
	if err != nil {
		return exceptionalReturn{}, "its return does not decode: " + err.Error()
	}
	return ret, ""
}

// decodeExceptionalReturn decodes a ruling step's return from raw JSON.
func decodeExceptionalReturn(raw []byte, schema string) (exceptionalReturn, error) {
	var ret exceptionalReturn
	if err := json.Unmarshal(raw, &ret); err != nil {
		return exceptionalReturn{}, fmt.Errorf("ruling return: %w", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return exceptionalReturn{}, fmt.Errorf("ruling fields: %w", err)
	}
	previous, err := previousExceptionalOffer(schema, ret.Choice)
	if err != nil {
		return exceptionalReturn{}, err
	}
	// The previous prompt asked for empty unused fields.
	host, timer := fields["host"], fields["nextCheckSeconds"]
	if ret.Choice != enginehost.ExceptionalMove && host != nil && (!previous || string(host) != `""`) {
		return exceptionalReturn{}, errors.New("only move takes host")
	}
	if ret.Choice != enginehost.ExceptionalLetRun && ret.Choice != enginehost.ExceptionalHandoff &&
		timer != nil && (!previous || string(timer) != "0") {
		return exceptionalReturn{}, errors.New("only a continuing run takes nextCheckSeconds")
	}
	return ret, nil
}

const previousExceptionalSchemaText = `{"type":"object","additionalProperties":false,"required":["status","choice","reason"],` +
	`"properties":{` +
	`"status":{"type":"string","enum":["done"],"description":"done, once the choice is returned"},` +
	`"choice":{"type":"string","enum":%s,"description":"the choice carried out on the run"},` +
	`"reason":{"type":"string","description":"why the run is ruled on so, which is recorded as the epic's decision"},` +
	`"nextCheckSeconds":{"type":"integer",` +
	`"description":"for a continuing run: the seconds until it is looked at again, above zero"},` +
	`"host":{"type":"string","description":"for move: the host the run reruns on, which is not its own"}}}`

// Only the enum varied in the old schema. The stored offer and the run
// must both allow the choice, even if their choices differ.
func previousExceptionalOffer(schema string, choice enginehost.ExceptionalChoice) (bool, error) {
	if schema == "" {
		return false, nil
	}
	var offer struct {
		Properties map[string]struct {
			Enum []enginehost.ExceptionalChoice `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(schema), &offer); err != nil {
		return false, fmt.Errorf("ruling schema: %w", err)
	}
	choices := offer.Properties["choice"].Enum
	if !slices.Contains(choices, choice) {
		return false, fmt.Errorf("choice %q was not offered by the ruling step", choice)
	}
	enum, err := json.Marshal(choices)
	if err != nil {
		return false, fmt.Errorf("ruling choices: %w", err)
	}
	return schema == fmt.Sprintf(previousExceptionalSchemaText, enum), nil
}

// exceptionalSchemaText is the schema a ruling's return follows. Its %s is the JSON array of the choices the ruling
// offers.
const exceptionalSchemaText = `{"type":"object","additionalProperties":false,"required":["status","choice","reason"],` +
	`"properties":{` +
	`"status":{"type":"string","enum":["done"],"description":"done, once the choice is returned"},` +
	`"choice":{"type":"string","enum":%s,"description":"the choice carried out on the run"},` +
	`"reason":{"type":"string","description":"the fact behind the ruling, recorded with the Change"}%s}}`

// exceptionalSchema returns the schema a ruling's return follows, which offers only the choices offered.
func exceptionalSchema(offered []enginehost.ExceptionalChoice) (string, error) {
	choices := make([]string, 0, len(offered))
	for _, choice := range offered {
		choices = append(choices, string(choice))
	}
	enum, err := json.Marshal(choices)
	if err != nil {
		return "", fmt.Errorf("ruling schema: %w", err)
	}
	var args string
	if slices.Contains(offered, enginehost.ExceptionalLetRun) ||
		slices.Contains(offered, enginehost.ExceptionalHandoff) {
		args += `,"nextCheckSeconds":{"type":"integer","description":"only while continuing, positive seconds until recheck"}`
	}
	if slices.Contains(offered, enginehost.ExceptionalMove) {
		args += `,"host":{"type":"string","description":"only for move, a different known host"}`
	}
	return fmt.Sprintf(exceptionalSchemaText, enum, args), nil
}

// exceptionalPrompt renders the prompt of the ruling on run, of epic and task (nil when the run is for no task),
// offering offered: the role text, then the sections Task, Run, Pulse, History, Earlier rulings on this run, Known
// hangs, Newest output, Key lines, Host load and Choices, each under a `## ` heading and None. when it has no lines
// (planner.WriteSection).
func exceptionalPrompt(
	epic store.ChangeRow, task *store.ChangeTask, run enginehost.ExceptionalRun,
	offered []enginehost.ExceptionalChoice, now time.Time,
) (string, error) {
	var out strings.Builder
	out.WriteString(strings.TrimRight(exceptionalRole, "\n") + "\n")
	if slices.Contains(offered, enginehost.ExceptionalHandoff) {
		out.WriteString(run.FleetContext())
	}
	taskLines, err := exceptionalTaskLines(task)
	if err != nil {
		return "", err
	}
	out.WriteString(enginehost.JudgeView(run.Preview))
	const (
		grantBytes   = 128
		taskBytes    = 2200
		runBytes     = 1700
		pulseBytes   = 1200
		historyBytes = 1500
		rulingBytes  = 1800
		hangBytes    = 3500
		outputBytes  = 220
		loadBytes    = 512
	)
	grant := enginehost.JudgeText(run.Run.Grant, grantBytes)
	fmt.Fprintf(
		&out,
		"\nFor warden_board, command_metrics or run_estimates use {\"grant\":%q}\n", grant,
	)
	section := func(title string, lines []string, limit int) {
		var part strings.Builder
		planner.WriteSection(&part, title, lines)
		out.WriteString(enginehost.JudgeText(part.String(), limit))
	}
	section("Task", taskLines, taskBytes)
	section("Run", runLines(epic, run, now), runBytes)
	section("Pulse", enginehost.PulseLines(run.Pulse, now), pulseBytes)
	section("History", historyLines(run.History), historyBytes)
	section("Earlier rulings on this run", enginehost.RulingLines(run), rulingBytes)
	section("Known hangs", enginehost.HangLines(run), hangBytes)
	section("Newest output", newestLines(run.Newest), outputBytes)
	section("Key lines", run.KeyLines, outputBytes)
	section("Host load", loadLines(run), loadBytes)
	planner.WriteSection(&out, "Choices", []string{"Offered: " + choiceList(offered)})
	return out.String(), nil
}

// exceptionalTaskLines returns the spec of task for a ruling: its title, the spec version lines, its Deliverable, its
// files, its gate and its evidence item. A run for no task says so.
func exceptionalTaskLines(task *store.ChangeTask) ([]string, error) {
	if task == nil {
		return []string{"None: the run is for no task of its epic."}, nil
	}
	item, err := json.Marshal(task.Evidence)
	if err != nil {
		return nil, fmt.Errorf("encode evidence of %s: %w", taskLabel(task.Seq), err)
	}
	lines := []string{fmt.Sprintf("%s: %s", taskLabel(task.Seq), task.Title)}
	lines = append(lines, taskspec.Lines(*task)...)
	if task.Writer != "" {
		lines = append(lines, "Current writer: "+task.Writer+" — "+task.WriterReason)
	}
	lines = append(lines,
		"Deliverable: "+task.Deliverable,
		"Files: "+listText(task.Files),
		"Gate: "+task.Gate,
		"Evidence item: "+string(item),
	)
	return append(lines, extraProofLines(*task)...), nil
}

// runLines returns the Run section: the run's epic, grant, host, machine, repository and workspace, its command, its
// mark, what woke its ruling, its purpose, when it started and how long it has run, its limit, its exceptional points
// and its normal run time. A run whose holder holds its lock and has not answered its re-attach says so, and since
// when, after those.
func runLines(epic store.ChangeRow, run enginehost.ExceptionalRun, now time.Time) []string {
	since := run.Run.Since
	lines := []string{
		"Epic: " + epic.ID,
		"Grant: " + run.Run.Grant,
		"Host: " + run.Host,
		"Machine: " + valueOrNone(run.Run.Machine),
		"Repository: " + valueOrNone(run.Run.Repository),
		"Workspace: " + valueOrNone(run.Run.Workspace),
		"Command: " + valueOrNone(commandText(run)),
		"Mark: " + markText(run.Run.Mark),
		"Woken by: " + wokenText(run.Run, run.Woken),
		"Purpose: " + valueOrNone(run.Purpose),
		fmt.Sprintf("Started %s, running for %s", since.Format(time.RFC3339), now.Sub(since).Round(time.Second)),
		"Limit: " + durationOrNone(run.Run.Limit),
		fmt.Sprintf("Failure point %s after its start, disaster point %s after its start",
			durationOrNone(run.Run.Point), durationOrNone(run.Run.Disaster)),
		"Normal run time: " + normalText(run.Run.Normal, run.Run.NormalRuns),
	}
	if run.AttachWait.Waiting {
		lines = append(lines, "Holder: holds its lock and has not answered its re-attach, since "+
			run.AttachWait.Since.UTC().Format(time.RFC3339))
	}
	return lines
}

// historyLines returns one line for each past run of the run's command, newest first, as history holds them. Each says
// how the run ended, and whether a ruling stopped it or was the last ruling on it (enginehost.RunEndText), and the
// longest stall the run measured.
func historyLines(history []store.ProcessRun) []string {
	lines := make([]string, 0, len(history))
	for _, past := range history {
		outcome := "no exit recorded"
		if past.Exit != nil {
			outcome = fmt.Sprintf("exit %d", *past.Exit)
		}
		if past.Killed != nil && *past.Killed {
			outcome += ", killed"
		}
		if ending := enginehost.RunEndText(past); ending != "" {
			outcome += ", " + ending
		}
		lines = append(lines, fmt.Sprintf(
			"- started %s on %s, ran %s, %s, %s",
			past.Started.Format(
				time.RFC3339,
			),
			valueOrNone(past.Host),
			time.Duration(past.RunUsec)*time.Microsecond,
			outcome,
			enginehost.LongestStallText(past.LongestStallUsec),
		))
	}
	return lines
}

// newestLines returns the newest line the run printed, or nothing when it has printed none.
func newestLines(newest string) []string {
	if newest == "" {
		return nil
	}
	return []string{newest}
}

// loadLines returns the load of the run's host, or the reason it could not be read.
func loadLines(run enginehost.ExceptionalRun) []string {
	if run.LoadErr != "" {
		return []string{"The load of " + run.Host + " could not be read: " + run.LoadErr}
	}
	return []string{
		fmt.Sprintf("%s: load %.1f%%, memory %.1f%%", run.Host, run.Load.LoadPercent, run.Load.MemoryPercent),
	}
}

// choiceList returns the choices offered, in their order, joined with commas.
func choiceList(offered []enginehost.ExceptionalChoice) string {
	names := make([]string, 0, len(offered))
	for _, choice := range offered {
		names = append(names, string(choice))
	}
	return strings.Join(names, ", ")
}

// commandText shares the bounded, redacted argv between the prompt and recorded decision.
func commandText(run enginehost.ExceptionalRun) string {
	return enginehost.JudgeCommand(run.Run.Command, false)
}

// markText returns what the run's mark says of it, and none when it has none.
func markText(mark grants.RunMark) string {
	switch mark {
	case grants.MarkFailure:
		return "failure, past its failure point"
	case grants.MarkDisaster:
		return "disaster, past its disaster point"
	}
	return valueOrNone(string(mark))
}

// wokenText returns what woke the ruling on run, as the wakes that named it give it: one part for each. None when no
// wake named the run.
func wokenText(run grants.BoardRun, woken []grants.WokenRun) string {
	if len(woken) == 0 {
		return noneText
	}
	parts := make([]string, 0, len(woken))
	for _, wake := range woken {
		parts = append(parts, wokenPartText(run, wake))
	}
	return strings.Join(parts, "; ")
}

// wokenPartText returns one wake of run as a part of its Woken by line: a stall with the stall point and how many
// passing runs it is read from, the failure or disaster point with its offset from the run's start, or the look an
// earlier ruling asked for and when it fell due.
func wokenPartText(run grants.BoardRun, wake grants.WokenRun) string {
	switch wake.For {
	case grants.WakeForStall:
		return fmt.Sprintf("the stall of %s, past the stall point of %s, which is read from %d passing runs",
			wake.Stall, wake.StallPoint, wake.StallPointRuns)
	case grants.WakeForFailure:
		return fmt.Sprintf("the failure point, %s after its start", run.Point)
	case grants.WakeForDisaster:
		return fmt.Sprintf("the disaster point, %s after its start", run.Disaster)
	case grants.WakeForLook:
		return "the look an earlier ruling asked for, which fell due at " + wake.LookAt.UTC().Format(time.RFC3339)
	}
	return string(wake.For)
}

// normalText returns the normal run time of the run's command and how many runs that median is read from.
func normalText(normal time.Duration, runs int) string {
	if normal == 0 {
		return "none recorded"
	}
	return fmt.Sprintf("%s, the median of %d runs of this command", normal, runs)
}

// valueOrNone returns text, or noneText when it is empty.
func valueOrNone(text string) string {
	if text == "" {
		return noneText
	}
	return text
}

// durationOrNone returns d as text, or noneText when it is zero.
func durationOrNone(d time.Duration) string {
	if d == 0 {
		return noneText
	}
	return d.String()
}
