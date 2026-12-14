package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// watchLoopDoing is the doing line the first canned monitor reply of most tests carries.
const watchLoopDoing = "rerunning the same grep"

// watchLoopModelLimit is a model-time limit no test reaches unless it means to.
const watchLoopModelLimit = 60 * time.Minute

// watchLoopClock is the injected clock a watch loop test drives. It reads what the test last set. onSet, when set, is
// called with each reading the test sets, once the clock reads it.
type watchLoopClock struct {
	mu    sync.Mutex
	at    time.Time
	onSet func(at time.Time)
}

// now returns the clock's reading.
func (c *watchLoopClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

// set moves the clock to d after watchEpoch, and then calls onSet with the new reading when it is set.
func (c *watchLoopClock) set(d time.Duration) {
	c.mu.Lock()
	c.at = watchAt(d)
	at := c.at
	c.mu.Unlock()
	if c.onSet != nil {
		c.onSet(at)
	}
}

// watchLoopReply is one canned reply of a watchLoopHaiku: a structured output, or an error when err is set.
type watchLoopReply struct {
	raw json.RawMessage
	err error
}

// watchLoopVerdict is a canned monitor reply with verdict and doing.
func watchLoopVerdict(verdict, doing string) watchLoopReply {
	return watchLoopReply{raw: json.RawMessage(fmt.Sprintf(`{"verdict":%q,"doing":%q}`, verdict, doing))}
}

// watchLoopFailure is a canned reply of a failed call.
func watchLoopFailure() watchLoopReply {
	return watchLoopReply{err: errors.New("haiku: claude run failed")}
}

// watchLoopHaiku answers each call with the next canned reply and records each call's schema and input. A call past its
// replies fails.
type watchLoopHaiku struct {
	mu      sync.Mutex
	replies []watchLoopReply
	schemas []string
	inputs  []string
}

func (h *watchLoopHaiku) Call(_ context.Context, schema, input string) (json.RawMessage, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.schemas = append(h.schemas, schema)
	h.inputs = append(h.inputs, input)
	if len(h.replies) == 0 {
		return nil, errors.New("watchLoopHaiku: no canned reply left")
	}
	reply := h.replies[0]
	h.replies = h.replies[1:]
	return reply.raw, reply.err
}

// recordedInputs returns a copy of the inputs the calls were made with.
func (h *watchLoopHaiku) recordedInputs() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.inputs...)
}

// recorded returns a copy of the schemas the calls were made with.
func (h *watchLoopHaiku) recorded() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.schemas...)
}

// watchLoopFixture is a stepRun over a real store and writer, with a step row, a clock the test sets and the fake
// deadline timers the test fires. Its run is started by newWatchLoopFixture and stops when the test ends.
type watchLoopFixture struct {
	run      *stepRun
	store    *store.Store
	sessions *stepLoopSessions
	clock    *watchLoopClock
	timers   *stepDeadlineTimers
	done     chan struct{}
}

// newWatchLoopFixture returns a started fixture whose run calls caller for monitor verdicts (nil for none), drives
// sessions, and allows the step modelLimit of model time.
func newWatchLoopFixture(t *testing.T, caller haikuCaller, sessions *stepLoopSessions,
	modelLimit time.Duration) *watchLoopFixture {
	t.Helper()
	return newWatchLoopFixtureOf(t, caller, sessions, modelLimit, "")
}

// newWatchLoopFixtureOf returns the fixture newWatchLoopFixture returns, with its step row stored under epic, none
// when it is empty.
func newWatchLoopFixtureOf(t *testing.T, caller haikuCaller, sessions *stepLoopSessions,
	modelLimit time.Duration, epic string) *watchLoopFixture {
	t.Helper()
	return newWatchLoopFixtureCalled(t, caller, sessions, modelLimit, epic, "")
}

// newWatchLoopFixtureCalled returns the fixture newWatchLoopFixtureOf returns, with its step row started by the engine
// session callerID, none when it is empty. The session's row is added with the step.
func newWatchLoopFixtureCalled(t *testing.T, caller haikuCaller, sessions *stepLoopSessions,
	modelLimit time.Duration, epic, callerID string) *watchLoopFixture {
	t.Helper()
	s, _ := openStore(t)
	ops := []store.EngineOp{store.EngineAdd{ID: stepLoopID, Dir: "/work", State: "working", Kind: store.KindStep}}
	add := store.StepAdd{
		ID: stepLoopID, Agent: "implementer", Prompt: "do it", Schema: stepLoopSchema, Workspace: "/ws",
		Revision: "abc123", Worktree: "/wt", DoneValue: stepLoopDone, Epic: epic,
	}
	if callerID != "" {
		ops = append(ops, store.EngineAdd{ID: callerID, Dir: "/work", State: "working", Kind: store.KindStep})
		add.Caller = store.EpicCaller{Session: callerID}
	}
	if err := s.ApplyEngine(t.Context(), append(ops, add), time.Unix(1, 0)); err != nil {
		t.Fatalf("add step row: %v", err)
	}
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	sessions.writer = writer
	f := &watchLoopFixture{
		store:    s,
		sessions: sessions,
		clock:    &watchLoopClock{at: watchEpoch()},
		timers:   &stepDeadlineTimers{},
		done:     make(chan struct{}),
	}
	f.run = newStepRun(stepRunConfig{
		id: stepLoopID, schema: stepLoopSchema, doneValue: stepLoopDone, sessions: sessions, store: s, writer: writer,
		logger: slog.New(slog.DiscardHandler), now: f.clock.now, modelLimit: modelLimit, haiku: caller,
		newTimer: f.timers.newTimer, host: hostexec.NewLocal(),
	})
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go func() {
		defer close(f.done)
		f.run.run(ctx)
	}()
	return f
}

