package enginehost

import (
	"context"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// stallWakeHost is the host of the stall-wake tests: the broker's own host, on which each run is granted.
const stallWakeHost = "box"

// stallWakeReport is the stall each stall-wake test reports for its run: a stall of 12s, past a stall point of 9s that
// is read from 10 passing runs.
func stallWakeReport() grants.StallReport {
	return grants.StallReport{Stall: 12 * time.Second, Point: 9 * time.Second, PointRuns: 10}
}

// stallWakeClock is the clock of the stall-wake tests. Now is its time, and a timer it arms runs only when advance
// moves the clock to its due time. Nothing waits on the wall clock.
type stallWakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*stallWakeTimer
}

// stallWakeTimer is a timer of stallWakeClock: it runs f at due, unless it ends first.
type stallWakeTimer struct {
	due   time.Time
	f     func()
	ended bool
}

// Now returns the clock's time.
func (c *stallWakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// After returns a channel that never receives, since no test waits on a timer of the broker or the warden.
func (c *stallWakeClock) After(time.Duration) <-chan time.Time {
	return make(chan time.Time)
}

// AfterFunc arms f to run once the clock has moved d on. Its stop ends the arming, and reports whether it did so before
// f ran.
func (c *stallWakeClock) AfterFunc(d time.Duration, f func()) (stop func() bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	timer := &stallWakeTimer{due: c.now.Add(d), f: f}
	c.timers = append(c.timers, timer)
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		if timer.ended {
			return false
		}
		timer.ended = true
		return true
	}
}

// advance moves the clock on by d, then runs each armed timer that is due and has not ended. The timers run with the
// clock's lock released, since a timer's function calls back into the broker, which reads the clock.
func (c *stallWakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []func()
	for _, timer := range c.timers {
		if !timer.ended && !timer.due.After(c.now) {
			timer.ended = true
			due = append(due, timer.f)
		}
	}
	c.mu.Unlock()
	for _, f := range due {
		f()
	}
}

// stallWakeRig is a warden over a real grants.Broker on stallWakeHost, with the fakes its steps act on. The broker's
// wakes arrive on wakes in the order it sends them, and each test hands the wake it wants to the warden.
type stallWakeRig struct {
	ctx    context.Context
	broker *grants.Broker
	warden *Warden
	steps  *wardenFakeSteps
	tasks  *wardenFakeTasks
	clock  *stallWakeClock
	wakes  chan grants.WardenWake
}

// newStallWakeRig returns a rig whose broker is restored over a new store, and whose warden reads that broker.
func newStallWakeRig(t *testing.T) *stallWakeRig {
	t.Helper()
	ctx := t.Context()
	st, _ := openStore(t)
	r := &stallWakeRig{
		ctx:   ctx,
		steps: newWardenFakeSteps(),
		tasks: &wardenFakeTasks{},
		clock: &stallWakeClock{now: wardenTestTime()},
		wakes: make(chan grants.WardenWake, 16),
	}
	r.broker = grants.NewBroker(grants.Config{
		Host:      stallWakeHost,
		Store:     st,
		Now:       r.clock.Now,
		Clock:     r.clock,
		AfterFunc: r.clock.AfterFunc,
		Wake:      func(wake grants.WardenWake) { r.wakes <- wake },
	})
	t.Cleanup(r.broker.Close)
	if err := r.broker.Restore(ctx); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	r.warden = NewWarden(WardenConfig{
		Broker: r.broker,
		Owner:  &wardenFakeOwner{},
		Steps:  r.steps,
		Store:  &wardenFakeStore{history: map[string][]store.ProcessRun{}},
		HostLoad: func(context.Context, string) (node.Load, error) {
			return node.Load{LoadPercent: 150, MemoryPercent: 50}, nil
		},
		Getenv:     wardenTestGetenv(t),
		Now:        r.clock.Now,
		After:      unansweredNever,
		Tasks:      r.tasks,
		Controller: wardenTestController,
		Home:       func(context.Context) (string, error) { return wardenTestHome, nil },
	})
	return r
}

// stallWakePool is the pool the stall-wake tests' runs need a member of: three members on stallWakeHost, so three runs are
// granted at once. Each member's commands succeed, so a member is admitted and a run is granted at once.
func stallWakePool() pools.Pool {
	return pools.Pool{
		Name: "gate", Host: stallWakeHost, Cap: 3, Members: []string{"m1", "m2", "m3"},
		Status: []string{"true"}, StatusLimit: time.Minute,
		Wake: []string{"true"}, WakeLimit: time.Minute,
		Admit: []string{"true"}, AdmitLimit: time.Minute,
	}
}

