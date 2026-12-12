package interpret

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// errNoProgressAlreadyExists is the error a triage start fails with in the tests: the worktree an earlier start left at its
// path, which the start's git add refuses as already existing. It is not a refusal for good, so the start is tried again.
var errNoProgressAlreadyExists = errors.New("add worktree: fatal: '/state/worktrees/triage' already exists")

// errNoProgressOther is a second start failure, which differs from errNoProgressAlreadyExists.
var errNoProgressOther = errors.New("spawn claude: no such file or directory")

// noProgressLine is the no-progress line a triage start that failed the same way again names: the triage step, its node
// run and the first line of its failure, as startFailureLines writes it.
func noProgressLine(step, run string, failure error) string {
	return "no progress: the start of triage step " + step + " of node run " + run + " failed the same way again, and " +
		"nothing in the epic has moved since: " + failure.Error()
}

// startFailingSteps is the step fake of the no-progress tests. Each triage start fails with the next of errs in turn, and
// stores no step, as the real service does for a start that fails before its row is stored. Every other start runs as the
// wrapped fakeSteps runs it.
type startFailingSteps struct {
	*fakeSteps
	mu   sync.Mutex
	errs []error
	next int
}

// Start records a triage start and fails it with the next of errs, and runs any other start as the fakeSteps does.
func (f *startFailingSteps) Start(ctx context.Context, start enginehost.StepStart) (string, error) {
	if start.Schema != TriageSchema {
		return f.fakeSteps.Start(ctx, start)
	}
	f.fakeSteps.mu.Lock()
	f.fakeSteps.calls = append(f.fakeSteps.calls, start)
	f.fakeSteps.mu.Unlock()
	f.mu.Lock()
	defer f.mu.Unlock()
	err := f.errs[f.next%len(f.errs)]
	f.next++
	return "", err
}

// lastTriageStart returns the id of the latest triage start among steps' calls, which must exist.
func lastTriageStart(t *testing.T, steps *fakeSteps) string {
	t.Helper()
	var id string
	for _, start := range steps.calls {
		if start.Schema == TriageSchema {
			id = start.ID
		}
	}
	if id == "" {
		t.Fatal("no triage start among the step calls")
	}
	return id
}

// retryTimers is the afterFunc of the no-progress tests. It records each retry armed, and fire runs them, as each retry's
// wait ends, without waiting on a clock.
type retryTimers struct {
	mu  sync.Mutex
	fns []func()
}

// afterFunc records f, to run on fire, and does not wait for d.
func (t *retryTimers) afterFunc(_ time.Duration, f func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.fns = append(t.fns, f)
}

// fire runs each retry armed since the last fire, and returns how many there were.
func (t *retryTimers) fire() int {
	t.mu.Lock()
	fns := t.fns
	t.fns = nil
	t.mu.Unlock()
	for _, f := range fns {
		f()
	}
	return len(fns)
}

// requireOneArmed fails unless exactly one retry is armed: each try that fails arms the epic's one retry.
func requireOneArmed(t *testing.T, timers *retryTimers, moment string) {
	t.Helper()
	timers.mu.Lock()
	got := len(timers.fns)
	timers.mu.Unlock()
	if got != 1 {
		t.Fatalf("%s: retries armed = %d, want 1", moment, got)
	}
}

// retry runs the retries armed since the last one, as their waits end, and discards the wakes they raise. A retry is one
// pass of the Runner: settle would otherwise run a second pass on the wake left pending, which tries the start again
// without a retry having ended.
func retry(w *integrateWorld, timers *retryTimers) {
	timers.fire()
	w.runner.takeWoken()
}