// event hands ev to the watch at d after watchEpoch.
func (f *watchLoopFixture) event(d time.Duration, ev session.Event) {
	f.clock.set(d)
	f.run.Event(ev)
}

// turnEnd ends the running turn at d as the session does: its event first, then its return.
func (f *watchLoopFixture) turnEnd(d time.Duration, ended session.TurnEnded) {
	f.event(d, ended)
	f.run.Return(ended)
}

// tick sets the clock to d and fires the run's armed deadline at it. The run has settled first, so the timer fired is
// the one its events leave armed. It fires nothing when no deadline is armed, as a run with no check due has none. The
// fire returns once the run has taken it, and the run handles it completely before it takes another hand-off.
func (f *watchLoopFixture) tick(t *testing.T, d time.Duration) {
	t.Helper()
	f.clock.set(d)
	stepDeadlineSettle(t, f.run)
	f.timers.fire(f.clock.now())
}

// row returns the step row the fixture's store holds.
func (f *watchLoopFixture) row(t *testing.T) store.StepRow {
	t.Helper()
	row, err := f.store.Step(t.Context(), stepLoopID)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	return row
}

// waitVerdicts returns the step's verdicts once there are at least n.
func (f *watchLoopFixture) waitVerdicts(t *testing.T, n int) []store.StepVerdict {
	t.Helper()
	var verdicts []store.StepVerdict
	watchLoopWait(t, f.done, fmt.Sprintf("%d verdicts", n), func() bool {
		verdicts = f.row(t).Verdicts
		return len(verdicts) >= n
	})
	return verdicts
}

// waitContinue returns the text of the first Continue once one has been called.
func (f *watchLoopFixture) waitContinue(t *testing.T) string {
	t.Helper()
	var texts []string
	watchLoopWait(t, f.done, "a continue", func() bool {
		texts = f.sessions.continuedTexts()
		return len(texts) > 0
	})
	return texts[0]
}

// waitEnd waits for the run to return and returns the step row.
func (f *watchLoopFixture) waitEnd(t *testing.T) store.StepRow {
	t.Helper()
	waitRunEnd(t, f.done)
	return f.row(t)
}

// watchLoopWait polls ok until it returns true. It has no deadline of its own, and fails at once if ended, the end of
// the run whose work ok waits for, closes first.
func watchLoopWait(t *testing.T, ended <-chan struct{}, what string, ok func() bool) {
	t.Helper()
	waittest.Until(t, ended, what, ok)
}

// watchLoopWantVerdict asserts that got is the stored monitor verdict for trip with the given verdict, doing line and
// action. wantErr says whether the call failed: its verdict and doing line are then empty and its error is set.
func watchLoopWantVerdict(t *testing.T, got store.StepVerdict, trip watchTripKind, verdict, doing string,
	wantErr bool, action string) {
	t.Helper()
	if wantErr && got.Error == "" {
		t.Fatalf("verdict %+v has no error, want the failed call's", got)
	}
	if !wantErr && got.Error != "" {
		t.Fatalf("verdict %+v has error %q, want none", got, got.Error)
	}
	got.At, got.Error = 0, ""
	want := store.StepVerdict{Kind: "monitor", Trip: string(trip), Verdict: verdict, Detail: doing, Action: action}
	if got != want {
		t.Fatalf("verdict = %+v, want %+v", got, want)
	}
}

// watchLoopWantContains asserts that text contains each of parts.
func watchLoopWantContains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Fatalf("text %q does not contain %q", text, part)
		}
	}
}