// grantRun acquires a run of stallWakeHost for ref, with task and command, and returns its grant id once it is granted.
// The run holds its member until the test ends, when its Acquire must end with context.Canceled.
func (r *stallWakeRig) grantRun(t *testing.T, ref, task string, command []string) string {
	t.Helper()
	req := grants.Request{
		Project: "orrery", Pools: []pools.Pool{stallWakePool()}, Needs: []grants.Need{{Pool: "gate", Count: 1}},
		ClientPID: os.Getpid(), Host: stallWakeHost, Kind: grants.KindStepGate, Epic: "epic-a", Ref: ref, Task: task,
		Repository: "/repos/epic-a", Workspace: "/repos/epic-a", Command: command,
	}
	events := make(chan grants.Event, 8)
	returned := make(chan error, 1)
	go func() {
		returned <- r.broker.Acquire(r.ctx, req, func(ev grants.Event) error {
			events <- ev
			return nil
		})
	}()
	t.Cleanup(func() {
		if err := <-returned; !errors.Is(err, context.Canceled) {
			t.Errorf("Acquire of run %s returned %v, want context.Canceled once its test ends", ref, err)
		}
	})
	for {
		var ev grants.Event
		select {
		case ev = <-events:
		case <-r.ctx.Done():
			t.Fatalf("run %s was not granted before the test ended", ref)
		}
		if ev.Grant != nil {
			return ev.Grant.ID
		}
	}
}

// wakeFor returns the exceptional wake the broker sends for grant with For, and skips the wakes it sends that are not
// that one: a wake that waits on a request, or one for another run. It fails the test if none arrives before the test's
// context ends.
func (r *stallWakeRig) wakeFor(t *testing.T, grant string, want grants.WakeFor) grants.WardenWake {
	t.Helper()
	for {
		var wake grants.WardenWake
		select {
		case wake = <-r.wakes:
		case <-r.ctx.Done():
			t.Fatalf("no exceptional wake for run %s, %s, arrived before the test ended", grant, want)
		}
		if wakeHas(wake, grants.WakeExceptional) && slices.ContainsFunc(wake.Runs, func(run grants.WokenRun) bool {
			return run.Grant == grant && run.For == want
		}) {
			return wake
		}
	}
}

// stepStart returns the id of the next step the warden starts, and fails the test if none starts before the test's
// context ends.
func (r *stallWakeRig) stepStart(t *testing.T) string {
	t.Helper()
	var id string
	select {
	case id = <-r.steps.starts:
	case <-r.ctx.Done():
		t.Fatalf("no warden step started before the test ended")
	}
	return id
}

// stall reports the stall of grant, as its gate reports it, and returns the wake the broker sends for it.
func (r *stallWakeRig) stall(t *testing.T, grant string) grants.WardenWake {
	t.Helper()
	if err := r.broker.ReportStall(grant, stallWakeReport()); err != nil {
		t.Fatalf("ReportStall(%s): %v", grant, err)
	}
	return r.wakeFor(t, grant, grants.WakeForStall)
}

// endStall reports that the stall of grant has ended, which sends no wake.
func (r *stallWakeRig) endStall(t *testing.T, grant string) {
	t.Helper()
	if err := r.broker.ReportStall(grant, grants.StallReport{Ended: true}); err != nil {
		t.Fatalf("ReportStall(%s) ended: %v", grant, err)
	}
}

// rule hands wake to the warden, and waits for the drive to take up what the wake asks of it: the hand-offs to tasks,
// and the warden's step, if one starts, to end.
func (r *stallWakeRig) rule(wake grants.WardenWake) {
	r.warden.Wake(r.ctx, wake)
	r.warden.drives.Wait()
}

