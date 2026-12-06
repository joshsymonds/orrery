package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
)

// keepSignals is the buffer of each channel of keepSessions. A test receives each call it waits for, so the buffer only
// has to hold the calls a test makes before it receives them.
const keepSignals = 8

// keepMonitor is the fake monitor of the escalation tests. Each of its calls is answered with an escalate verdict, and each
// call's input is recorded, so a test reads the evidence the monitor was given.
type keepMonitor struct {
	mu     sync.Mutex
	inputs []string
}

// Call answers a call with an escalate verdict and records the call's input.
func (m *keepMonitor) Call(_ context.Context, _, input string) (json.RawMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inputs = append(m.inputs, input)
	return watchLoopVerdict(watchVerdictEscalate, watchLoopDoing).raw, nil
}

// recordedInputs returns a copy of the inputs the calls were made with.
func (m *keepMonitor) recordedInputs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.inputs...)
}

// keepSessions is the fake session of the escalation tests. It starts its step as stepStartSessions does, and it hands
// each Interrupt, Continue and Stop to a channel the test receives from, so the test waits on the call itself. A Continue
// stores the loop state its prompt carries, as Manager.Continue does.
type keepSessions struct {
	*stepStartSessions
	interrupts chan string
	continues  chan StepPrompt
	stops      chan string
}

// Interrupt hands the interrupted step to interrupts.
func (f *keepSessions) Interrupt(_ context.Context, id string) error {
	f.interrupts <- id
	return nil
}

// Continue stores the prompt's loop state, then hands the prompt to continues.
func (f *keepSessions) Continue(ctx context.Context, id string, prompt StepPrompt) error {
	if err := storePromptLoop(ctx, f.writer, id, prompt); err != nil {
		return err
	}
	f.continues <- prompt
	return nil
}

// Stop hands the stopped step to stops.
func (f *keepSessions) Stop(_ context.Context, id string) error {
	f.stops <- id
	return nil
}

// keepFixture is a Steps over a real store and writer, with the fake sessions, monitor, clock and deadline timers of the
// watch tests. Its one step is a read-only step that Start starts, so the step's session is the one a start makes.
type keepFixture struct {
	steps    *Steps
	sessions *keepSessions
	monitor  *keepMonitor
	clock    *watchLoopClock
	timers   *stepDeadlineTimers
	stored   chan struct{}
	id       string
	run      *stepRun
}

// newKeepFixture returns a fixture whose Steps is closed at cleanup.
func newKeepFixture(t *testing.T) *keepFixture {
	t.Helper()
	s, _ := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	f := &keepFixture{
		sessions: &keepSessions{
			stepStartSessions: &stepStartSessions{writer: writer},
			interrupts:        make(chan string, keepSignals),
			continues:         make(chan StepPrompt, keepSignals),
			stops:             make(chan string, keepSignals),
		},
		monitor: &keepMonitor{},
		clock:   &watchLoopClock{at: watchEpoch()},
		timers:  &stepDeadlineTimers{},
		stored:  make(chan struct{}, 1),
	}
	f.steps = NewSteps(StepsConfig{
		Sessions:     f.sessions,
		Store:        s,
		Writer:       writer,
		Worktrees:    t.TempDir(),
		Environ:      []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		Logger:       slog.New(slog.DiscardHandler),
		GateStateDir: gateShortStateDir(t),
		Now:          f.clock.now,
		NewTimer:     f.timers.newTimer,
		Escalation: func(context.Context, string, string, string) (StepEscalation, error) {
			return StepEscalation{Offered: true}, nil
		},
		Stored: func() {
			select {
			case f.stored <- struct{}{}:
			default:
			}
		},
	})
	t.Cleanup(f.steps.Close)
	return f
}

// start starts the read-only step at the head of a fresh repository, and has its session start its first turn. The
// monitor of a step is the Haiku caller, which a test cannot fake through StepsConfig, so the run's caller is replaced
// with the fake monitor before the run's first check.
func (f *keepFixture) start(t *testing.T) {
	t.Helper()
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	id, err := f.steps.Start(t.Context(), stepStartReadOnly(repo, revision))
	if err != nil {
		t.Fatalf("Start read-only step: %v", err)
	}
	f.id = id
	f.steps.mu.Lock()
	f.run = f.steps.runs[id]
	f.steps.mu.Unlock()
	if f.run == nil {
		t.Fatalf("step %s has no running loop", id)
	}
	f.run.haiku = f.monitor
	f.sessions.first(t).Observer.Event(session.Started{})
}

// keepTake receives the next value of ch that a run sends, and fails the test when run ends first, so a call that never
// comes fails the test rather than hanging it. what names the call for that failure.
func keepTake[T any](t *testing.T, run *stepRun, ch <-chan T, what string) (v T) {
	t.Helper()
	select {
	case v = <-ch:
	case <-run.runDone:
		t.Fatalf("the step ended before %s", what)
	}
	return v
}

// keepNow takes a value a ruling already handed to ch before it returned, since the ruling hands it over synchronously. It
// fails the test when ch holds none.
func keepNow[T any](t *testing.T, ch <-chan T, what string) (v T) {
	t.Helper()
	select {
	case v = <-ch:
	default:
		t.Fatalf("%s was not called", what)
	}
	return v
}

