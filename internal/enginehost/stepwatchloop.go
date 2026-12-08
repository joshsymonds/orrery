package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// watchLoopKind is the kind a monitor verdict is stored with.
const watchLoopKind = "monitor"

// errWatchLoopNoCaller reports a monitor call for a step run that has no Haiku caller.
var errWatchLoopNoCaller = errors.New("enginehost: step has no Haiku caller for its monitor")

// watchGateLimit ends an agent gate step overtime on the first check at or past its limit of wall time from the run's
// start, or from its latest resume from a usage limit. It makes no monitor call, and it ends the step whether or not a
// turn runs. It reports whether the run goes on.
func (r *stepRun) watchGateLimit(ctx context.Context) bool {
	from := r.started
	if !r.gateFrom.IsZero() {
		from = r.gateFrom
	}
	if r.agentGate == nil || r.now().Sub(from) < r.agentGate.Limit {
		return true
	}
	reason := fmt.Sprintf("agent gate ran past its limit of %d seconds", int64(r.agentGate.Limit/time.Second))
	r.finish(ctx, string(watchEndOvertime), "", reason)
	return false
}

// watchTick checks the watch at the run's clock when its deadline fires. When the watch has a trip due, it makes the
// monitor call, stores the verdict and carries out the action. A call that gives no verdict is stored with its error and
// the action retry, and the watch asks again once the wait it sets has passed (see stepWatch.failed). It reports whether
// the run goes on.
func (r *stepRun) watchTick(ctx context.Context) bool {
	trip, due := r.watch.due(r.now())
	if !due {
		return true
	}
	reply, callErr := r.watchJudge(ctx, trip)
	verdict, doing := reply.verdict, reply.doing
	action := watchAction{Kind: watchActRetry}
	if callErr != nil {
		r.watch.failed(r.now())
	} else {
		action = r.watch.apply(r.now(), trip, verdict, doing)
	}
	kind := action.Kind
	if kind == watchActNudge {
		kind = r.watchNudge(ctx, trip, verdict, doing)
	}
	if action.End == watchEndEscalated {
		kind = r.watchEscalate(ctx, reply.evidence)
	}
	stored := store.StepVerdict{
		Kind: watchLoopKind, Trip: string(trip.Kind), Verdict: verdict, Detail: doing, Action: string(kind),
	}
	watch := store.StepWatch{ID: r.id, Verdict: stored, Doing: doing}
	if callErr != nil {
		stored.Error = callErr.Error()
		watch.Verdict = stored
		if trip.Kind == watchTripOvertime {
			watch.WakeID, watch.Wake = r.monitorDownWake(callErr)
		}
	}
	r.logger.InfoContext(ctx, "step watch verdict", "step", r.id, "trip", string(trip.Kind), "verdict", verdict,
		"doing", doing, "action", string(kind), "err", stored.Error)
	ops := []store.EngineOp{watch}
	if kind == watchActHold {
		ops = append(ops, r.loopState())
	}
	if err := r.writer.Commit(ctx, r.id, ops...); err != nil {
		r.finish(ctx, stepLoopEndFailed, "", fmt.Sprintf("record verdict of step %s: %v", r.id, err))
		return false
	}
	if kind == watchActHold {
		r.publish(ctx, r.id)
		return true
	}
	if kind == watchActEnd {
		r.finish(ctx, string(action.End), "", watchLoopSummary(trip, doing))
		return false
	}
	return true
}