// noProgressWorld returns the built-in epic's integrate world, run through Runner.Pass, whose first batch has failed its
// Done gate, so its triage start is the next action. Its triage starts fail with errs in turn, and its retries are armed on
// timers.
func noProgressWorld(t *testing.T, errs ...error) (*integrateWorld, *startFailingSteps, *retryTimers) {
	t.Helper()
	w := newIntegrateWorld(t, pinnedTo(builtinPin(t)), viaRunnerPass())
	w.mergeIdentity()
	w.runner.stateDir = t.TempDir()
	w.runner.getenv = integratorRoles(t)
	w.pass()
	w.endRed()
	w.pass()
	endCost(t, w.s)
	w.pass()
	w.toGate()
	steps := &startFailingSteps{fakeSteps: w.fakes.steps, errs: errs}
	timers := &retryTimers{}
	w.runner.steps = steps
	w.runner.afterFunc = timers.afterFunc
	nodeEndCheck(t, w.s, workID(t, w.s, integrateBatch, "done 1"), 1, "lint failed")
	return w, steps, timers
}

// TestStartFailureNoProgressTriageRepeatedFailureReachesThePlanner: a triage start that fails with the same error twice
// while nothing in the epic moves is not tried a third time. The pass after the second failure's retry starts nothing and
// judges the epic, and the stall names the triage step, its node run and the failure, so the planner is woken with the fact.
func TestStartFailureNoProgressTriageRepeatedFailureReachesThePlanner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w, steps, timers := noProgressWorld(t, errNoProgressAlreadyExists)

	w.runner.passSettled(ctx)
	requireOneArmed(t, timers, "after the first try fails")
	if got := stallCausesOf(t, w.s); len(got) != 0 {
		t.Fatalf("stall causes after the first failure = %q, want none", got)
	}
	retry(w, timers)
	w.runner.passSettled(ctx)
	requireOneArmed(t, timers, "after the second try fails the same way")
	if got := triageStarts(steps.fakeSteps); got != 2 {
		t.Fatalf("triage starts after two tries = %d, want 2", got)
	}
	retry(w, timers)
	w.runner.passSettled(ctx)

	if got := triageStarts(steps.fakeSteps); got != 2 {
		t.Errorf("triage starts = %d, want 2: a repeated failure with nothing moved is not tried again", got)
	}
	step := lastTriageStart(t, steps.fakeSteps)
	want := noProgressLine(step, integrateBatch, errNoProgressAlreadyExists)
	causes := stallCausesOf(t, w.s)
	if len(causes) != 1 || !strings.Contains(causes[0], want) {
		t.Errorf("stall causes = %q, want one that carries %q", causes, want)
	}
}

// TestStartFailureNoProgressTriageRetryReachesTheRunningIntegrate: the planner that is woken for a triage start which failed
// the same way again has its retry_node carried out on the integrate run, which is still running. The retry records the
// failed check's triage as a change, and the batch ends failed; no triage start is tried again.
func TestStartFailureNoProgressTriageRetryReachesTheRunningIntegrate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w, steps, timers := noProgressWorld(t, errNoProgressAlreadyExists)
	w.runner.passSettled(ctx)
	retry(w, timers)
	w.runner.passSettled(ctx)
	retry(w, timers)
	w.runner.passSettled(ctx)
	if got := len(stallCausesOf(t, w.s)); got != 1 {
		t.Fatalf("stall causes = %d, want the stall the planner is woken for", got)
	}
	if run := runAt(t, w.s, integrateBatch); run.State != store.NodeRunning {
		t.Fatalf("batch = %+v before the retry, want it still running", run)
	}

	w.carryOut(w.actionTurn(store.EpicActionInput{
		Kind: store.ActionRetryNode, Node: "integrate", Reason: "the lint gate failed and its triage never started",
	}))
	if got := triageOf(t, w.s, workID(t, w.s, integrateBatch, "done 1")); got.Verdict != kinds.TriageChange {
		t.Fatalf("triage = %+v after the retry, want a change", got)
	}
	w.runner.passSettled(ctx)

	if run := runAt(t, w.s, integrateBatch); run.State != store.NodeEnded || run.Outcome != outcomeFailed {
		t.Errorf("batch = %+v, want ended failed", run)
	}
	if got := triageStarts(steps.fakeSteps); got != 2 {
		t.Errorf("triage starts = %d, want 2: the retry's triage was recorded, not started", got)
	}
}