func TestWatchLoopLoopingNudgesThenEndsLooping(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{
		watchLoopVerdict(watchVerdictLooping, watchLoopDoing),
		watchLoopVerdict(watchVerdictLooping, "still rerunning the grep"),
	}}
	sessions := &stepLoopSessions{}
	f := newWatchLoopFixture(t, haiku, sessions, watchLoopModelLimit)
	f.event(0, session.Started{})

	f.tick(t, 5*time.Minute)
	verdicts := f.waitVerdicts(t, 1)
	watchLoopWantVerdict(t, verdicts[0], watchTripPeriodic, watchVerdictLooping, watchLoopDoing, false, "nudge")
	if got := sessions.interruptedIDs(); len(got) != 1 {
		t.Fatalf("interrupts = %d, want 1 for the first looping verdict", len(got))
	}

	f.turnEnd(5*time.Minute, session.TurnEnded{IsError: true, Subtype: "error_during_execution"})
	text := f.waitContinue(t)
	watchLoopWantContains(
		t,
		text,
		"periodic",
		watchLoopDoing,
		"If the watch's next verdict still finds the step looping",
	)
	if row := f.row(t); row.Result != "" || len(row.Checks) != 0 {
		t.Fatalf("interrupted turn end was judged: result %q, checks %+v", row.Result, row.Checks)
	}

	f.event(5*time.Minute, session.Started{})
	f.tick(t, 10*time.Minute)
	verdicts = f.waitVerdicts(t, 2)
	watchLoopWantVerdict(t, verdicts[1], watchTripPeriodic, watchVerdictLooping, "still rerunning the grep",
		false, "end")

	row := f.waitEnd(t)
	if row.End != "looping" {
		t.Fatalf("end = %q, want looping", row.End)
	}
	watchLoopWantContains(t, row.Reason, "periodic")
	if row.Doing != "still rerunning the grep" {
		t.Fatalf("doing = %q, want the latest doing line", row.Doing)
	}
	if got := sessions.stoppedIDs(); len(got) != 1 {
		t.Fatalf("stops = %d, want 1", len(got))
	}
	if got := sessions.continuedTexts(); len(got) != 1 {
		t.Fatalf("continues = %d, want 1: the nudge only", len(got))
	}
	for i, schema := range haiku.recorded() {
		if schema != stepMonitorSchema {
			t.Fatalf("monitor call %d used schema %q, want the monitor schema", i, schema)
		}
	}
	inputs := haiku.recordedInputs()
	watchLoopWantContains(t, inputs[0], "<earlier_nudges>\nThe step has not been nudged.")
	// The second call is told of the first nudge: when it landed, what called for it and what it said, and that a
	// looping verdict now ends the step.
	watchLoopWantContains(t, inputs[1], "<earlier_nudges>\n5m0s ago: a periodic trip judged looping",
		`"`+watchLoopDoing+`"`, "A looping or wedged verdict ends it.")
}

func TestWatchLoopNonErrorTurnEndAfterNudgeIsARound(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{
		watchLoopVerdict(watchVerdictProgressing, "reading the diff"),
		watchLoopVerdict(watchVerdictWedged, "thinking"),
	}}
	sessions := &stepLoopSessions{}
	f := newWatchLoopFixture(t, haiku, sessions, watchLoopModelLimit)
	f.event(0, session.Started{})

	f.tick(t, 5*time.Minute)
	verdicts := f.waitVerdicts(t, 1)
	watchLoopWantVerdict(t, verdicts[0], watchTripPeriodic, watchVerdictProgressing, "reading the diff", false, "none")

	f.tick(t, 10*time.Minute)
	verdicts = f.waitVerdicts(t, 2)
	watchLoopWantVerdict(t, verdicts[1], watchTripSilent, watchVerdictWedged, "thinking", false, "nudge")

	f.turnEnd(10*time.Minute, session.TurnEnded{
		Subtype: "success", StructuredOutput: json.RawMessage(`{"status":"DONE"}`),
	})
	row := f.waitEnd(t)
	if row.End != stepLoopEndDone {
		t.Fatalf("end = %q, want done: the non-error turn end is a round", row.End)
	}
	if got := sessions.continuedTexts(); len(got) != 0 {
		t.Fatalf("continues = %q, want none: the nudge is dropped", got)
	}
	if len(row.Checks) != 1 {
		t.Fatalf("checks = %+v, want one schema check", row.Checks)
	}
	if check := row.Checks[0]; check.Round != 1 || check.Name != stepLoopSchemaName || !check.OK {
		t.Fatalf("check = %+v, want a passing schema check of round 1", check)
	}
}