// TestStallWakeWardenHandsTaskRunToItsTask checks a stall wake for a run that names a task: the run is handed to its
// task's ruling, with the stall in its Woken, and no warden step starts.
func TestStallWakeWardenHandsTaskRunToItsTask(t *testing.T) {
	t.Parallel()
	r := newStallWakeRig(t)
	grant := r.grantRun(t, "cap-1", "T2", []string{"gradle", "test"})
	r.rule(r.stall(t, grant))

	handed := r.tasks.handed()
	if len(handed) != 1 || handed[0].Run.Grant != grant {
		t.Fatalf("%d runs handed to tasks, want the stalled run %s once", len(handed), grant)
	}
	if !handed[0].Run.Stalled {
		t.Errorf("run handed is not stalled, want the stall it was woken for")
	}
	want := []grants.WokenRun{
		{
			Grant:          grant,
			For:            grants.WakeForStall,
			Stall:          12 * time.Second,
			StallPoint:     9 * time.Second,
			StallPointRuns: 10,
		},
	}
	if !reflect.DeepEqual(handed[0].Woken, want) {
		t.Errorf("woken = %+v, want %+v", handed[0].Woken, want)
	}
	if started := r.steps.stepStarts(); len(started) != 0 {
		t.Errorf("%d warden steps started, want none: the stalled run has a task", len(started))
	}
}