// TestStartFailureNoProgressDifferentFailureDoesNotReachThePlanner: a triage start whose failure differs from the one before
// it, on every try, is tried again on each retry and never judged as no progress.
func TestStartFailureNoProgressDifferentFailureDoesNotReachThePlanner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w, steps, timers := noProgressWorld(t, errNoProgressAlreadyExists, errNoProgressOther)

	for try := 1; try <= 4; try++ {
		w.runner.passSettled(ctx)
		requireOneArmed(t, timers, "after a try that fails")
		retry(w, timers)
	}

	if got := triageStarts(steps.fakeSteps); got != 4 {
		t.Errorf("triage starts = %d, want 4: each try that fails differently is tried again", got)
	}
	for _, cause := range stallCausesOf(t, w.s) {
		if strings.Contains(cause, "no progress: the start of triage step") {
			t.Errorf("stall cause = %q, want no no-progress line for failures that differ", cause)
		}
	}
}

// TestStartFailureNoProgressProgressResetsTheRecord: a move of the epic resets the record of a failed triage start, so the
// failure after the move is not judged as repeated and is tried again. A repeat counts from the move: the failure after
// the move that fails the same way again is then judged, and the planner is woken with it.
func TestStartFailureNoProgressProgressResetsTheRecord(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w, steps, timers := noProgressWorld(t, errNoProgressAlreadyExists)
	owner := store.Maker{By: store.MakerOwner}

	w.runner.passSettled(ctx)
	requireOneArmed(t, timers, "after the first try fails")
	retry(w, timers)
	// Pausing and resuming the epic appends two epic actions, which moves its stall mark and nothing else.
	if err := w.s.PauseEpic(ctx, runEpic, owner, runClock()); err != nil {
		t.Fatalf("PauseEpic: %v", err)
	}
	if err := w.s.ResumeEpic(ctx, runEpic, owner, runClock()); err != nil {
		t.Fatalf("ResumeEpic: %v", err)
	}
	w.runner.passSettled(ctx)
	requireOneArmed(t, timers, "after the first failure the move reset")
	if got := triageStarts(steps.fakeSteps); got != 2 {
		t.Fatalf(
			"triage starts after the move = %d, want 2: the move resets the record, so the failure is tried again",
			got,
		)
	}
	if got := stallCausesOf(t, w.s); len(got) != 0 {
		t.Fatalf("stall causes after the move = %q, want none", got)
	}

	retry(w, timers)
	w.runner.passSettled(ctx)
	if got := triageStarts(steps.fakeSteps); got != 3 {
		t.Errorf("triage starts = %d, want 3: the failure after the move is tried again", got)
	}
	retry(w, timers)
	w.runner.passSettled(ctx)

	if got := triageStarts(steps.fakeSteps); got != 3 {
		t.Errorf("triage starts = %d, want 3: a failure repeated since the move is not tried again", got)
	}
	step := lastTriageStart(t, steps.fakeSteps)
	want := noProgressLine(step, integrateBatch, errNoProgressAlreadyExists)
	causes := stallCausesOf(t, w.s)
	if len(causes) != 1 || !strings.Contains(causes[0], want) {
		t.Errorf("stall causes = %q, want one that carries %q", causes, want)
	}
}

