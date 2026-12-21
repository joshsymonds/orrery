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

// The kind, trip and action a holder's silent span is stored with, as its verdict. The monitor never reads them: seed keeps
// only the monitor's verdicts.
const (
	holderWaitKind   = "holder"
	holderWaitTrip   = "unanswered"
	holderWaitAction = "wake"
)

// readHolderWait reads the attach wait of the run's holder into the watch at a clock reading, as holderWait reports it. When the
// read gives a channel that closes at the wait's next change, and it is not the one already watched, the run is woken once it
// closes (see wakeOnChange). A run with no holderWait reads none.
func (r *stepRun) readHolderWait(at time.Time) {
	if r.holderWait == nil {
		return
	}
	wait, changed := r.holderWait(r.id)
	r.watch.holderWait(at, wait)
	if changed == nil || changed == r.holderChanged {
		return
	}
	r.holderChanged = changed
	go r.wakeOnChange(changed)
}

// wakeOnChange wakes the run once changed closes, which is the next change in the holder's attach wait, as an event does (see
// Event), so the loop re-arms and reads the wait again. It ends at once when the run ends first.
func (r *stepRun) wakeOnChange(changed <-chan struct{}) {
	select {
	case <-changed:
	case <-r.runDone:
		return
	}
	select {
	case r.wakes <- struct{}{}:
	default:
	}
}

