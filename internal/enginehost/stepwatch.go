package enginehost

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// The backstop clocks. Periodic, silent and overtime count model time or turn time as their comments say. A failed monitor
// call waits on wall time before the watch asks again: watchRetryFirst after a first failure, twice the last wait after
// each failure that follows, and never more than watchRetryMost.
const (
	watchPeriod      = 5 * time.Minute  // turn time between periodic checks
	watchSilence     = 10 * time.Minute // model time without an event, or since the last verdict on a silent trip
	watchToolStuck   = 5 * time.Minute  // wall time a main-conversation tool call runs before it trips, and after each verdict
	watchToolLong    = 2 * time.Minute  // wall time past which a main-conversation tool call is shown to the monitor
	watchRetryFirst  = 30 * time.Second // wall time before the monitor is asked again after a failed call
	watchRetryMost   = 10 * time.Minute // the longest wall time between two failed calls
	watchRetryGrowth = 2                // each failure in a row waits this many times the last wait
	watchRecentLen   = 40               // finished blocks and notices kept for the monitor
	watchVerdictsLen = 40               // the newest earlier verdicts the monitor is shown one per line
	watchToolsLen    = 40               // the newest long main-conversation tool calls the monitor is shown one per line
	watchCutBytes    = 300              // bytes each kept line keeps of its text
)

// watchTripKind names the backstop that tripped.
type watchTripKind string

// The backstops a watch trips.
const (
	watchTripPeriodic  watchTripKind = "periodic"
	watchTripSilent    watchTripKind = "silent"
	watchTripToolStuck watchTripKind = "tool_stuck"
	watchTripOvertime  watchTripKind = "overtime"
)

// watchActionKind names what follows a monitor verdict.
type watchActionKind string

// The actions a verdict can call for. A failed monitor call takes retry: the watch asks again after its wait. An escalate
// verdict is stored as hold: its step is held for its orchestrator (see stepRun.watchEscalate).
const (
	watchActNone   watchActionKind = "none"
	watchActNudge  watchActionKind = "nudge"
	watchActExtend watchActionKind = "extend"
	watchActEnd    watchActionKind = "end"
	watchActRetry  watchActionKind = "retry"
	watchActHold   watchActionKind = "hold"
)

// watchEnd names why a step ends.
type watchEnd string

// watchEndOvertime is the end an agent gate step's wall-time limit gives it (see stepRun.watchGateLimit). A monitor
// verdict ends a step only when it is looping or wedged, with that verdict as the end. An escalate verdict calls for
// watchEndEscalated, which holds the step for its orchestrator rather than ending it.
const watchEndOvertime watchEnd = "overtime"

// watchEndEscalated is the end an escalate verdict calls for: the step is held with it and its evidence, and it ends
// only when its orchestrator ends it (see EndEscalated).
const watchEndEscalated watchEnd = EndEscalated

// The ends a main-conversation tool call that ran past watchToolLong is shown with: it succeeded, failed, was interrupted
// when its turn ended, or is still running.
const (
	watchToolSucceeded   = "succeeded"
	watchToolFailed      = "failed"
	watchToolInterrupted = "interrupted"
	watchToolRunning     = "still running"
)

// The monitor verdicts the watch acts on. progressing and long_command carry the step on; looping and wedged nudge it,
// or end it when a nudge has landed and no verdict since has carried it on. escalate ends it at once, and only a step
// offered it may be given it.
const (
	watchVerdictProgressing = "progressing"
	watchVerdictLongCommand = "long_command"
	watchVerdictLooping     = "looping"
	watchVerdictWedged      = "wedged"
	watchVerdictEscalate    = "escalate"
)

// watchTrip is one backstop that tripped. Why is the sentence the monitor is told; Turn is the turn that
// was running at the trip; ToolUseID names the call a tool_stuck trip is about.
type watchTrip struct {
	Kind      watchTripKind
	Why       string
	Turn      int
	ToolUseID string
}

// watchAction is what follows a monitor verdict. End is set only when Kind is watchActEnd.
type watchAction struct {
	Kind watchActionKind
	End  watchEnd
}