// A progressing verdict on a silent trip leaves the step running: nothing interrupts it, and the next silent trip, ten
// more minutes of silence on, asks the monitor again.
func TestWatchLoopSilentProgressingKeepsStepRunning(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{
		watchLoopVerdict(watchVerdictProgressing, "thinking"),
		watchLoopVerdict(watchVerdictProgressing, "reading"),
		watchLoopVerdict(watchVerdictProgressing, "still thinking"),
	}}
	sessions := &stepLoopSessions{}
	f := newWatchLoopFixture(t, haiku, sessions, watchLoopModelLimit)
	f.event(0, session.Started{})

	f.tick(t, 10*time.Minute)
	verdicts := f.waitVerdicts(t, 1)
	watchLoopWantVerdict(t, verdicts[0], watchTripSilent, watchVerdictProgressing, "thinking", false, "none")
	stepDeadlineWantOpen(t, f)
	// The periodic check is next, five minutes after the verdict, and the silent trip ten minutes after it.
	stepDeadlineWantArmed(t, f.run, f.timers, watchPeriod)
	f.tick(t, 15*time.Minute)
	verdicts = f.waitVerdicts(t, 2)
	watchLoopWantVerdict(t, verdicts[1], watchTripPeriodic, watchVerdictProgressing, "reading", false, "none")

	f.tick(t, 20*time.Minute)
	verdicts = f.waitVerdicts(t, 3)
	watchLoopWantVerdict(t, verdicts[2], watchTripSilent, watchVerdictProgressing, "still thinking", false, "none")
	stepDeadlineWantOpen(t, f)
	if got := sessions.interruptedIDs(); len(got) != 0 {
		t.Fatalf("interrupts = %d, want none for progressing verdicts", len(got))
	}
	if got := sessions.continuedTexts(); len(got) != 0 {
		t.Fatalf("continues = %q, want none", got)
	}
}

// A long_command verdict extends a stuck call on each of its trips: a second long_command trip, five minutes after the
// first verdict, extends it again, and the step runs on with nothing sent.
func TestWatchLoopLongCommandExtendsOnEachTrip(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{
		watchLoopVerdict(watchVerdictLongCommand, "running the test suite"),
		watchLoopVerdict(watchVerdictLongCommand, "still running the test suite"),
	}}
	sessions := &stepLoopSessions{}
	f := newWatchLoopFixture(t, haiku, sessions, watchLoopModelLimit)
	f.event(0, session.Started{})
	f.event(0, session.ToolCallStarted{ToolUseID: watchToolID, Name: "Bash"})

	f.tick(t, 5*time.Minute)
	verdicts := f.waitVerdicts(t, 1)
	watchLoopWantVerdict(t, verdicts[0], watchTripToolStuck, watchVerdictLongCommand, "running the test suite",
		false, "extend")

	f.tick(t, 10*time.Minute)
	verdicts = f.waitVerdicts(t, 2)
	watchLoopWantVerdict(t, verdicts[1], watchTripToolStuck, watchVerdictLongCommand, "still running the test suite",
		false, "extend")
	stepDeadlineWantOpen(t, f)
	if got := sessions.interruptedIDs(); len(got) != 0 {
		t.Fatalf("interrupts = %d, want none for an extension", len(got))
	}
	if got := sessions.continuedTexts(); len(got) != 0 {
		t.Fatalf("continues = %q, want none for an extension", got)
	}
	watchLoopWantContains(t, haiku.recordedInputs()[1],
		"<earlier_verdicts>\n1 verdicts on this step: 1 long_command.\n")
	watchLoopWantContains(t, haiku.recordedInputs()[1],
		"a tool_stuck trip judged long_command; it was doing \"running the test suite\".")
}

// An overtime trip whose monitor call fails wakes the step's epic with the step, the model time it has used and the
// monitor's error, so a model is back in the loop while the monitor is down. The retry of that trip, which fails too,
// wakes nothing more.
func TestWatchLoopOvertimeWithTheMonitorDownWakesTheEpic(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{
		watchLoopFailure(), watchLoopFailure(), watchLoopFailure(), watchLoopFailure(), watchLoopFailure(),
	}}
	sessions := &stepLoopSessions{}
	f := newWatchLoopFixtureOf(t, haiku, sessions, 4*time.Minute, "acme-epic")
	f.event(0, session.Started{})

	f.tick(t, 4*time.Minute)
	verdicts := f.waitVerdicts(t, 1)
	watchLoopWantVerdict(t, verdicts[0], watchTripOvertime, "", "", true, "retry")
	// The step keeps generating while the monitor is down, so model time crosses several minutes between the retries:
	// each retry is of the one overtime trip, and none adds a trigger.
	at, wait := 4*time.Minute, watchRetryFirst
	for retry := 2; retry <= 5; retry++ {
		at += wait
		f.event(at-time.Second, session.Block{Kind: session.BlockText, Role: "assistant", Text: "still working"})
		f.tick(t, at)
		f.waitVerdicts(t, retry)
		wait *= watchRetryGrowth
	}
	stepDeadlineWantOpen(t, f)
	if at < 9*time.Minute {
		t.Fatalf("retries reached %s of model time, want several minutes past the trip", at)
	}

	triggers, err := f.store.TurnTriggers(t.Context(), "acme-epic", 0)
	if err != nil {
		t.Fatalf("TurnTriggers: %v", err)
	}
	if len(triggers) != 1 || triggers[0].ID != "monitor-down:"+stepLoopID+":240" {
		t.Fatalf("triggers = %+v, want one monitor-down trigger for the trip", triggers)
	}
	watchLoopWantContains(t, triggers[0].Cause, "step "+stepLoopID+" has used 4m0s of model time and its monitor "+
		"could not judge it at its overtime check: ")
}

