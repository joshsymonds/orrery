package enginehost

import (
	"encoding/json"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/engine/session"
)

const (
	// watchToolStuck is the counted time a main-conversation tool call runs before the session is told of it.
	watchToolStuck = 5 * time.Minute
	// watchCutBytes is the bytes a call's label keeps of its text.
	watchCutBytes = 300
)

// How a main-conversation tool call ended: it succeeded, failed, or was interrupted when its turn ended.
const (
	watchToolSucceeded   = "succeeded"
	watchToolFailed      = "failed"
	watchToolInterrupted = "interrupted"
)

// openCall is a main-conversation tool call that is open, as the call tracker keeps it: its tool use id, tool name and
// input (empty until the call's block has finished) and its start. counted is the time it has run before its latest
// pause, and runFrom is the reading it has run from since, its start or its resume.
type openCall struct {
	id      string
	name    string
	action  session.ToolAction
	input   string
	started time.Time
	counted time.Duration
	runFrom time.Time
	paused  bool
}

// callRun is a main-conversation tool call that has ended: its tool use id, tool name, blocking label, start, counted
// time and how it ended (watchToolSucceeded, watchToolFailed or watchToolInterrupted).
type callRun struct {
	id      string
	tool    string
	label   string
	start   time.Time
	counted time.Duration
	end     string
}

// callTurn is a turn a call tracker has ended: its blocked time, its longest call, and the calls that ending the turn
// interrupted, the earliest-started first.
type callTurn struct {
	blocked     time.Duration
	longest     callRun
	interrupted []callRun
}

// callTracker keeps the main-conversation tool calls a step has open, and for the turn, its blocked time and its longest
// call. Blocked time is wall time in which at least one open call is not paused, so calls open together count once. A
// call's counted time is the time it runs and is not paused. A call whose ParentToolUseID is set, a sub-agent's, is
// ignored. The clock is passed in: every method takes the reading it is at, and none reads the clock. It is not safe for
// concurrent use; its owner holds its lock.
type callTracker struct {
	last    time.Time            // the reading the counters are current to
	calls   map[string]*openCall // the open calls, by tool use id
	blocked time.Duration        // the turn's blocked time so far
	longest *callRun             // the turn's longest call so far, nil until a call has ended
	had     bool                 // the turn has had a main-conversation call
}

// newCallTracker returns the tracker of a step whose clock reads at at, with no call open.
func newCallTracker(at time.Time) callTracker {
	return callTracker{last: at, calls: map[string]*openCall{}}
}

// advance credits the wall time since the last reading to the turn's blocked time when at least one open call is not
// paused. Each method that changes a call or the counters runs it first, so the calls it credits are those open over the
// time since the last reading.
func (t *callTracker) advance(at time.Time) {
	if !at.After(t.last) {
		return
	}
	elapsed := at.Sub(t.last)
	t.last = at
	for _, call := range t.calls {
		if !call.paused {
			t.blocked += elapsed
			return
		}
	}
}

// start opens a call with its driver-supplied action and the name shown in the transcript.
func (t *callTracker) start(at time.Time, event session.ToolCallStarted) {
	t.startAt(at, at, event)
}

// startAt opens the call that started at started, which is at or before the reading at. A re-adopted call keeps its
// stored start, and counts from it. Blocked time is credited from the later of started and the tracker's last reading,
// since the tracker has no reading before that. A call whose parent is set, a sub-agent's, is ignored.
func (t *callTracker) startAt(at, started time.Time, event session.ToolCallStarted) {
	if event.ParentToolUseID != "" {
		return
	}
	t.advance(started)
	if t.calls == nil {
		t.calls = map[string]*openCall{}
	}
	t.calls[event.ToolUseID] = &openCall{
		id: event.ToolUseID, name: event.Name, action: event.Action, started: started, runFrom: started,
	}
	t.had = true
	t.advance(at)
}

// input sets the input of the open call id at the reading at. A call that is not open, or whose parent is set, is left
// alone.
func (t *callTracker) input(at time.Time, id, parent, input string) {
	t.advance(at)
	if parent != "" {
		return
	}
	if call, open := t.calls[id]; open {
		call.input = input
	}
}

