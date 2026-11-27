package interpret

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// heldRetryOrigin is the OriginHead of the held-retry tests. It counts every call, and returns an error while fail is set
// and commit otherwise.
type heldRetryOrigin struct {
	calls  atomic.Int64
	fail   atomic.Bool
	commit string
}

// OriginHead counts the call, and returns an error while fail is set and commit otherwise.
func (o *heldRetryOrigin) OriginHead(_ context.Context, _ hostexec.Host, _ string) (string, error) {
	o.calls.Add(1)
	if o.fail.Load() {
		return "", errors.New("origin main unreachable")
	}
	return o.commit, nil
}

// heldRetryTimers is the afterFunc of the held-retry tests. It records each timer armed, with its duration and function,
// and never fires one.
type heldRetryTimers struct {
	mu        sync.Mutex
	durations []time.Duration
	funcs     []func()
}

// afterFunc records a timer of d that runs f, and does not run f.
func (t *heldRetryTimers) afterFunc(d time.Duration, f func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.durations = append(t.durations, d)
	t.funcs = append(t.funcs, f)
}

// snapshot returns the durations and functions of the timers armed so far.
func (t *heldRetryTimers) snapshot() ([]time.Duration, []func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.durations), slices.Clone(t.funcs)
}

// startHeldRetryRun starts a Runner over s whose OriginHead is origin and whose timers are timers, and waits for its start
// pass. The Runner passes once more for each tick the run's pass sends, and nothing else passes it.
func startHeldRetryRun(t *testing.T, s *store.Store, origin *heldRetryOrigin, timers *heldRetryTimers) *heldRun {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	run := &heldRun{ticks: make(chan time.Time), passed: make(chan struct{}), done: make(chan struct{}), cancel: cancel}
	runner := New(Config{
		Store: s, Planner: &fakePlanner{}, Builder: &fakeBuilder{}, Now: runClock, OriginHead: origin.OriginHead,
		Ticks: run.ticks,
		Passed: func() {
			select {
			case run.passed <- struct{}{}:
			case <-ctx.Done():
			}
		},
	})
	runner.afterFunc = timers.afterFunc
	go func() {
		runner.Run(ctx)
		close(run.done)
	}()
	run.awaitPass()
	return run
}

// TestDesignHeldEpicRetryArmsOneTimer asserts that a held epic whose origin main fetch fails has one retry armed, and that
// the passes after it, which find the retry pending, fetch nothing and arm nothing more: the failing fetch is called once,
// and the epic stays held.
func TestDesignHeldEpicRetryArmsOneTimer(t *testing.T) {
	t.Parallel()
	s := openRunStore(t)
	heldStartWorld(t, s, heldStartPredecessor)
	heldStartRelease(t, s, heldStartPredecessor)
	origin := &heldRetryOrigin{commit: heldStartCommit}
	origin.fail.Store(true)
	timers := &heldRetryTimers{}
	run := startHeldRetryRun(t, s, origin, timers)
	for range 10 {
		run.pass()
	}
	run.stop()

	if n := origin.calls.Load(); n != 1 {
		t.Errorf("origin main calls = %d, want 1: a held epic with a retry pending is not fetched", n)
	}
	durations, funcs := timers.snapshot()
	if len(funcs) != 1 {
		t.Fatalf("timers armed = %d, want 1: a held epic has one pending retry", len(funcs))
	}
	if durations[0] != defaultHeldRetry {
		t.Errorf("timer armed for %v, want the held retry %v", durations[0], defaultHeldRetry)
	}
	if got := heldStartEpicRow(t, s).Phase; got != store.PhaseHeld {
		t.Errorf("epic phase = %q after failed fetches, want %q", got, store.PhaseHeld)
	}
}