// watchCall is a main-conversation tool call that is open: when it started, and the clock reading its watchToolStuck
// counts from, which is its start, the latest verdict on a trip about it, or the latest nudge. name is the tool's name
// and input its input, which is empty until the call's block has finished.
type watchCall struct {
	at    time.Time
	from  time.Time
	name  string
	input string
}

// watchToolRun is a main-conversation tool call that ran past watchToolLong, as the monitor is shown it: its label,
// how long it ran and how it ended.
type watchToolRun struct {
	label    string
	duration time.Duration
	end      string
}

// watchBashCall is an open main-conversation Bash call that has run past watchToolLong: how long it has run, and its input,
// which is empty until the call's block has finished.
type watchBashCall struct {
	ran   time.Duration
	input string
}

// watchLine is one finished block or notice as recent renders it: when it finished and its cut text.
type watchLine struct {
	at   time.Time
	text string
}

// watchNudge is one nudge that landed: when, the trip and verdict that called for it, and the doing line it carried.
type watchNudge struct {
	at      time.Time
	trip    string
	verdict string
	doing   string
}

// watchVerdictEntry is one verdict the monitor gave on this step: when, on which trip, the verdict, and the doing line
// it carried.
type watchVerdictEntry struct {
	at      time.Time
	trip    string
	verdict string
	doing   string
}

// stepWatch decides when a step's backstops trip and what follows each monitor verdict. The clock is
// passed in, so the watch never reads time itself. It is safe for concurrent use.
type stepWatch struct {
	mu        sync.Mutex
	limit     time.Duration // model time between overtime trips
	last      time.Time     // the clock reading the counters below are current to
	turn      int           // the number of turns the step has started
	running   bool          // a turn is running
	model     time.Duration
	overAt    time.Duration // the model time the next overtime trip is due at
	silence   time.Duration // model time since the last event
	silentAt  time.Duration // the silence the next silent trip is due at
	check     time.Duration // turn time since the turn began or the last apply
	calls     map[string]*watchCall
	nudges    []watchNudge        // the nudges that landed, oldest first, which the monitor is shown
	verdicts  []watchVerdictEntry // the verdicts the monitor gave, oldest first, which the monitor is shown
	tools     []watchToolRun      // the main-conversation tool calls that ran past watchToolLong, oldest first
	nudgeOpen bool                // a nudge has landed and no verdict since has carried the step on
	nudging   bool                // a nudge has interrupted the running turn; no periodic check is due until the next turn begins
	pending   bool                // a trip was returned and its apply has not come yet
	retryAt   time.Time           // after a failed monitor call, no trip is due before it
	retryWait time.Duration       // the wait the latest failed call set; zero once a call gives a verdict
	hold      *holderWatch        // the attach wait of the step's holder while it withholds its answer; nil otherwise
	lines     []watchLine
}

// holderWatch is the attach wait of a re-adopted step's holder while it lasts: since is the wait's start, as the holder's
// follow reports it, and spans is the number of silent spans of watchSilence from since whose wake is stored.
type holderWatch struct {
	since time.Time
	spans int
}

// holderSpan is a silent span of a holder's attach wait that a clock reading has passed and whose wake is not stored yet:
// the wait's start, the span's number from one, and the moment the span ends.
type holderSpan struct {
	since time.Time
	spans int
	due   time.Time
}

// newStepWatch returns the watch for a step that started at start, whose monitor is asked about overtime at each limit of
// model time.
func newStepWatch(start time.Time, limit time.Duration) *stepWatch {
	return &stepWatch{
		limit: limit, last: start, overAt: limit, silentAt: watchSilence, calls: map[string]*watchCall{},
	}
}

// advance credits the time since the last reading to the counters. Model time runs only while a turn runs
// with no main-conversation tool call open; turn time runs for the whole turn. While the holder's attach wait lasts, no
// time is credited: the step is not working, and the wait counts from its own start (see holderWait).
func (w *stepWatch) advance(at time.Time) {
	if !at.After(w.last) {
		return
	}
	elapsed := at.Sub(w.last)
	w.last = at
	if !w.running || w.hold != nil {
		return
	}
	w.check += elapsed
	if len(w.calls) == 0 {
		w.model += elapsed
		w.silence += elapsed
	}
}