// finish ends the open call id at the reading at, succeeded, or failed when isError. It returns the call as it ended and
// true, or false when no open call has id or when parent is set.
func (t *callTracker) finish(at time.Time, id, parent string, isError bool) (callRun, bool) {
	t.advance(at)
	call, open := t.calls[id]
	if parent != "" || !open {
		return callRun{}, false
	}
	delete(t.calls, id)
	end := watchToolSucceeded
	if isError {
		end = watchToolFailed
	}
	return t.close(at, *call, end), true
}

// endTurn ends the turn at the reading at. Every open call is interrupted, the earliest-started first, and the turn's
// blocked time, its longest call and the calls the end interrupted are returned with true when the turn had a
// main-conversation call. Otherwise it returns false. Either way the tracker is reset for the next turn.
func (t *callTracker) endTurn(at time.Time) (callTurn, bool) {
	t.advance(at)
	var turn callTurn
	for _, call := range t.open() {
		turn.interrupted = append(turn.interrupted, t.close(at, call, watchToolInterrupted))
	}
	had := t.had
	if had {
		turn.blocked, turn.longest = t.blocked, *t.longest
	}
	clear(t.calls)
	t.blocked, t.longest, t.had = 0, nil, false
	return turn, had
}

// close returns call as it ends at the reading at, with how it ended. It becomes the turn's longest call when its counted
// time is the most so far.
func (t *callTracker) close(at time.Time, call openCall, end string) callRun {
	counted := call.counted
	if !call.paused {
		counted += at.Sub(call.runFrom)
	}
	run := callRun{
		id: call.id, tool: call.name, label: callLabel(call), start: call.started,
		counted: counted, end: end,
	}
	if t.longest == nil || run.counted > t.longest.counted {
		t.longest = &run
	}
	return run
}

// pause pauses the open call id at the reading at. Its time from then is neither blocked time nor counted, until it
// resumes. A call that is not open, or is paused already, is left alone.
func (t *callTracker) pause(at time.Time, id string) {
	t.advance(at)
	call, open := t.calls[id]
	if !open || call.paused {
		return
	}
	call.counted += at.Sub(call.runFrom)
	call.paused = true
}

// resume resumes the paused call id at the reading at, and it counts on from then. A call that is not open, or is not
// paused, is left alone.
func (t *callTracker) resume(at time.Time, id string) {
	t.advance(at)
	call, open := t.calls[id]
	if !open || !call.paused {
		return
	}
	call.runFrom = at
	call.paused = false
}

// counted returns the counted time of the open call id at the reading at, and whether it is paused. The last result is
// false when no open call has id.
func (t *callTracker) counted(at time.Time, id string) (time.Duration, bool, bool) {
	call, open := t.calls[id]
	if !open {
		return 0, false, false
	}
	counted := call.counted
	if !call.paused {
		counted += at.Sub(call.runFrom)
	}
	return counted, call.paused, true
}

// open returns the open calls, the earliest-started first.
func (t *callTracker) open() []openCall {
	calls := make([]openCall, 0, len(t.calls))
	for _, call := range t.calls {
		calls = append(calls, *call)
	}
	slices.SortFunc(calls, func(a, b openCall) int { return a.started.Compare(b.started) })
	return calls
}

// callLabel names a call by what it blocks the turn on: its command for a shell action, else the
// input's description when it has one, else the whole input, cut to watchCutBytes.
func callLabel(call openCall) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(call.input), &fields) == nil {
		if call.action.IsCommand(call.name) {
			if command := stringField(fields, "command"); command != "" {
				return watchCut(command)
			}
		}
		if description := stringField(fields, "description"); description != "" {
			return watchCut(description)
		}
	}
	return watchCut(call.input)
}

// stringField returns the string field name of an input's fields, or "" when it has none or it is not a string.
func stringField(fields map[string]json.RawMessage, name string) string {
	raw, ok := fields[name]
	if !ok {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return ""
	}
	return text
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