// Overtime asks the monitor at the model-time limit, and a progressing verdict keeps the step running: the next overtime
// trip is one more limit of model time on, and asks again.
func TestWatchLoopOvertimeAsksTheMonitor(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{
		watchLoopVerdict(watchVerdictProgressing, "still going"),
		watchLoopVerdict(watchVerdictProgressing, "nearly done"),
	}}
	sessions := &stepLoopSessions{}
	f := newWatchLoopFixture(t, haiku, sessions, 4*time.Minute)
	f.event(0, session.Started{})

	f.tick(t, 4*time.Minute)
	verdicts := f.waitVerdicts(t, 1)
	watchLoopWantVerdict(t, verdicts[0], watchTripOvertime, watchVerdictProgressing, "still going", false, "none")
	stepDeadlineWantOpen(t, f)
	stepDeadlineWantArmed(t, f.run, f.timers, 4*time.Minute)

	f.event(7*time.Minute, session.Block{Kind: session.BlockText, Role: "assistant", Text: "working"})
	f.tick(t, 8*time.Minute)
	verdicts = f.waitVerdicts(t, 2)
	watchLoopWantVerdict(t, verdicts[1], watchTripOvertime, watchVerdictProgressing, "nearly done", false, "none")
	watchLoopWantContains(t, haiku.recordedInputs()[1], "8m0s of model time")
	stepDeadlineWantOpen(t, f)
	if got := sessions.interruptedIDs(); len(got) != 0 {
		t.Fatalf("interrupts = %d, want none for progressing verdicts", len(got))
	}
}

// A failed monitor call is stored with its error and the action retry, and leaves the step running. The run's deadline
// is the end of the wait, thirty seconds on, and the call there asks the monitor again, whose verdict is carried out.
func TestWatchLoopFailedCallIsAskedAgainAfterItsWait(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{
		watchLoopFailure(), watchLoopFailure(), watchLoopVerdict(watchVerdictProgressing, "thinking"),
	}}
	sessions := &stepLoopSessions{}
	f := newWatchLoopFixture(t, haiku, sessions, watchLoopModelLimit)
	f.event(0, session.Started{})

	f.tick(t, 10*time.Minute)
	verdicts := f.waitVerdicts(t, 1)
	watchLoopWantVerdict(t, verdicts[0], watchTripSilent, "", "", true, "retry")
	stepDeadlineWantOpen(t, f)
	stepDeadlineWantArmed(t, f.run, f.timers, watchRetryFirst)

	f.tick(t, 10*time.Minute+watchRetryFirst)
	verdicts = f.waitVerdicts(t, 2)
	watchLoopWantVerdict(t, verdicts[1], watchTripSilent, "", "", true, "retry")
	stepDeadlineWantArmed(t, f.run, f.timers, 2*watchRetryFirst)

	f.tick(t, 10*time.Minute+3*watchRetryFirst)
	verdicts = f.waitVerdicts(t, 3)
	watchLoopWantVerdict(t, verdicts[2], watchTripSilent, watchVerdictProgressing, "thinking", false, "none")
	stepDeadlineWantOpen(t, f)
	if got := sessions.interruptedIDs(); len(got) != 0 {
		t.Fatalf("interrupts = %d, want none", len(got))
	}
}

// A run with no Haiku caller has no monitor to ask: its trip is stored with the caller's error and the action retry, and
// the step runs on, asked again after the wait.
func TestWatchLoopNilCallerRetriesTheMonitor(t *testing.T) {
	t.Parallel()
	sessions := &stepLoopSessions{}
	f := newWatchLoopFixture(t, nil, sessions, watchLoopModelLimit)
	f.event(0, session.Started{})
	f.event(0, session.ToolCallStarted{ToolUseID: watchToolID, Name: "Bash"})

	f.tick(t, 5*time.Minute)
	verdicts := f.waitVerdicts(t, 1)
	watchLoopWantVerdict(t, verdicts[0], watchTripToolStuck, "", "", true, "retry")
	watchLoopWantContains(t, verdicts[0].Error, "no Haiku caller")
	stepDeadlineWantOpen(t, f)
	stepDeadlineWantArmed(t, f.run, f.timers, watchRetryFirst)
}