// event reports one session event at a clock reading. Any event restarts the silence count; a turn start
// also restarts the periodic count and clears the open calls.
func (w *stepWatch) event(at time.Time, ev session.Event) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.advance(at)
	switch evt := ev.(type) {
	case session.Started:
		w.closeCalls(at, watchToolInterrupted)
		w.turn++
		w.running = true
		w.nudging = false
		w.check = 0
	case session.TurnEnded:
		w.running = false
		w.closeCalls(at, watchToolInterrupted)
	case session.Exited:
		w.running = false
		w.closeCalls(at, watchToolInterrupted)
	case session.ToolCallStarted:
		if evt.ParentToolUseID == "" {
			w.calls[evt.ToolUseID] = &watchCall{at: at, from: at, name: evt.Name}
		}
	case session.Block:
		if evt.ParentToolUseID == "" && evt.Kind == session.BlockToolCall {
			if call, open := w.calls[evt.ToolUseID]; open {
				call.input = string(evt.Input)
			}
		}
		if evt.ParentToolUseID == "" && evt.Kind == session.BlockToolResult {
			end := watchToolSucceeded
			if evt.IsError {
				end = watchToolFailed
			}
			w.closeCall(at, evt.ToolUseID, end)
		}
	}
	w.silence, w.silentAt = 0, watchSilence
	if label, body, ok := watchRecord(ev); ok {
		w.remember(at, label, body)
	}
}

// closeCall ends the open call id at a clock reading, with how it ended. A call that is not open is left alone. The call
// is kept for the monitor when it ran past watchToolLong (see keepTool).
func (w *stepWatch) closeCall(at time.Time, id, end string) {
	call, open := w.calls[id]
	if !open {
		return
	}
	delete(w.calls, id)
	w.keepTool(at, call, end)
}

// closeCalls ends every open call at a clock reading, with how it ended, the earliest-started first. The watch clears
// the open calls when a turn starts or ends, so each call a turn leaves open is interrupted.
func (w *stepWatch) closeCalls(at time.Time, end string) {
	for _, id := range w.openIDs() {
		w.closeCall(at, id, end)
	}
}

// openIDs returns the ids of the open calls, the earliest-started first.
func (w *stepWatch) openIDs() []string {
	ids := make([]string, 0, len(w.calls))
	for id := range w.calls {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int { return w.calls[a].at.Compare(w.calls[b].at) })
	return ids
}

// keepTool keeps a call that ended at a clock reading with its end when it ran past watchToolLong. The newest
// watchToolsLen are kept.
func (w *stepWatch) keepTool(at time.Time, call *watchCall, end string) {
	duration := at.Sub(call.at)
	if duration <= watchToolLong {
		return
	}
	w.tools = append(w.tools, watchToolRun{label: watchToolLabel(call), duration: duration, end: end})
	if len(w.tools) > watchToolsLen {
		w.tools = w.tools[len(w.tools)-watchToolsLen:]
	}
}

// watchToolLabel names a tool call as the monitor is shown it: its tool and its input, cut to watchCutBytes.
func watchToolLabel(call *watchCall) string {
	if call.input == "" {
		return "call " + call.name
	}
	return "call " + call.name + ": " + watchCut(call.input)
}

// watchRecord returns the label and body a finished block or notice shows in recent, and false for any
// other event.
func watchRecord(ev session.Event) (label, body string, ok bool) {
	switch evt := ev.(type) {
	case session.Block:
		switch evt.Kind {
		case session.BlockToolCall:
			return "call " + evt.Name, string(evt.Input), true
		case session.BlockToolResult:
			label = "result"
			if evt.IsError {
				label = "error result"
			}
			return label, string(evt.Content), true
		default:
			return string(evt.Kind), evt.Text, true
		}
	case session.Notice:
		return "notice " + string(evt.Kind), evt.Text, true
	}
	return "", "", false
}

// remember keeps a finished block or notice for recent, dropping the oldest past the window.
func (w *stepWatch) remember(at time.Time, label, body string) {
	w.lines = append(w.lines, watchLine{at: at, text: label + ": " + watchCut(body)})
	if len(w.lines) > watchRecentLen {
		w.lines = w.lines[len(w.lines)-watchRecentLen:]
	}
}

// watchCut returns the first watchCutBytes bytes of s, backed off to a rune boundary.
func watchCut(text string) string {
	if len(text) <= watchCutBytes {
		return text
	}
	n := watchCutBytes
	for n > 0 && !utf8.RuneStart(text[n]) {
		n--
	}
	return text[:n]
}