// TestStartFailureNoProgressGathererAlreadyExistsReachesThePlanner reproduces the gatherer case of 2026-12-08: a gatherer
// whose start fails with 'already exists' every time it is tried, with nothing else in the epic moving. The brief waits
// through each failed start, the store records each failure and wakes the epic, and the pass that judges the epic names
// the failed start in its stall cause, so the planner is woken with the fact.
//
// What became of the 2026-12-08 case: the failure record (migration 00204) shipped in v0.86.300 on 2026-12-07, and from
// then on the stall check reads a captured brief that waits from before the failure as nothing working on, so this
// reproduction reaches the planner with the failed start named. What the stall cause held of that start was its first
// failureLineMax bytes: the path the start refuses fills that budget before 'already exists', so the reason was cut
// away. startFailureLine keeps the end of a start's failure line, and the test asserts that the reason is named. Each
// try is taken on the gatherer loop's timer, which the test fires by hand.
func TestStartFailureNoProgressGathererAlreadyExistsReachesThePlanner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rig := newGathererStallRig(t)
	rig.wake.edit = stallOpenTask
	filed := runClock()
	gathererRiskWaiting(t, rig.store, filed)
	steps := &alreadyExistsGatherer{}
	armed := make(chan struct{}, 4)
	fire := make(chan time.Time, 4)
	gatherers := enginehost.NewGatherers(enginehost.GatherersConfig{
		Store: rig.store, Steps: steps, Deliver: func(context.Context, enginehost.DeliverRequest) error { return nil },
		Getenv: roleFile(t, claudeRole("planner")),
		// Each failed start is recorded at a minute after the brief was filed, so the brief waits from before it.
		Now: func() time.Time { return filed.Add(time.Minute) },
		// Each retry is armed on the loop's timer, and the test fires it, once the failure before it is recorded.
		NewTimer: func(time.Duration) (<-chan time.Time, func() bool) {
			armed <- struct{}{}
			return fire, func() bool { return true }
		},
	})
	t.Cleanup(gatherers.Close)
	rig.store.ListenEpicsChanged(func(epics []string) { rig.runner.Wake(epics) })
	rig.runner.gatherers = gatherers

	gatherers.Wake(ctx, runEpic)
	<-armed
	fire <- time.Now()
	<-armed
	rig.runner.Pass(ctx)

	causes := stallCausesOf(t, rig.store)
	if len(causes) != 1 {
		t.Fatalf("stall causes = %q, want the one stall the failed gatherer start woke the planner with", causes)
	}
	for _, want := range []string{
		"evidence runs that wait for a gatherer:",
		"- " + misfireWorkID + " (R1, green, at " + runBase + "): the start failed at ",
		"start gatherer of epic " + runEpic + ":",
		"already exists",
	} {
		if !strings.Contains(causes[0], want) {
			t.Errorf("stall cause = %q, want it to carry %q", causes[0], want)
		}
	}
}

// alreadyExistsGatherer is the step fake of the gatherer test: each start fails with 'already exists' for the worktree of
// its own id, and stores no step.
type alreadyExistsGatherer struct{}

// Start fails the start with 'already exists' for the worktree of start's id.
func (*alreadyExistsGatherer) Start(_ context.Context, start enginehost.StepStart) (string, error) {
	return "", errors.New("addStepWorktree: fatal: '/state/worktrees/" + start.ID + "' already exists")
}

// Subscribe fails: the gatherer test never starts a step, so nothing subscribes.
func (*alreadyExistsGatherer) Subscribe(context.Context, []string) (*enginehost.StepSubscription, error) {
	return nil, errors.New("subscribe: the gatherer test starts no step")
}

// newGathererStallRig is newStallRig over a repository that exists: the gatherer reads the epic's project file at its
// base, which the synthetic repository of newStallRig cannot serve. The epic is pinned to planBuildPin, and its plan run
// is running after the first pass, as newStallRig leaves it.
func newGathererStallRig(t *testing.T) stallRig {
	t.Helper()
	ctx := context.Background()
	repo, base := nodeRepo(t)
	s := openRunStore(t)
	if err := s.CreateEpic(ctx, store.ChangeRow{
		ID: runEpic, Repository: repo, Base: base, Title: "Run the workflow", Phase: runPhase,
		Created: runClock(), Changed: runClock(), Workflow: planBuildPin(),
	}); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
	wake := &stallWakeStore{Store: s}
	planner := &claimingPlanner{fakePlanner: &fakePlanner{known: []string{runEpic}}, t: t, store: s, claims: true}
	runner := New(Config{Store: wake, Planner: planner, Builder: &fakeBuilder{}, Now: runClock})
	runner.Pass(ctx)
	if !hasRunningPlan(runsOf(t, s)) {
		t.Fatal("the pass that starts the plan run left no plan run running")
	}
	turns, err := s.RunningTurns(ctx)
	if err != nil || len(turns) != 1 {
		t.Fatalf("running turns after the first pass = %v, %v; want the first turn", turns, err)
	}
	wait := store.PlannerTurnResult{Outcome: "wait", Outline: "wait"}
	if err = s.CompleteTurn(ctx, runEpic, turns[0].Seq, wait, runClock()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	planner.claims = false
	return stallRig{store: s, wake: wake, planner: planner, runner: runner}
}