func TestWatchLoopFailedInterruptDropsNudge(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{watchLoopVerdict(watchVerdictWedged, "thinking")}}
	sessions := &stepLoopSessions{interruptErr: errors.New("interrupt refused")}
	f := newWatchLoopFixture(t, haiku, sessions, watchLoopModelLimit)
	f.event(0, session.Started{})

	f.tick(t, 10*time.Minute)
	verdicts := f.waitVerdicts(t, 1)
	watchLoopWantVerdict(t, verdicts[0], watchTripSilent, watchVerdictWedged, "thinking", false, "none")
	if got := sessions.interruptedIDs(); len(got) != 1 {
		t.Fatalf("interrupt attempts = %d, want 1", len(got))
	}

	f.turnEnd(10*time.Minute, session.TurnEnded{IsError: true, Subtype: "error_during_execution"})
	text := f.waitContinue(t)
	watchLoopWantContains(t, text, stepLoopTurnName+":")
	if strings.Contains(text, "watchdog") {
		t.Fatalf("continue %q carries the dropped nudge", text)
	}

	f.turnEnd(10*time.Minute, session.TurnEnded{
		Subtype: "success", StructuredOutput: json.RawMessage(`{"status":"DONE"}`),
	})
	if row := f.waitEnd(t); row.End != stepLoopEndDone {
		t.Fatalf("end = %q, want done", row.End)
	}
}

func TestWatchLoopFailedNudgeContinueEndsFailed(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{watchLoopVerdict(watchVerdictWedged, "thinking")}}
	sessions := &stepLoopSessions{continueErr: errors.New("continue refused")}
	f := newWatchLoopFixture(t, haiku, sessions, watchLoopModelLimit)
	f.event(0, session.Started{})

	f.tick(t, 10*time.Minute)
	f.waitVerdicts(t, 1)
	f.turnEnd(10*time.Minute, session.TurnEnded{IsError: true, Subtype: "error_during_execution"})
	row := f.waitEnd(t)
	if row.End != stepLoopEndFailed {
		t.Fatalf("end = %q, want failed", row.End)
	}
	watchLoopWantContains(t, row.Reason, "continue step")
}

func TestWatchLoopQuietTickMakesNoCall(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{}
	f := newWatchLoopFixture(t, haiku, &stepLoopSessions{}, watchLoopModelLimit)
	f.event(0, session.Started{})

	f.tick(t, time.Minute)
	f.turnEnd(time.Minute, session.TurnEnded{
		Subtype: "success", StructuredOutput: json.RawMessage(`{"status":"DONE"}`),
	})
	row := f.waitEnd(t)
	// The done return is judged by the same caller, so its one call is a judge call, not a monitor call.
	var monitors int
	for _, schema := range haiku.recorded() {
		if schema == stepMonitorSchema {
			monitors++
		}
	}
	if monitors != 0 {
		t.Fatalf("monitor calls = %d, want none before any trip", monitors)
	}
	for _, v := range row.Verdicts {
		if v.Kind == watchLoopKind {
			t.Fatalf("verdicts = %+v, want no monitor verdict", row.Verdicts)
		}
	}
	if row.End != stepLoopEndDone {
		t.Fatalf("end = %q, want done", row.End)
	}
}

// The turn end after a nudge's interrupt is no round: the next return is judged as round 1.
func TestWatchLoopInterruptedTurnEndIsNoRound(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{watchLoopVerdict(watchVerdictLooping, watchLoopDoing)}}
	sessions := &stepLoopSessions{}
	f := newWatchLoopFixture(t, haiku, sessions, watchLoopModelLimit)
	f.event(0, session.Started{})

	f.tick(t, 5*time.Minute)
	f.waitVerdicts(t, 1)
	f.turnEnd(5*time.Minute, session.TurnEnded{IsError: true, Subtype: "error_during_execution"})
	watchLoopWantContains(t, f.waitContinue(t), "watchdog")

	f.event(5*time.Minute, session.Started{})
	f.turnEnd(6*time.Minute, session.TurnEnded{
		Subtype: "success", StructuredOutput: json.RawMessage(`{"status":"DONE"}`),
	})
	row := f.waitEnd(t)
	if row.End != stepLoopEndDone {
		t.Fatalf("end = %q, want done", row.End)
	}
	if len(row.Checks) != 1 || row.Checks[0].Round != 1 {
		t.Fatalf("checks = %+v, want one check of round 1", row.Checks)
	}
}