// due returns the backstop that has tripped at a clock reading, the highest first: overtime, tool_stuck,
// silent, periodic. It returns false while a turn is not running, while a trip awaits its apply, while the holder's
// attach wait lasts, and before the wait a failed monitor call set has passed. A nudge that interrupted the turn leaves
// the other backstops running and turns off the periodic one.
func (w *stepWatch) due(at time.Time) (watchTrip, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.advance(at)
	if w.pending || !w.running || w.hold != nil || at.Before(w.retryAt) {
		return watchTrip{}, false
	}
	var trip watchTrip
	switch id, ok := w.stuckCall(at); {
	case w.model >= w.overAt:
		trip = watchTrip{
			Kind: watchTripOvertime,
			Why: fmt.Sprintf("The step has used %s of model time, and the watch asks at each %s of it, its model-time "+
				"limit; decide whether it is progressing, looping, or wedged.", w.model.Round(time.Second), w.limit),
		}
	case ok:
		trip = watchTrip{
			Kind: watchTripToolStuck,
			Why: fmt.Sprintf(
				"A tool call has run for %s; decide whether it is a long command or stuck.",
				at.Sub(w.calls[id].at).Round(time.Minute),
			),
			ToolUseID: id,
		}
	case w.silence >= w.silentAt:
		trip = watchTrip{
			Kind: watchTripSilent,
			Why: fmt.Sprintf("The step has produced no event for %s of model time; decide whether it is working "+
				"or stuck.", w.silence.Round(time.Second)),
		}
	case w.check >= watchPeriod && !w.nudging:
		trip = watchTrip{
			Kind: watchTripPeriodic,
			Why:  "Five minutes of turn time have passed since the last check; decide whether the step is progressing, looping, or wedged.",
		}
	default:
		return watchTrip{}, false
	}
	trip.Turn = w.turn
	w.pending = true
	return trip, true
}

// next returns the earliest clock reading, at or after at, at which due could return a trip if no further event came,
// and false when none could: while no turn runs, or while a trip awaits its apply. It reads the counters due reads once
// advance has credited the time up to at. Overtime and silence count only while no main-conversation call is open, so
// they are due then only when they are already reached. No reading is before the wait a failed monitor call set. While
// the holder's attach wait lasts, the only moment is the next end of a silent span of it, whether or not a turn runs (see
// holderNext).
func (w *stepWatch) next(at time.Time) (time.Time, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.advance(at)
	if w.hold != nil {
		return w.holderNext(at), true
	}
	return w.tripNext(at)
}

// tripNext is next for the backstops, with the watch's lock held and advance already run to at. It returns false while no
// turn runs, or while a trip awaits its apply.
func (w *stepWatch) tripNext(at time.Time) (time.Time, bool) {
	if w.pending || !w.running {
		return time.Time{}, false
	}
	var best time.Time
	found := false
	earliest := func(moment time.Time) {
		if moment.Before(at) {
			moment = at
		}
		if !found || moment.Before(best) {
			best, found = moment, true
		}
	}
	idle := len(w.calls) == 0
	if idle || w.model >= w.overAt {
		earliest(at.Add(w.overAt - w.model))
	}
	if idle || w.silence >= w.silentAt {
		earliest(at.Add(w.silentAt - w.silence))
	}
	if !w.nudging {
		earliest(at.Add(watchPeriod - w.check))
	}
	for _, call := range w.calls {
		earliest(call.from.Add(watchToolStuck))
	}
	if found && best.Before(w.retryAt) {
		best = w.retryAt
	}
	return best, found
}

// stuckCall returns the open call that has run watchToolStuck past its clock's start at a clock reading, the
// earliest-started first, and false when no call has.
func (w *stepWatch) stuckCall(at time.Time) (string, bool) {
	best := ""
	found := false
	for id, call := range w.calls {
		if at.Sub(call.from) < watchToolStuck {
			continue
		}
		if !found || call.at.Before(w.calls[best].at) {
			best, found = id, true
		}
	}
	return best, found
}