// TestDesignHeldEpicRetryAfterTimerFires asserts that when the armed retry fires after the origin main fetch fails, the
// next pass fetches the epic again, starts it from the commit the fetch returns, and arms no retry of its own.
func TestDesignHeldEpicRetryAfterTimerFires(t *testing.T) {
	t.Parallel()
	s := openRunStore(t)
	heldStartWorld(t, s, heldStartPredecessor)
	heldStartRelease(t, s, heldStartPredecessor)
	origin := &heldRetryOrigin{commit: heldStartCommit}
	origin.fail.Store(true)
	timers := &heldRetryTimers{}
	run := startHeldRetryRun(t, s, origin, timers)

	_, funcs := timers.snapshot()
	if len(funcs) != 1 {
		t.Fatalf("timers armed after the failed start pass = %d, want 1", len(funcs))
	}
	origin.fail.Store(false)
	funcs[0]()
	run.pass()
	run.stop()

	if n := origin.calls.Load(); n != 2 {
		t.Errorf("origin main calls = %d, want 2: the start pass and the pass after the retry fired", n)
	}
	if row := heldStartEpicRow(t, s); row.Phase != runPhase || row.Base != heldStartCommit {
		t.Errorf("epic phase = %q, base = %q after the retry, want %q and %q",
			row.Phase, row.Base, runPhase, heldStartCommit)
	}
	if _, funcs = timers.snapshot(); len(funcs) != 1 {
		t.Errorf("timers armed = %d after the epic started, want still 1: a started epic arms no retry", len(funcs))
	}
}

// startAnsweringStore is a store whose first AskHeldEpic answers the held question the ask was decided on start, from
// the owner, before it asks: the answer lands between the held pass's read and its write.
type startAnsweringStore struct {
	*store.Store
	answered atomic.Bool
}

// AskHeldEpic answers read start once, then asks as the store does.
func (s *startAnsweringStore) AskHeldEpic(
	ctx context.Context, epic string, read store.HeldQuestion, text string, at time.Time,
) error {
	if !s.answered.Swap(true) {
		if _, err := s.AnswerQuestion(
			ctx, epic, "owner-start", "", read.Seq, store.ChoiceStart, store.Maker{By: store.MakerOwner}, at,
		); err != nil {
			return err
		}
	}
	return s.Store.AskHeldEpic(ctx, epic, read, text, at)
}

// TestDesignHeldEpicStartAnsweredBeforeTheAskStartsIt asserts that a held pass whose ask finds the held question it
// read answered start since, so the ask is refused as moved, arms no retry and asks nothing, and that the next pass
// starts the epic on that answer.
func TestDesignHeldEpicStartAnsweredBeforeTheAskStartsIt(t *testing.T) {
	t.Parallel()
	s := openRunStore(t)
	heldStartWorld(t, s, heldStartPredecessor)
	heldPredecessorAt(t, s, store.PhaseStopped, runClock().Add(time.Minute))
	first := startHeldRun(t, s, &heldOrigin{commit: heldStartCommit}, make(chan time.Time))
	first.stop()
	question := heldOpenQuestion(t, s)
	heldPredecessorAt(t, s, store.PhaseClosedAbandoned, runClock().Add(2*time.Minute))

	answering := &startAnsweringStore{Store: s}
	timers := &heldRetryTimers{}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	run := &heldRun{ticks: make(chan time.Time), passed: make(chan struct{}), done: make(chan struct{}), cancel: cancel}
	runner := New(Config{
		Store: answering, Planner: &fakePlanner{}, Builder: &fakeBuilder{}, Now: runClock,
		OriginHead: (&heldOrigin{commit: heldStartCommit}).OriginHead, Ticks: run.ticks,
		Passed: func() {
			select {
			case run.passed <- struct{}{}:
			case <-ctx.Done():
			}
		},
	})
	runner.afterFunc = timers.afterFunc
	go func() {
		runner.Run(ctx)
		close(run.done)
	}()
	run.awaitPass()

	if !answering.answered.Load() {
		t.Fatalf("the start pass made no ask, want one decided on Q%d", question.Seq)
	}
	if _, funcs := timers.snapshot(); len(funcs) != 0 {
		t.Fatalf("timers armed = %d, want none: a moved question is read again by the next pass", len(funcs))
	}
	if held := heldQuestions(t, s); len(held) != 1 || held[0].Choice != store.ChoiceStart {
		t.Fatalf("held questions = %+v, want Q%d alone, answered start", held, question.Seq)
	}
	run.pass()
	run.stop()
	if got := heldStartEpicRow(t, s).Phase; got != runPhase {
		t.Fatalf("epic phase after the next pass = %q, want %q: started on the start answer", got, runPhase)
	}
}