// watchTick checks the watch at the run's clock when its deadline fires. A silent span that the holder's attach wait has
// passed stores its wake and nothing else (see holderUnanswered). Otherwise, when the watch has a trip due, it makes the
// monitor call, stores the verdict and carries out the action. A call that gives no verdict is stored with its error and
// the action retry, and the watch asks again once the wait it sets has passed (see stepWatch.failed). It reports whether
// the run goes on.
func (r *stepRun) watchTick(ctx context.Context) bool {
	if span, passed := r.watch.holderPassed(r.now()); passed {
		r.holderUnanswered(ctx, span)
		return true
	}
	trip, due := r.watch.due(r.now())
	if !due {
		return true
	}
	reply, callErr := r.watchJudge(ctx, trip)
	if errors.Is(callErr, store.ErrChangePaused) {
		r.finish(ctx, stepStoppedEnd, "", store.ChangePauseReason)
		return false
	}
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
// not running has nothing to interrupt, and the end the session gives it is handled as a held turn's. A missing session has no turn end
// left to wait for. Other interrupt failures leave the watch active.
func (r *stepRun) watchEscalate(ctx context.Context, evidence string) watchActionKind {
	if r.watch.turnRunning() {
		if err := r.sessions.Interrupt(ctx, r.id); err != nil {
			if !errors.Is(err, ErrNoSession) {
				r.logger.ErrorContext(ctx, "interrupt step for escalation", "step", r.id, "err", err)
				return watchActNone
			}
			r.watch.restore(false, false, false)
			r.heldEnded = true
			evidence += "\nInterrupt found no live session: " + err.Error()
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

// holderUnanswered stores the wake of a silent span that the holder's attach wait has passed, and the doing line the wait
// shows. The wake is stored as monitorDownWake's is: its id names the span's due time, and its cause names the step, its
// host and its holder session, that the holder holds its session lock and has not answered its re-attach, since when, and
// the host's load. The store adds it to the step's epic, or to its caller for a step with no epic, and a step with neither
// keeps only the doing line. Nothing stops, kills or clears the holder, and the step goes on. A failed write is logged and
// the span stays unwoken, so the next check tries it again.
func (r *stepRun) holderUnanswered(ctx context.Context, span holderSpan) {
	since := span.since.UTC().Format(time.RFC3339)
	cause := fmt.Sprintf("step %s on host %s: its holder session %s holds its session lock and has not answered its "+
		"re-attach, since %s. The host's load: %s.", r.id, r.hostName, r.id, since, r.holderLoad(ctx))
	write := store.StepWatch{
		ID:      r.id,
		Verdict: store.StepVerdict{Kind: holderWaitKind, Trip: holderWaitTrip, Action: holderWaitAction},
		Doing:   "waiting since " + since + " for its holder to answer its re-attach",
		WakeID:  fmt.Sprintf("holder-unanswered:%s:%d", r.id, span.due.Unix()),
		Wake:    cause,
	}
	if err := r.writer.Commit(ctx, r.id, write); err != nil {
		r.logger.ErrorContext(ctx, "record holder wait of step", "step", r.id, "err", err)
		return
	}
	r.watch.holderWoke(span)
	r.logger.InfoContext(ctx, "step holder unanswered", "step", r.id, "host", r.hostName, "since", since)
}

// holderLoad returns the load of the run's host as the host reports it, or why it could not be read, for the cause of a
// holder's wake.
func (r *stepRun) holderLoad(ctx context.Context) string {
	if r.hostLoad == nil {
		return "could not be read: the step reads no host load"
	}
	got, err := r.hostLoad(ctx, r.hostName)
	if err != nil {
		return fmt.Sprintf("could not be read: %v", err)
	}
	return fmt.Sprintf("%.1f%% of its CPUs, memory %.1f%%", got.LoadPercent, got.MemoryPercent)
}

// watchMonitor makes the monitor call for trip and returns the verdict and doing line it gives, as watchJudge does, and
// leaves out the evidence the monitor was given.
func (r *stepRun) watchMonitor(ctx context.Context, trip watchTrip) (verdict, doing string, err error) {
	reply, err := r.watchJudge(ctx, trip)
	return reply.verdict, reply.doing, err
}

// watchJudge makes the monitor call for trip and returns the verdict and doing line it gives with the evidence it was
// given. The call shows the monitor the watch evidence: the step's wall time, its commits and diff stat since its
// start, its earlier verdicts, its long tool calls, earlier runs of its open long commands, the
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
		history:   r.liveCommandClocks(ctx, now) + r.commandHistory(ctx, now),
		durations: durations,
		rulings:   rulings,
		rounds:    stepMonitorRounds(r.failures),
		recent:    r.watch.recent(now),
		offered:   offered,
	}
	raw, err := r.haiku.Call(
		changeCall(ctx, r.store, r.epic, store.ExistingStep),
		stepMonitorSchemaFor(offered),
		stepMonitorInput(parts),
	)
	if err != nil {
		return watchReply{}, fmt.Errorf("monitor call: %w", err)
	}
	verdict, doing, err := parseStepMonitor(raw, offered)
	if err != nil {
		return watchReply{}, err
	}
	return watchReply{verdict: verdict, doing: doing, evidence: stepMonitorEvidence(parts)}, nil
}

// commandHistory renders the command history part at a clock reading. For each open main-conversation command that has
// run past watchToolLong, it names the command and lists the newest exceptionalHistoryRuns runs of that command in
// the step's repository, newest first, read from the store. A step with no store, or whose repository is not known yet,
// says the history is not available. A read that fails says why. A failed read never fails the monitor call.
func (r *stepRun) commandHistory(ctx context.Context, at time.Time) string {
	calls := r.watch.longCommands(at)
	if len(calls) == 0 {
		return "No open main-conversation command has run past " + watchToolLong.String() + "."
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

// commandHistoryOf renders the history of one open long command in repository at a clock reading: its command, and the
// earlier runs of the command's key in the step's workspace, as implementerCommands records them.
func (r *stepRun) commandHistoryOf(ctx context.Context, at time.Time, repository string, call watchCommand) string {
	ran := call.ran.Round(time.Second)
	if call.input == "" {
		return fmt.Sprintf("%s has run %s; its command has not been read yet.", call.name, ran)
	}
	command, err := toolCommand(json.RawMessage(call.input))
	if err != nil {
		return fmt.Sprintf("%s has run %s; its command could not be read: %v.", call.name, ran, err)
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