// A non-error turn end after a nudge is a round and drops the nudge: a later error turn end is a round too, sent back
// for its checks, never continued with the nudge.
func TestWatchLoopNonErrorTurnEndDropsTheNudge(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{watchLoopVerdict(watchVerdictLooping, "thinking")}}
	sessions := &stepLoopSessions{}
	f := newWatchLoopFixture(t, haiku, sessions, watchLoopModelLimit)
	f.event(0, session.Started{})

	f.tick(t, 10*time.Minute)
	verdicts := f.waitVerdicts(t, 1)
	watchLoopWantVerdict(t, verdicts[0], watchTripSilent, watchVerdictLooping, "thinking", false, "nudge")

	f.turnEnd(10*time.Minute, session.TurnEnded{
		Subtype: "success", StructuredOutput: json.RawMessage(`{"status":1}`),
	})
	watchLoopWantContains(t, f.waitContinue(t), "schema:")
	f.turnEnd(11*time.Minute, session.TurnEnded{IsError: true, Subtype: "error_during_execution"})
	watchLoopWait(t, f.done, "a second continue", func() bool { return len(sessions.continuedTexts()) >= 2 })
	continued := sessions.continuedTexts()
	for i, text := range continued {
		if strings.Contains(text, "watchdog") {
			t.Fatalf("continue %d %q carries the dropped nudge", i, text)
		}
	}
	watchLoopWantContains(t, continued[0], "schema:")
	watchLoopWantContains(t, continued[1], stepLoopTurnName+":")
	watchLoopWait(t, f.done, "the second round's checks", func() bool {
		checks := f.row(t).Checks
		return len(checks) == 2 && checks[1].Round == 2
	})
}

// A nudge whose interrupt fails records no nudge and leaves the watch awake: the next silent trip in the same turn is
// judged as before, and its looping verdict tries the nudge again rather than ending the step.
func TestWatchLoopFailedInterruptKeepsWatching(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{
		watchLoopVerdict(watchVerdictLooping, "thinking"),
		watchLoopVerdict(watchVerdictLooping, "still thinking"),
	}}
	sessions := &stepLoopSessions{interruptErr: errors.New("interrupt refused")}
	f := newWatchLoopFixture(t, haiku, sessions, watchLoopModelLimit)
	f.event(0, session.Started{})

	f.tick(t, 10*time.Minute)
	f.waitVerdicts(t, 1)
	f.tick(t, 20*time.Minute)
	verdicts := f.waitVerdicts(t, 2)
	watchLoopWantVerdict(t, verdicts[1], watchTripSilent, watchVerdictLooping, "still thinking", false, "none")
	if got := sessions.interruptedIDs(); len(got) != 2 {
		t.Fatalf("interrupt attempts = %d, want 2", len(got))
	}
	stepDeadlineWantOpen(t, f)
}

// A landed silent nudge whose turn never ends is asked about again ten minutes of silence after the nudge, and a looping
// verdict then, with the nudge still open, ends the step looping.
func TestWatchLoopNudgedTurnSilentAgainEndsWithTheVerdict(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{
		watchLoopVerdict(watchVerdictLooping, "thinking"),
		watchLoopVerdict(watchVerdictLooping, "still thinking"),
	}}
	sessions := &stepLoopSessions{}
	f := newWatchLoopFixture(t, haiku, sessions, watchLoopModelLimit)
	f.event(0, session.Started{})

	f.tick(t, 10*time.Minute)
	verdicts := f.waitVerdicts(t, 1)
	watchLoopWantVerdict(t, verdicts[0], watchTripSilent, watchVerdictLooping, "thinking", false, "nudge")

	f.tick(t, 20*time.Minute)
	row := f.waitEnd(t)
	watchLoopWantVerdict(t, row.Verdicts[1], watchTripSilent, watchVerdictLooping, "still thinking", false, "end")
	if row.End != watchVerdictLooping {
		t.Fatalf("end = %q, want looping", row.End)
	}
	if got := sessions.interruptedIDs(); len(got) != 1 {
		t.Fatalf("interrupts = %d, want 1", len(got))
	}
}

// A landed nudge on a stuck tool call whose turn never ends restarts the call's clock at the nudge, so the call trips
// again five minutes after it. A progressing verdict then extends the call and keeps the step running.
func TestWatchLoopNudgedToolCallTripsAgainFromTheNudge(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{
		watchLoopVerdict(watchVerdictWedged, "stuck on the grep"),
		watchLoopVerdict(watchVerdictProgressing, "the grep is producing output"),
	}}
	sessions := &stepLoopSessions{}
	f := newWatchLoopFixture(t, haiku, sessions, watchLoopModelLimit)
	f.event(0, session.Started{})
	f.event(0, session.ToolCallStarted{ToolUseID: watchToolID, Name: "Bash"})

	f.tick(t, 5*time.Minute)
	verdicts := f.waitVerdicts(t, 1)
	watchLoopWantVerdict(t, verdicts[0], watchTripToolStuck, watchVerdictWedged, "stuck on the grep", false, "nudge")

	f.event(6*time.Minute, session.Block{Kind: session.BlockText, Role: "assistant", Text: "still waiting"})
	f.tick(t, 10*time.Minute)
	verdicts = f.waitVerdicts(t, 2)
	watchLoopWantVerdict(t, verdicts[1], watchTripToolStuck, watchVerdictProgressing, "the grep is producing output",
		false, "extend")
	stepDeadlineWantOpen(t, f)
	if got := sessions.interruptedIDs(); len(got) != 1 {
		t.Fatalf("interrupts = %d, want 1", len(got))
	}
}