// TestStallWakeWardenRulesRunWithoutTask checks a stall wake for a run that names no task: the warden's step rules on
// the run, and its prompt says the stall woke it.
func TestStallWakeWardenRulesRunWithoutTask(t *testing.T) {
	t.Parallel()
	r := newStallWakeRig(t)
	grant := r.grantRun(t, "cap-1", "", []string{"sleep", "9"})
	r.steps.queue(wardenDoneRow(exceptionalWaitReturn))
	r.rule(r.stall(t, grant))

	started := r.steps.stepStarts()
	if len(started) != 1 {
		t.Fatalf("%d warden steps started, want 1", len(started))
	}
	prompt := started[0].Prompt
	for _, want := range []string{
		"Exceptional runs you rule on (1)",
		"- Grant " + grant + ", mark none:",
		"  Woken by: the stall of 12s, past the stall point of 9s, which is read from 10 passing runs.",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	if handed := r.tasks.handed(); len(handed) != 0 {
		t.Errorf("%d runs handed to tasks, want none: the run has no task", len(handed))
	}
}

// TestStallWakeWardenSecondStallStartsNoRulingOnFirst checks two stalled runs on one host: the first's wake starts a
// ruling that lets it run, and the second's wake starts a ruling on the second alone, with the first left to its own
// look.
func TestStallWakeWardenSecondStallStartsNoRulingOnFirst(t *testing.T) {
	t.Parallel()
	r := newStallWakeRig(t)
	first := r.grantRun(t, "cap-1", "", []string{"sleep", "9"})
	second := r.grantRun(t, "cap-2", "", []string{"sleep", "8"})
	letRun := `{"status":"done","choice":"let_run","run":"` + first + `","nextCheckSeconds":60,"reason":"still going"}`
	r.steps.queue(wardenDoneRow(letRun))
	r.steps.queue(wardenDoneRow(exceptionalWaitReturn))
	r.rule(r.stall(t, first))
	r.rule(r.stall(t, second))

	started := r.steps.stepStarts()
	if len(started) != 2 {
		t.Fatalf("%d warden steps started, want 2: one for each stall", len(started))
	}
	prompt := started[1].Prompt
	if !strings.Contains(prompt, "Exceptional runs you rule on (1)") ||
		!strings.Contains(prompt, "- Grant "+second+", mark none:") {
		t.Errorf("second step's prompt does not rule on the second run alone:\n%s", prompt)
	}
	if strings.Contains(prompt, "- Grant "+first+", mark") {
		t.Errorf("second step's prompt rules on the first run again:\n%s", prompt)
	}
}

// TestStallWakeWardenStallEndedBeforeRulingIsRuledByNoOne checks a stall that ends after its wake is sent and before
// the warden takes it up: the run is ruled by no one, neither by its task nor by the warden's step.
func TestStallWakeWardenStallEndedBeforeRulingIsRuledByNoOne(t *testing.T) {
	t.Parallel()
	t.Run("run with no task", func(t *testing.T) {
		t.Parallel()
		r := newStallWakeRig(t)
		grant := r.grantRun(t, "cap-1", "", []string{"sleep", "9"})
		wake := r.stall(t, grant)
		r.endStall(t, grant)
		r.rule(wake)
		if started := r.steps.stepStarts(); len(started) != 0 {
			t.Errorf("%d warden steps started, want none: the stall ended before its ruling", len(started))
		}
		if handed := r.tasks.handed(); len(handed) != 0 {
			t.Errorf("%d runs handed to tasks, want none", len(handed))
		}
	})
	t.Run("run with a task", func(t *testing.T) {
		t.Parallel()
		r := newStallWakeRig(t)
		grant := r.grantRun(t, "cap-1", "T2", []string{"gradle", "test"})
		wake := r.stall(t, grant)
		r.endStall(t, grant)
		r.rule(wake)
		if handed := r.tasks.handed(); len(handed) != 0 {
			t.Errorf("%d runs handed to tasks, want none: the stall ended before its ruling", len(handed))
		}
		if started := r.steps.stepStarts(); len(started) != 0 {
			t.Errorf("%d warden steps started, want none", len(started))
		}
	})
}

// TestStallWakeWardenLookRuledAfterStallLifted checks a due look on a run whose stall mark was lifted: the look wakes
// the warden for the run, which has no mark, and the warden's step rules on it, saying the look woke it.
func TestStallWakeWardenLookRuledAfterStallLifted(t *testing.T) {
	t.Parallel()
	r := newStallWakeRig(t)
	grant := r.grantRun(t, "cap-1", "", []string{"go", "test", "./..."})
	r.stall(t, grant)
	r.endStall(t, grant)
	if err := r.broker.LookAgain(grant, time.Minute); err != nil {
		t.Fatalf("LookAgain(%s): %v", grant, err)
	}
	lookAt := r.clock.Now().Add(time.Minute)
	r.clock.advance(time.Minute)
	look := r.wakeFor(t, grant, grants.WakeForLook)
	if len(look.Runs) != 1 || look.Runs[0].Grant != grant || look.Runs[0].For != grants.WakeForLook ||
		!look.Runs[0].LookAt.Equal(lookAt) {
		t.Fatalf("look wake runs = %+v, want the look of %s due at %v", look.Runs, grant, lookAt)
	}
	run, ok := runOnBoard(r.broker.Board(stallWakeHost), grant)
	if !ok || run.Stalled || run.Mark != "" {
		t.Fatalf("board run = %+v (on board %v), want the run unstalled and unmarked", run, ok)
	}

	r.steps.queue(wardenDoneRow(exceptionalWaitReturn))
	r.rule(look)
	started := r.steps.stepStarts()
	if len(started) != 1 {
		t.Fatalf("%d warden steps started, want 1", len(started))
	}
	prompt := started[0].Prompt
	for _, want := range []string{
		"- Grant " + grant + ", mark none:",
		"  Woken by: the look an earlier ruling asked for, which fell due at " + lookAt.UTC().Format(time.RFC3339) + ".",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
}

// TestStallWakeWardenMergedWakesRuleEveryRunTheyName checks wakes that merge while a step runs: the step that starts
// for them rules on each run they name, with each WokenRun of each, and not again on the run the first step ruled on.
func TestStallWakeWardenMergedWakesRuleEveryRunTheyName(t *testing.T) {
	t.Parallel()
	r := newStallWakeRig(t)
	first := r.grantRun(t, "cap-1", "", []string{"sleep", "9"})
	second := r.grantRun(t, "cap-2", "", []string{"sleep", "8"})
	third := r.grantRun(t, "cap-3", "", []string{"sleep", "7"})
	firstWake := r.stall(t, first)
	secondWake := r.stall(t, second)
	thirdWake := r.stall(t, third)

	// The first wake's step runs until the test ends it, so the two wakes after it wait as pending and merge into one.
	r.warden.Wake(r.ctx, firstWake)
	running := r.stepStart(t)
	r.warden.Wake(r.ctx, secondWake)
	r.warden.Wake(r.ctx, thirdWake)
	r.steps.queue(wardenDoneRow(exceptionalWaitReturn))
	r.steps.end(running, wardenDoneRow(exceptionalWaitReturn))
	r.warden.drives.Wait()

	started := r.steps.stepStarts()
	if len(started) != 2 {
		t.Fatalf("%d warden steps started, want 2: the first wake's, then the merged pending wakes'", len(started))
	}
	prompt := started[1].Prompt
	for _, want := range []string{
		"Exceptional runs you rule on (2)",
		"- Grant " + second + ", mark none:",
		"- Grant " + third + ", mark none:",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("merged step's prompt lacks %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "- Grant "+first+", mark") {
		t.Errorf("merged step's prompt rules on the first run again:\n%s", prompt)
	}
	if n := strings.Count(prompt, "  Woken by: the stall of 12s"); n != 2 {
		t.Errorf("merged step's prompt names %d stalls, want 2:\n%s", n, prompt)
	}
}