// apply returns the action for a monitor verdict on a trip, and ends the wait of any failed call before it. Every apply
// restarts the periodic count. A trip whose turn is no longer running, or whose tool call has closed, acts as none. A
// looping or wedged verdict ends the step with that verdict when a nudge has landed and no verdict since has carried
// the step on, and otherwise calls for a nudge, which changes the watch only once it lands (see nudged). A progressing
// or long_command verdict carries the step on: it closes the open nudge and restarts the clock of the backstop that
// tripped, so the next overtime trip is one limit of model time on, the next silent trip ten minutes of silence on, and
// a stuck call, whose action is extend, trips again watchToolStuck on. An escalate verdict calls for watchEndEscalated at
// once, whatever turn or call the trip was about and whether or not a nudge is open, and the loop holds the step with it.
// Each verdict is kept with its doing line.
func (w *stepWatch) apply(at time.Time, trip watchTrip, verdict, doing string) watchAction {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.advance(at)
	w.pending = false
	w.check = 0
	w.retryAt, w.retryWait = time.Time{}, 0
	w.verdicts = append(w.verdicts, watchVerdictEntry{
		at: at, trip: string(trip.Kind), verdict: verdict, doing: doing,
	})
	if verdict == watchVerdictEscalate {
		return watchAction{Kind: watchActEnd, End: watchEndEscalated}
	}
	if !w.running || trip.Turn != w.turn {
		return watchAction{Kind: watchActNone}
	}
	call, open := w.calls[trip.ToolUseID]
	if trip.Kind == watchTripToolStuck && !open {
		return watchAction{Kind: watchActNone}
	}
	if verdict == watchVerdictLooping || verdict == watchVerdictWedged {
		if w.nudgeOpen {
			return watchAction{Kind: watchActEnd, End: watchEnd(verdict)}
		}
		return watchAction{Kind: watchActNudge}
	}
	w.nudgeOpen = false
	switch trip.Kind {
	case watchTripOvertime:
		w.overAt = w.model + w.limit
	case watchTripSilent:
		w.silentAt = w.silence + watchSilence
	case watchTripToolStuck:
		call.from = at
		return watchAction{Kind: watchActExtend}
	case watchTripPeriodic:
	}
	return watchAction{Kind: watchActNone}
}

// failed records a monitor call for the trip due before at that gave no verdict. The watch asks again once its wait has
// passed: watchRetryFirst after a first failure, then twice the last wait, up to watchRetryMost. The trip's backstop
// keeps its count, so the trip is due again then unless the step has moved on.
func (w *stepWatch) failed(at time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.advance(at)
	w.pending = false
	w.retryWait = min(max(watchRetryGrowth*w.retryWait, watchRetryFirst), watchRetryMost)
	w.retryAt = at.Add(w.retryWait)
}

// nudged records the nudge that apply called for on trip, with verdict and doing, once its interrupt has landed at a
// clock reading. The nudge is open until a verdict carries the step on. It restarts the silence count, each open call's
// clock and, for an overtime trip, the overtime count, and turns off the periodic check until the next turn begins.
func (w *stepWatch) nudged(at time.Time, trip watchTrip, verdict, doing string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.advance(at)
	w.nudges = append(w.nudges, watchNudge{at: at, trip: string(trip.Kind), verdict: verdict, doing: doing})
	w.nudgeOpen = true
	w.nudging = true
	w.silentAt = w.silence + watchSilence
	for _, call := range w.calls {
		call.from = at
	}
	if trip.Kind == watchTripOvertime {
		w.overAt = w.model + w.limit
	}
}

// nudgeLog renders the nudges that landed, oldest first, one per line with its age at a clock reading, then a line that
// says what a looping or wedged verdict does now. A step never nudged has one line that says so.
func (w *stepWatch) nudgeLog(at time.Time) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out strings.Builder
	for _, nudge := range w.nudges {
		age := max(at.Sub(nudge.at), 0)
		fmt.Fprintf(&out, "%s ago: a %s trip judged %s; the step was interrupted and told it was doing %q, and to "+
			"continue where it stopped or return if finished.\n", age.Round(time.Second), nudge.trip, nudge.verdict,
			nudge.doing)
	}
	switch {
	case len(w.nudges) == 0:
		out.WriteString("The step has not been nudged. A looping or wedged verdict nudges it.")
	case w.nudgeOpen:
		out.WriteString(
			"No verdict since the last nudge has said the step carries on. A looping or wedged verdict ends it.",
		)
	default:
		out.WriteString(
			"A verdict since the last nudge said the step carries on. A looping or wedged verdict nudges it again.",
		)
	}
	return out.String()
}

