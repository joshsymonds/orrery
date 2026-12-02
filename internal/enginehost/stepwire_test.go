package enginehost

import (
	"context"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepWireMonitorLine is a success result line whose monitor verdict is progressing.
const stepWireMonitorLine = `{"type":"result","subtype":"success","is_error":false,` +
	`"structured_output":{"verdict":"progressing","doing":"building the package"}}`

// stepWireSessions is stepStartSessions that hands the observer a Started event once the step starts, as a real
// session does, so the step's turn is running on its watch. run is the run of the step it started last, nil before one.
type stepWireSessions struct {
	*stepStartSessions
	run *stepRun
}

func (f *stepWireSessions) StartStep(ctx context.Context, step StepSession) error {
	if err := f.stepStartSessions.StartStep(ctx, step); err != nil {
		return err
	}
	if run, ok := step.Observer.(*stepRun); ok {
		f.run = run
	}
	step.Observer.Event(session.Started{SessionID: step.ID})
	return nil
}

// stepWireFixture is a Steps configured with the Haiku caller, an injected clock and fake deadline timers. Each move of
// the clock fires the started step's armed deadline at the new reading.
type stepWireFixture struct {
	steps    *Steps
	sessions *stepWireSessions
	store    *store.Store
	clock    *watchLoopClock
	timers   *stepDeadlineTimers
}

// newStepWireFixture returns a fixture whose Steps calls haiku for the monitor and judge, with nil meaning none.
func newStepWireFixture(t *testing.T, haiku *Haiku) *stepWireFixture {
	t.Helper()
	s, _ := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	clock := &watchLoopClock{at: watchEpoch()}
	timers := &stepDeadlineTimers{}
	sessions := &stepWireSessions{stepStartSessions: &stepStartSessions{writer: writer}}
	steps := NewSteps(StepsConfig{
		Sessions:     sessions,
		Store:        s,
		Writer:       writer,
		Worktrees:    t.TempDir(),
		Environ:      []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		Logger:       slog.New(slog.DiscardHandler),
		Haiku:        haiku,
		Now:          clock.now,
		NewTimer:     timers.newTimer,
		GateStateDir: gateShortStateDir(t),
	})
	// Close cancels each loop and each purpose call, and waits for them, so none writes to a directory its test is
	// removing.
	t.Cleanup(steps.Close)
	f := &stepWireFixture{steps: steps, sessions: sessions, store: s, clock: clock, timers: timers}
	clock.onSet = func(time.Time) { stepWireFireArmed(t, f) }
	return f
}

// stepWireRun returns the run of the step StartStep was called with first.
func stepWireRun(t *testing.T, f *stepWireFixture) *stepRun {
	t.Helper()
	run, ok := f.sessions.first(t).Observer.(*stepRun)
	if !ok {
		t.Fatal("the step's observer is not a stepRun")
	}
	return run
}

// stepWireStart starts a writing step with a model limit of limit, and returns the fixture and the step id. The start
// names a purpose, so no Haiku call for one runs beside the monitor calls the tests count.
func stepWireStart(t *testing.T, haiku *Haiku, limit time.Duration) (*stepWireFixture, string) {
	t.Helper()
	f := newStepWireFixture(t, haiku)
	start := stepStartWriting(stepWorktreeTestAddLinked(t, stepGitTestRepo(t)))
	start.ModelLimit = limit
	start.Purpose = "Watch the step's limit."
	id, err := f.steps.Start(t.Context(), start)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return f, id
}

// stepWireStartOvertime starts a writing step with a two-minute model limit and moves the clock to that limit, so the
// step's deadline fires and trips overtime, which asks the monitor. It returns the fixture and the step id.
func stepWireStartOvertime(t *testing.T, haiku *Haiku) (*stepWireFixture, string) {
	t.Helper()
	f, id := stepWireStart(t, haiku, 2*time.Minute)
	f.clock.set(2 * time.Minute)
	return f, id
}

// stepWireFireArmed settles the started step's run and fires its armed deadline at the clock's reading. It fires
// nothing before a step starts, or when no deadline is armed.
func stepWireFireArmed(t *testing.T, f *stepWireFixture) {
	t.Helper()
	if f.sessions.run == nil {
		return
	}
	stepDeadlineSettle(t, f.sessions.run)
	f.timers.fire(f.clock.now())
}

func TestStepsStartWiresEachRun(t *testing.T) {
	t.Parallel()
	h := NewHaiku(HaikuConfig{Claude: haikuWriteFake(t, haikuDir(t), haikuFake{stdout: stepWireMonitorLine}),
		Environ: haikuEnviron()})
	cases := []struct {
		name       string
		haiku      *Haiku
		modelLimit time.Duration
		wantLimit  time.Duration
	}{
		{name: "default model limit, configured haiku", haiku: h, wantLimit: stepDefaultModelLimit},
		{name: "given model limit, no haiku", modelLimit: 7 * time.Minute, wantLimit: 7 * time.Minute},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newStepWireFixture(t, tc.haiku)
			f.clock.set(90 * time.Second)
			start := stepStartWriting(stepWorktreeTestAddLinked(t, stepGitTestRepo(t)))
			start.Prompt = "the first prompt"
			start.ModelLimit = tc.modelLimit
			if _, err := f.steps.Start(t.Context(), start); err != nil {
				t.Fatalf("Start: %v", err)
			}
			run := stepWireRun(t, f)

			if got := run.now(); !got.Equal(watchAt(90 * time.Second)) {
				t.Errorf("run clock reads %v, want the injected clock %v", got, watchAt(90*time.Second))
			}
			if run.watch.limit != tc.wantLimit {
				t.Errorf("run model limit is %v, want %v", run.watch.limit, tc.wantLimit)
			}
			if run.prompt != "the first prompt" {
				t.Errorf("run prompt is %q, want the start's prompt", run.prompt)
			}
			if tc.haiku == nil {
				if run.haiku != nil {
					t.Errorf("run has a haiku caller %T with no Haiku configured", run.haiku)
				}
				return
			}
			if got, ok := run.haiku.(*Haiku); !ok || got != tc.haiku {
				t.Errorf("run haiku caller is %v, want the configured Haiku", run.haiku)
			}
		})
	}
}