// watchEscalate holds the step for an escalate verdict, with the watch evidence the monitor was given, as Hold does: it
// interrupts the running turn, drops the nudges pending for it, and marks the run held in the held stage with the evidence
// as its escalation, which its orchestrator rules on (see ResumeEscalated and EndEscalated). It runs in the loop goroutine
// and returns watchActHold. The caller stores the loop state with the verdict and publishes the held step. A turn that is
// not running has nothing to interrupt, and the end the session gives it is handled as a held turn's. A failed interrupt
// leaves the run unheld and returns watchActNone, so the watch keeps watching, as a failed nudge does.
func (r *stepRun) watchEscalate(ctx context.Context, evidence string) watchActionKind {
	if r.watch.turnRunning() {
		if err := r.sessions.Interrupt(ctx, r.id); err != nil {
			r.logger.ErrorContext(ctx, "interrupt step for escalation", "step", r.id, "err", err)
			return watchActNone
		}
	}
	r.nudge, r.ownerNudge = "", ""
	r.escalated = evidence
	r.held.Store(true)
	r.setStage(store.StepStageHeld)
	return watchActHold
}

// watchReply is what one monitor call gives: the verdict and doing line the monitor gave, and the evidence it was
// given, which an escalate holds its step with.
type watchReply struct {
	verdict, doing, evidence string
}

// monitorDownWake returns the trigger id and cause that wake the step when its monitor could not judge an overtime
// trip: the step's epic, or its caller when it has no epic (see store.StepWatch). The cause names the step, the model
// time it has used and the monitor's error, so a model is back in the loop while the monitor is down. The id names the
// model time the overtime trip was due at, which stays as it is until a verdict or a nudge moves it, however much model
// time the step uses between the retries of the call, so the retries of one trip wake once.
func (r *stepRun) monitorDownWake(callErr error) (id, cause string) {
	model, due := r.watch.modelTime(), r.watch.overtimeDue()
	return fmt.Sprintf("monitor-down:%s:%d", r.id, int64(due/time.Second)), fmt.Sprintf(
		"step %s has used %s of model time and its monitor could not judge it at its overtime check: %v. The step "+
			"runs on, and the monitor is asked again after its wait.",
		r.id, model.Round(time.Second), callErr)
}

// watchMonitor makes the monitor call for trip and returns the verdict and doing line it gives, as watchJudge does, and
// leaves out the evidence the monitor was given.
func (r *stepRun) watchMonitor(ctx context.Context, trip watchTrip) (verdict, doing string, err error) {
	reply, err := r.watchJudge(ctx, trip)
	return reply.verdict, reply.doing, err
}

// watchJudge makes the monitor call for trip and returns the verdict and doing line it gives with the evidence it was
// given. The call shows the monitor the watch evidence: the step's wall time, its commits and diff stat since its
// start, its earlier verdicts, its long tool calls, the earlier runs of the commands of its open long Bash calls, the
// repository's measured command durations and the rulings escalation gives its task, each read as the call is made. The
// escalation also says whether the step is offered escalate, which sets the schema of the call and the verdicts its reply
// may give. A read-only step has no worktree to read. A run with no Haiku caller, a failed call and an unparsable reply
// each return an error and an empty reply.
func (r *stepRun) watchJudge(ctx context.Context, trip watchTrip) (watchReply, error) {
	if r.haiku == nil {
		return watchReply{}, errWatchLoopNoCaller
	}
	now := r.now()
	work := stepMonitorNoWorktree
	if r.writing && r.dir != "" {
		work = stepMonitorWork(ctx, r.host, r.dir, r.start)
	}
	offered, rulings, durations := stepMonitorEscalationOf(ctx, r.escalation)
	parts := stepMonitorParts{
		why:       trip.Why,
		wall:      fmt.Sprintf("Wall time since the step started: %s.", max(now.Sub(r.started), 0).Round(time.Second)),
		work:      work,
		nudges:    r.watch.nudgeLog(now),
		verdicts:  r.watch.verdictLog(now),
		tools:     r.watch.toolLog(now),
		history:   r.commandHistory(ctx, now),
		durations: durations,
		rulings:   rulings,
		rounds:    stepMonitorRounds(r.failures),
		recent:    r.watch.recent(now),
		offered:   offered,
	}
	raw, err := r.haiku.Call(ctx, stepMonitorSchemaFor(offered), stepMonitorInput(parts))
	if err != nil {
		return watchReply{}, fmt.Errorf("monitor call: %w", err)
	}
	verdict, doing, err := parseStepMonitor(raw, offered)
	if err != nil {
		return watchReply{}, err
	}
	return watchReply{verdict: verdict, doing: doing, evidence: stepMonitorEvidence(parts)}, nil
}