// verdictLog renders the verdicts the monitor gave on this step, so a monitor asked again sees what it judged before:
// how many it gave of each kind, then the newest watchVerdictsLen, oldest first, one per line with its age at a clock
// reading, the trip it judged and the doing line it gave. A step with none has one line that says so.
func (w *stepWatch) verdictLog(at time.Time) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.verdicts) == 0 {
		return "The monitor has given no verdict on this step."
	}
	counts := map[string]int{}
	for _, entry := range w.verdicts {
		counts[entry.verdict]++
	}
	var out strings.Builder
	fmt.Fprintf(&out, "%d verdicts on this step:", len(w.verdicts))
	for _, verdict := range []string{
		watchVerdictProgressing, watchVerdictLongCommand, watchVerdictLooping, watchVerdictWedged, watchVerdictEscalate,
	} {
		if counts[verdict] > 0 {
			fmt.Fprintf(&out, " %d %s", counts[verdict], verdict)
		}
	}
	out.WriteString(".\n")
	for _, entry := range w.verdicts[max(len(w.verdicts)-watchVerdictsLen, 0):] {
		fmt.Fprintf(&out, "%s ago: a %s trip judged %s; it was doing %q.\n",
			max(at.Sub(entry.at), 0).Round(time.Second), entry.trip, entry.verdict, entry.doing)
	}
	return strings.TrimSuffix(out.String(), "\n")
}

// toolLog renders the main-conversation tool calls that ran past watchToolLong at a clock reading: first those that ended,
// oldest first, each with its duration and how it ended, then those still open past the limit, earliest-started first,
// each with the time it has run so far. A step with none has one line that says so.
func (w *stepWatch) toolLog(at time.Time) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out strings.Builder
	for _, run := range w.tools {
		fmt.Fprintf(&out, "%s ran %s: %s.\n", run.label, run.duration.Round(time.Second), run.end)
	}
	for _, id := range w.openIDs() {
		call := w.calls[id]
		running := at.Sub(call.at)
		if running <= watchToolLong {
			continue
		}
		fmt.Fprintf(&out, "%s has run %s: %s.\n", watchToolLabel(call), running.Round(time.Second), watchToolRunning)
	}
	if out.Len() == 0 {
		return fmt.Sprintf("No main-conversation tool call has run past %s.", watchToolLong)
	}
	return strings.TrimSuffix(out.String(), "\n")
}

// longBashCalls returns the open main-conversation Bash calls that have run past watchToolLong at a clock reading,
// earliest-started first.
func (w *stepWatch) longBashCalls(at time.Time) []watchBashCall {
	w.mu.Lock()
	defer w.mu.Unlock()
	var calls []watchBashCall
	for _, id := range w.openIDs() {
		call := w.calls[id]
		ran := at.Sub(call.at)
		if call.name != implementerBashTool || ran <= watchToolLong {
			continue
		}
		calls = append(calls, watchBashCall{ran: ran, input: call.input})
	}
	return calls
}

// modelTime returns the model time the step has used, as of the last reading.
func (w *stepWatch) modelTime() time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.model
}

// overtimeDue returns the model time the next overtime trip is due at, or, while one is tripped and no verdict has
// come, the one it tripped at.
func (w *stepWatch) overtimeDue() time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.overAt
}

// nudgeIsOpen reports whether a nudge has landed with no verdict since that carried the step on.
func (w *stepWatch) nudgeIsOpen() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.nudgeOpen
}

// restore sets the watch's state for a re-adopted step: whether a nudge is open, whether a turn is running, and whether a
// nudge is interrupting that turn.
func (w *stepWatch) restore(nudgeOpen, running, nudging bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.nudgeOpen = nudgeOpen
	w.running = running
	w.nudging = nudging
}