// A landed nudge whose turn never ends leaves overtime running: at the model-time limit the monitor is asked, and its
// progressing verdict keeps the step running and closes the nudge.
func TestWatchLoopNudgedTurnOvertimeAsksTheMonitor(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{
		watchLoopVerdict(watchVerdictLooping, "thinking"),
		watchLoopVerdict(watchVerdictProgressing, "still going"),
	}}
	sessions := &stepLoopSessions{}
	f := newWatchLoopFixture(t, haiku, sessions, 20*time.Minute)
	f.event(0, session.Started{})

	f.tick(t, 10*time.Minute)
	verdicts := f.waitVerdicts(t, 1)
	watchLoopWantVerdict(t, verdicts[0], watchTripSilent, watchVerdictLooping, "thinking", false, "nudge")

	f.event(15*time.Minute, session.Block{Kind: session.BlockText, Role: "assistant", Text: "still thinking"})
	f.tick(t, 20*time.Minute)
	verdicts = f.waitVerdicts(t, 2)
	watchLoopWantVerdict(t, verdicts[1], watchTripOvertime, watchVerdictProgressing, "still going", false, "none")
	stepDeadlineWantOpen(t, f)
	if f.run.watch.nudgeIsOpen() {
		t.Fatal("the nudge is still open after a progressing verdict")
	}
	if got := sessions.interruptedIDs(); len(got) != 1 {
		t.Fatalf("interrupts = %d, want 1", len(got))
	}
}

// A nudge on a stuck tool call whose interrupt fails leaves the call's clock alone: the call is still past its limit,
// so the next tick trips tool_stuck again and tries the nudge again.
func TestWatchLoopFailedInterruptKeepsToolClock(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{
		watchLoopVerdict(watchVerdictWedged, "stuck on the grep"),
		watchLoopVerdict(watchVerdictWedged, "still stuck"),
	}}
	sessions := &stepLoopSessions{interruptErr: errors.New("interrupt refused")}
	f := newWatchLoopFixture(t, haiku, sessions, watchLoopModelLimit)
	f.event(0, session.Started{})
	f.event(0, session.ToolCallStarted{ToolUseID: watchToolID, Name: "Bash"})

	f.tick(t, 5*time.Minute)
	verdicts := f.waitVerdicts(t, 1)
	watchLoopWantVerdict(t, verdicts[0], watchTripToolStuck, watchVerdictWedged, "stuck on the grep", false, "none")

	f.tick(t, 5*time.Minute+5*time.Second)
	verdicts = f.waitVerdicts(t, 2)
	watchLoopWantVerdict(t, verdicts[1], watchTripToolStuck, watchVerdictWedged, "still stuck", false, "none")
	if got := sessions.interruptedIDs(); len(got) != 2 {
		t.Fatalf("interrupt attempts = %d, want 2", len(got))
	}
}

// A nudge on a stuck tool call whose interrupt fails leaves the call past its limit, so the watch finds it due again at
// once. The run checks it again stepCheckRetry after the last check, and not at once, so a failing interrupt is retried
// at a pace and the monitor is not called in a loop.
func TestWatchLoopFailedInterruptRetryIsPaced(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{watchLoopVerdict(watchVerdictWedged, "stuck on the grep")}}
	sessions := &stepLoopSessions{interruptErr: errors.New("interrupt refused")}
	f := newWatchLoopFixture(t, haiku, sessions, watchLoopModelLimit)
	f.event(0, session.Started{})
	f.event(0, session.ToolCallStarted{ToolUseID: watchToolID, Name: "Bash"})

	f.tick(t, 5*time.Minute)
	f.waitVerdicts(t, 1)
	stepDeadlineWantArmed(t, f.run, f.timers, stepCheckRetry)
}

func TestMissingSessionEscalation(t *testing.T) {
	t.Parallel()
	sessions := &stepLoopSessions{interruptErr: fmt.Errorf("interrupt: %w", ErrNoSession)}
	r := newStepRun(stepRunConfig{id: stepLoopID, sessions: sessions, logger: slog.Default()})
	r.watch.restore(false, true, false)
	got := r.watchEscalate(t.Context(), "stalled")
	if got != watchActHold || !r.held.Load() || !r.heldEnded || r.watch.turnRunning() ||
		!strings.Contains(r.escalated, ErrNoSession.Error()) {
		t.Fatalf("action %v, held %v, running %v, evidence %q", got, r.held.Load(), r.watch.turnRunning(), r.escalated)
	}
}