// commandHistory renders the command history part at a clock reading. For each open main-conversation Bash call that has
// run past watchToolLong, it names the call's command and lists the newest exceptionalHistoryRuns runs of that command in
// the step's repository, newest first, read from the store. A step with no store, or whose repository is not known yet,
// says the history is not available. A read that fails says why. A failed read never fails the monitor call.
func (r *stepRun) commandHistory(ctx context.Context, at time.Time) string {
	calls := r.watch.longBashCalls(at)
	if len(calls) == 0 {
		return "No open main-conversation Bash call has run past " + watchToolLong.String() + "."
	}
	if r.store == nil {
		return "The command history is not available: the step has no store."
	}
	repository, known := r.implementers.repository()
	if !known || repository == "" {
		return "The command history is not available: the step's repository is not known yet."
	}
	lines := make([]string, 0, len(calls))
	for _, call := range calls {
		lines = append(lines, r.commandHistoryOf(ctx, at, repository, call))
	}
	return strings.Join(lines, "\n")
}

// commandHistoryOf renders the history of one open long Bash call in repository at a clock reading: its command, and the
// earlier runs of the command's key in the step's workspace, as implementerCommands records them.
func (r *stepRun) commandHistoryOf(ctx context.Context, at time.Time, repository string, call watchBashCall) string {
	ran := call.ran.Round(time.Second)
	if call.input == "" {
		return fmt.Sprintf("A Bash call has run %s; its command has not been read yet.", ran)
	}
	command, err := bashCommand(json.RawMessage(call.input))
	if err != nil {
		return fmt.Sprintf("A Bash call has run %s; its command could not be read: %v.", ran, err)
	}
	header := fmt.Sprintf("Command %q has run %s.", watchCut(command), ran)
	key := store.CommandKey([]string{command}, r.dir)
	runs, err := r.store.CommandRuns(ctx, repository, key, exceptionalHistoryRuns)
	if err != nil {
		return fmt.Sprintf("%s Its earlier runs in %s could not be read: %v.", header, repository, err)
	}
	if len(runs) == 0 {
		return fmt.Sprintf("%s It has no earlier run in %s.", header, repository)
	}
	var out strings.Builder
	out.WriteString(header + " Its earlier runs in " + repository + ", newest first:")
	for _, run := range runs {
		out.WriteString("\n" + stepMonitorRunLine(run, at))
	}
	return out.String()
}

// watchNudge interrupts the step for trip with its verdict and doing line. A landed interrupt records the nudge on the
// watch, sets the text the next error turn end is continued with, stores the loop state, and returns the nudge action. A
// failed interrupt is logged and returns none, so the watch, which records a nudge only once it lands, keeps watching
// the running turn and the trip is due again.
func (r *stepRun) watchNudge(ctx context.Context, trip watchTrip, verdict, doing string) watchActionKind {
	if err := r.sessions.Interrupt(ctx, r.id); err != nil {
		r.logger.ErrorContext(ctx, "interrupt step for nudge", "step", r.id, "trip", string(trip.Kind), "err", err)
		return watchActNone
	}
	r.watch.nudged(r.now(), trip, verdict, doing)
	r.nudge = "The watchdog interrupted your turn. " + watchLoopSummary(trip, doing) +
		"\nContinue the step where it stopped, or return now if it is finished. If the watch's next verdict still " +
		"finds the step looping or wedged, it ends the step."
	r.saveLoop(ctx)
	return watchActNudge
}

// watchLoopSummary names trip and the doing line, the sentence a nudge or an end carries.
func watchLoopSummary(trip watchTrip, doing string) string {
	summary := string(trip.Kind) + " trip: " + trip.Why
	if doing != "" {
		summary += " Doing: " + doing
	}
	return summary
}