// escalate runs the step's first periodic check, five minutes of turn time into its turn, so the fake monitor escalates. It
// returns once the running turn has been interrupted and the hold is stored.
func (f *keepFixture) escalate(t *testing.T) {
	t.Helper()
	f.clock.set(5 * time.Minute)
	stepDeadlineSettle(t, f.run)
	if !f.timers.fire(f.clock.now()) {
		t.Fatal("no deadline timer is armed for the periodic check")
	}
	keepTake(t, f.run, f.sessions.interrupts, "its running turn was interrupted")
	keepTake(t, f.run, f.stored, "the hold was stored")
	if !f.steps.Held(f.id) {
		t.Fatal("Held = false after the escalate verdict, want true")
	}
}

// heldTurnEnd ends the interrupted turn as its session does, its event first and then its return, and returns once the
// loop has handled the held turn's end.
func (f *keepFixture) heldTurnEnd(t *testing.T) {
	t.Helper()
	ended := session.TurnEnded{IsError: true}
	observer := f.sessions.first(t).Observer
	observer.Event(ended)
	observer.Return(ended)
	keepTake(t, f.run, f.run.heldEndSig, "its held turn ended")
}

// status returns the step row of the fixture's step.
func (f *keepFixture) status(t *testing.T) store.StepRow {
	t.Helper()
	row, err := f.steps.Status(t.Context(), f.id)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	return row
}

// TestEscalateKeepsSessionHeldWithNoEnd: an escalate verdict interrupts the step's turn and holds the step with its evidence.
// The step has no end, and the held turn's end continues nothing and stops nothing.
func TestEscalateKeepsSessionHeldWithNoEnd(t *testing.T) {
	t.Parallel()
	f := newKeepFixture(t)
	f.start(t)
	f.escalate(t)

	row := f.status(t)
	if row.End != "" {
		t.Fatalf("end = %q after the escalate verdict, want none", row.End)
	}
	if !row.LoopHeld || row.LoopStage != store.StepStageHeld || row.LoopEscalated == "" {
		t.Fatalf("loop held %v in stage %q with escalation %q, want the step held in stage %q with its evidence",
			row.LoopHeld, row.LoopStage, row.LoopEscalated, store.StepStageHeld)
	}

	f.heldTurnEnd(t)
	if row := f.status(t); row.End != "" || !f.steps.Held(f.id) {
		t.Fatalf("after the held turn's end: end %q, held %v, want no end and the step still held", row.End,
			f.steps.Held(f.id))
	}
	if n := len(f.sessions.continues); n != 0 {
		t.Fatalf("continues = %d, want none: a held turn's end continues nothing", n)
	}
	if n := len(f.sessions.stops); n != 0 {
		t.Fatalf("session stops = %d, want none while the step is held", n)
	}
}

// TestEscalateKeepsSessionResumedWithTheNudge: the orchestrator's ruling resumes the held step with its text as an engine
// prompt, in the session the step already has. The session gets the text, and no new session starts.
func TestEscalateKeepsSessionResumedWithTheNudge(t *testing.T) {
	t.Parallel()
	f := newKeepFixture(t)
	f.start(t)
	f.escalate(t)
	f.heldTurnEnd(t)

	const nudge = "The failing tests are the ones the change fixes; make the change they point at and rerun them once."
	if err := f.steps.ResumeEscalated(t.Context(), f.id, nudge); err != nil {
		t.Fatalf("ResumeEscalated: %v", err)
	}
	got := keepNow(t, f.sessions.continues, "the resume's Continue")
	if got.Text != nudge || got.Sender != store.PromptSenderEngine {
		t.Fatalf("continued with %q from %q, want the ruling from %q", got.Text, got.Sender, store.PromptSenderEngine)
	}
	if n := f.sessions.startCalls(); n != 1 {
		t.Fatalf("StartStep calls = %d, want 1: the resume continues the step's session, no new session starts", n)
	}
	if f.steps.Held(f.id) {
		t.Fatal("Held = true after the resume, want false")
	}
	if row := f.status(t); row.End != "" || row.LoopHeld || row.LoopEscalated != "" {
		t.Fatalf("after the resume: end %q, loop held %v, escalation %q, want an open, unheld step",
			row.End, row.LoopHeld, row.LoopEscalated)
	}
}

// TestEscalateKeepsSessionEndedWithItsEvidence: the orchestrator's ruling ends the held step once, as escalated, with the
// watch evidence the monitor was given as its reason, and its session stopped.
func TestEscalateKeepsSessionEndedWithItsEvidence(t *testing.T) {
	t.Parallel()
	f := newKeepFixture(t)
	f.start(t)
	f.escalate(t)
	f.heldTurnEnd(t)

	if err := f.steps.EndEscalated(t.Context(), f.id); err != nil {
		t.Fatalf("EndEscalated: %v", err)
	}
	if got := keepNow(t, f.sessions.stops, "the step's session Stop"); got != f.id {
		t.Fatalf("session stopped = %q, want %q", got, f.id)
	}
	row := f.status(t)
	if row.End != EndEscalated {
		t.Fatalf("end = %q, want %q", row.End, EndEscalated)
	}
	before, _, found := strings.Cut(f.monitor.recordedInputs()[0], stepMonitorInstructionEscalate)
	if !found {
		t.Fatal("the monitor's input does not close with the escalate instruction")
	}
	if want := strings.TrimRight(before, "\n"); row.Reason != want {
		t.Fatalf("reason = %q, want the watch evidence %q", row.Reason, want)
	}
	if n := len(f.sessions.continues); n != 0 {
		t.Fatalf("continues = %d, want none: an ended step continues nothing", n)
	}
	if err := f.steps.EndEscalated(t.Context(), f.id); !errors.Is(err, ErrStepNotRunning) {
		t.Fatalf("second EndEscalated = %v, want ErrStepNotRunning: the step ends once", err)
	}
}
