package interpret

import (
	"context"
	"errors"
	"slices"
	"strings"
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
	run.runner = runner
	go func() {
		runner.Run(ctx)
		close(run.done)
	}()
	run.awaitPass()
	// The start pass's drive is waited for, so the retry its failed start arms is armed when this returns.
	waitDrives(runner)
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
	run.runner = runner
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

// heldFailingOrigin is an OriginHead that fails with the error it holds, and returns commit once it holds none.
type heldFailingOrigin struct {
	mu     sync.Mutex
	err    error
	commit string
}

// set makes the origin fail with err, or answer when err is nil.
func (o *heldFailingOrigin) set(err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.err = err
}

// OriginHead returns the error the origin holds, or its commit.
func (o *heldFailingOrigin) OriginHead(_ context.Context, _ hostexec.Host, _ string) (string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.commit, o.err
}

// heldStartTells returns the texts of the tells of heldStartEpic that name its failed start.
func heldStartTells(t *testing.T, s *store.Store) []string {
	t.Helper()
	entries, err := s.Attention(context.Background())
	if err != nil {
		t.Fatalf("Attention: %v", err)
	}
	var texts []string
	for _, entry := range entries {
		if entry.Epic != heldStartEpic {
			continue
		}
		for _, tell := range entry.Tells {
			if strings.Contains(tell.Text, "is ready to start but cannot") {
				texts = append(texts, tell.Text)
			}
		}
	}
	return texts
}

// TestDesignHeldEpicFailingStartToldOncePerFailure asserts that a held epic whose start fails is retried on the
// runner's timer and told nothing the first time; that a retry failing the same way, with nothing changed, tells its
// steering conversation once, naming the error and what fixes it; that further identical failures tell nothing more;
// and that a different failure is told once it repeats. The retries fire on the fake timers, never on the clock.
func TestDesignHeldEpicFailingStartToldOncePerFailure(t *testing.T) {
	t.Parallel()
	s := openRunStore(t)
	heldStartWorld(t, s, heldStartPredecessor)
	heldStartRelease(t, s, heldStartPredecessor)
	origin := &heldFailingOrigin{commit: heldStartCommit}
	gone := errors.New("git ls-remote origin: exit status 128: repository 'git@example.invalid:gone.git' not found")
	origin.set(gone)
	timers := &heldRetryTimers{}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	retry := &heldRun{
		ticks:  make(chan time.Time),
		passed: make(chan struct{}),
		done:   make(chan struct{}),
		cancel: cancel,
	}
	runner := New(Config{
		Store: s, Planner: &fakePlanner{}, Builder: &fakeBuilder{}, Now: runClock, OriginHead: origin.OriginHead,
		Ticks: retry.ticks,
		Passed: func() {
			select {
			case retry.passed <- struct{}{}:
			case <-ctx.Done():
			}
		},
	})
	runner.afterFunc = timers.afterFunc
	retry.runner = runner
	go func() {
		runner.Run(ctx)
		close(retry.done)
	}()
	retry.awaitPass()
	// The start pass's drive is waited for, so the retry its failed start arms is armed before the first fire.
	waitDrives(runner)
	fire := func() {
		t.Helper()
		_, funcs := timers.snapshot()
		funcs[len(funcs)-1]()
		retry.pass()
	}

	if told := heldStartTells(t, s); len(told) != 0 {
		t.Fatalf("tells after the first failure = %q, want none", told)
	}
	fire()
	told := heldStartTells(t, s)
	if len(told) != 1 || !strings.Contains(told[0], "gone.git' not found") ||
		!strings.Contains(told[0], "change_close") {
		t.Fatalf("tells after the same failure again = %q, want one naming the error and what fixes it", told)
	}
	fire()
	fire()
	if told = heldStartTells(t, s); len(told) != 1 {
		t.Fatalf("tells after further identical failures = %q, want still one", told)
	}

	origin.set(errors.New("host b: connection refused"))
	fire()
	if told = heldStartTells(t, s); len(told) != 1 {
		t.Fatalf("tells after a new failure's first try = %q, want still one", told)
	}
	fire()
	if told = heldStartTells(t, s); len(told) != 2 || !strings.Contains(told[1], "connection refused") {
		t.Fatalf("tells after the new failure repeats = %q, want a second naming it", told)
	}
	retry.stop()
	if got := heldStartEpicRow(t, s).Phase; got != store.PhaseHeld {
		t.Fatalf("epic phase = %q, want it held while its start fails", got)
	}
}