func TestStepsStartTripsWatchOnTicks(t *testing.T) {
	t.Parallel()
	dir := haikuDir(t)
	h := NewHaiku(HaikuConfig{Claude: haikuWriteFake(t, dir, haikuFake{stdout: stepWireMonitorLine}),
		Environ: haikuEnviron()})
	f, id := stepWireStartOvertime(t, h)

	stepStartAwait(t, engineOf(f.steps), "the overtime verdict", func() bool {
		row, err := f.store.Step(t.Context(), id)
		return err == nil && len(row.Verdicts) > 0
	})
	row, err := f.store.Step(t.Context(), id)
	if err != nil {
		t.Fatalf("read step: %v", err)
	}
	if row.End != "" {
		t.Fatalf("step ended %q with reason %q, want it running on its progressing verdict", row.End, row.Reason)
	}
	if len(row.Verdicts) != 1 {
		t.Fatalf("step has %d verdicts, want one monitor verdict", len(row.Verdicts))
	}
	got := row.Verdicts[0]
	if got.Kind != watchLoopKind || got.Trip != string(watchTripOvertime) || got.Verdict != watchVerdictProgressing ||
		got.Action != string(watchActNone) {
		t.Errorf("verdict is %+v, want a monitor overtime verdict of progressing that carries the step on", got)
	}
	if runs := haikuRuns(t, dir); runs != 1 {
		t.Errorf("haiku claude ran %d times, want one monitor call", runs)
	}
}

func TestStepsStartStopsWatchTicksWhenStepEnds(t *testing.T) {
	t.Parallel()
	h := NewHaiku(HaikuConfig{Claude: haikuWriteFake(t, haikuDir(t), haikuFake{stdout: stepWireMonitorLine}),
		Environ: haikuEnviron()})
	f, id := stepWireStart(t, h, 2*time.Minute)
	run := stepWireRun(t, f)
	stepDeadlineSettle(t, run)
	if _, armed := f.timers.armedDuration(); !armed {
		t.Fatal("no deadline armed before the step ends")
	}

	// An exit ends the step while its deadline is still armed, so the loop must stop that timer as it returns.
	run.Exited("claude exited")
	stepStartAwait(t, engineOf(f.steps, run), "the step's loop to return", func() bool {
		f.steps.mu.Lock()
		defer f.steps.mu.Unlock()
		return len(f.steps.loops) == 0
	})
	row, err := f.store.Step(t.Context(), id)
	if err != nil {
		t.Fatalf("read step: %v", err)
	}
	if row.End != stepLoopEndFailed {
		t.Fatalf("step ended %q, want failed", row.End)
	}
	if _, armed := f.timers.armedDuration(); armed {
		t.Fatal("a deadline is still armed after the step's loop returned")
	}
	if got := f.timers.stopCount(); got != 1 {
		t.Fatalf("stopped timers = %d, want 1: the armed deadline", got)
	}
}