// holderWait records the attach wait of the step's holder as its follow reports it at a clock reading. A wait that starts
// holds the watch: no trip is due and no monitor is asked until it ends (see due), and its silent spans count from its
// start. A wait that ends counts afresh from that reading: the silence and turn time restart, and each open call's clock
// with them. Model time is kept, since it is all the model time the step has used.
func (w *stepWatch) holderWait(at time.Time, wait hostexec.AttachWait) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.advance(at)
	switch {
	case !wait.Waiting && w.hold != nil:
		w.hold = nil
		w.silence, w.silentAt, w.check = 0, watchSilence, 0
		for _, call := range w.calls {
			call.from = at
		}
	case wait.Waiting && (w.hold == nil || !w.hold.since.Equal(wait.Since)):
		w.hold = &holderWatch{since: wait.Since}
	}
}

// holderPassed returns the silent span of the holder's attach wait that a clock reading has passed and whose wake is not
// stored yet, and false when none has. A span ends watchSilence after the wait's start, and each later one watchSilence
// after the last. A reading that passes several spans passes the latest of them, so one wake stands for the spans passed.
func (w *stepWatch) holderPassed(at time.Time) (holderSpan, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.hold == nil {
		return holderSpan{}, false
	}
	spans := holderSpans(at, w.hold.since)
	if spans <= w.hold.spans {
		return holderSpan{}, false
	}
	return holderSpan{
		since: w.hold.since, spans: spans, due: w.hold.since.Add(time.Duration(spans) * watchSilence),
	}, true
}

// holderWoke records that the wake of span is stored, so the next span the holder's wait passes is the one after it.
func (w *stepWatch) holderWoke(span holderSpan) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.hold != nil && w.hold.since.Equal(span.since) {
		w.hold.spans = span.spans
	}
}

// holderNext returns the moment at or after at at which the holder's attach wait next passes a silent span: the end of the next
// span, or at when that span has already passed. The caller holds the watch's lock.
func (w *stepWatch) holderNext(at time.Time) time.Time {
	next := w.hold.since.Add(time.Duration(w.hold.spans+1) * watchSilence)
	if next.Before(at) {
		return at
	}
	return next
}

// holderSpans returns the whole silent spans of watchSilence from since to at, zero when at is not past since.
func holderSpans(at, since time.Time) int {
	if !at.After(since) {
		return 0
	}
	return int(at.Sub(since) / watchSilence)
}

// seed keeps blocks, the finished blocks a re-adopted step's session stored before the restart, oldest first, as the
// recent lines the monitor is shown, each at the time it was stored. Notices are not stored, so none is seeded. It also
// keeps, from verdicts, the step's stored verdicts in order, each monitor verdict whose nudge landed, as the nudges the
// monitor is shown, each at the second it was stored.
func (w *stepWatch) seed(blocks []store.StepBlock, verdicts []store.StepVerdict) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, stored := range blocks {
		block := stored.Block
		label, body, _ := watchRecord(session.Block{
			Kind: session.BlockKind(block.Kind), Role: block.Role, MessageID: block.MessageID,
			ParentToolUseID: block.ParentToolUseID, Text: block.Text, ToolUseID: block.ToolUseID, Name: block.Name,
			Input: json.RawMessage(block.Input), Content: json.RawMessage(block.Content), IsError: block.IsError,
		})
		w.remember(stored.At, label, body)
	}
	for _, verdict := range verdicts {
		if verdict.Kind == watchLoopKind && verdict.Verdict != "" {
			w.verdicts = append(w.verdicts, watchVerdictEntry{
				at: time.Unix(verdict.At, 0), trip: verdict.Trip, verdict: verdict.Verdict, doing: verdict.Detail,
			})
		}
		if verdict.Kind != watchLoopKind || verdict.Action != string(watchActNudge) {
			continue
		}
		w.nudges = append(w.nudges, watchNudge{
			at: time.Unix(verdict.At, 0), trip: verdict.Trip, verdict: verdict.Verdict, doing: verdict.Detail,
		})
	}
}

// recent renders the kept blocks and notices, oldest first, one per line, each with its age at a clock
// reading.
func (w *stepWatch) recent(at time.Time) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out strings.Builder
	for i, line := range w.lines {
		if i > 0 {
			out.WriteByte('\n')
		}
		age := max(at.Sub(line.at), 0)
		fmt.Fprintf(&out, "%s ago %s", age.Round(time.Second), line.text)
	}
	return out.String()
}
