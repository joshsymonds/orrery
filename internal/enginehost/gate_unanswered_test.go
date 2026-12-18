package enginehost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleettest"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// The names of the unanswered re-attach test's hosts and broker: the gate's host is lateAgent, the fleet host whose
// holder withholds its answer, and the broker runs on the controller.
const (
	unansweredHost       = lateAgent
	unansweredController = "controller"
)

// unansweredNormal is the normal run time of the restored grant's command, so its exceptional points are the ones
// grants.ExceptionalPoints gives it.
const unansweredNormal = time.Minute

// unansweredGranted returns when the restored grant was granted.
func unansweredGranted() time.Time {
	return time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
}

// unansweredClock is the broker's clock in the test. Now is its time, and AfterFunc sets a timer that fires when Advance
// moves the clock to the timer's due time. Nothing waits on the wall clock.
type unansweredClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*unansweredTimer
}

// unansweredTimer is a timer of unansweredClock: it runs f at due, unless it is stopped first.
type unansweredTimer struct {
	due     time.Time
	f       func()
	stopped bool
	fired   bool
}

// newUnansweredClock returns a clock at now with no timers set.
func newUnansweredClock(now time.Time) *unansweredClock {
	return &unansweredClock{now: now}
}

// Now returns the clock's time.
func (c *unansweredClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// AfterFunc sets a timer that runs f once the clock has moved d on. Its stop returns whether it stopped the timer before
// it fired.
func (c *unansweredClock) AfterFunc(d time.Duration, f func()) func() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	timer := &unansweredTimer{due: c.now.Add(d), f: f}
	c.timers = append(c.timers, timer)
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		if timer.stopped || timer.fired {
			return false
		}
		timer.stopped = true
		return true
	}
}

// Advance moves the clock on by d and runs each timer that is due. The timers run with the clock's lock released, since
// a timer's function calls back into the broker, which reads the clock.
func (c *unansweredClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []func()
	for _, timer := range c.timers {
		if !timer.stopped && !timer.fired && !timer.due.After(c.now) {
			timer.fired = true
			due = append(due, timer.f)
		}
	}
	c.mu.Unlock()
	for _, f := range due {
		f()
	}
}

// unansweredNever is a timer that never fires, for the watch and the warden's retries, which the test does not wait on.
func unansweredNever(time.Duration) <-chan time.Time {
	return make(chan time.Time)
}

// unansweredGate is a gate launched on the lateAgent host under a holder whose lock it holds, with its holder stopped, so
// the holder keeps its lock and never answers its re-attach. remote is the gate's run on that host.
type unansweredGate struct {
	fleet   *fleettest.Fleet
	dir     string
	pids    holder.Pids
	counter string
	release string
	remote  gateRun
}

// releaseGate lets the gate's child finish, so it prints its output and exits with status 3.
func (g unansweredGate) releaseGate(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(g.release, nil, 0o600); err != nil {
		t.Fatalf("release the gate: %v", err)
	}
}

// startUnansweredGate launches the gate on the lateAgent host, detaches it, and stops its holder. The holder is resumed
// when the test ends, so the cleanups can end it.
func startUnansweredGate(t *testing.T) unansweredGate {
	t.Helper()
	fleet := fleettest.Start(t, lateAgent)
	stateDir := fleet.StateDirs[lateAgent]
	counter := filepath.Join(t.TempDir(), "counter")
	release := filepath.Join(t.TempDir(), "release")
	run := gateReadoptRun(t, stateDir, "late", counter, release)
	gateDetachedRun(t, &fakeGatePools{}, run, counter)
	dir := filepath.Join(stateDir, "holders", "late")
	pids := holderPids(t, dir)
	if err := syscall.Kill(pids.Holder, syscall.SIGSTOP); err != nil {
		t.Fatalf("stop holder %d: %v", pids.Holder, err)
	}
	t.Cleanup(func() {
		if err := syscall.Kill(pids.Holder, syscall.SIGCONT); err != nil && !errors.Is(err, syscall.ESRCH) {
			t.Errorf("resume holder %d: %v", pids.Holder, err)
		}
	})
	// A gate launched on the agent runs in a directory under the agent's root, which the agent serves launches in.
	work := filepath.Join(fleet.Roots[lateAgent], "gate")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatalf("make the gate's directory: %v", err)
	}
	remote := run
	remote.Host = fleet.Holders[lateAgent].Exec()
	remote.Dir = work
	return unansweredGate{fleet: fleet, dir: dir, pids: pids, counter: counter, release: release, remote: remote}
}

// unansweredGrantRow is the grant the restart leaves in the store for the gate: it names the gate's holder directory on
// the gate's host, and its member is held. A store row keeps the kind of its grant, but no labels or run time of it.
func unansweredGrantRow(dir string) store.GrantRow {
	return store.GrantRow{
		ID:        lateGrant,
		Project:   "orrery",
		Holder:    dir,
		Host:      unansweredHost,
		ClientPID: os.Getpid(),
		Kind:      string(grants.KindStepGate),
		Command:   []string{"gate", "late"},
		Pools:     `[{"name":"gpu","host":"` + unansweredHost + `","cap":1,"members":["gpu-1"],"status":["/bin/sh","-c","exit 0"],"statusLimit":5000000000,"wake":["/bin/sh","-c","exit 0"],"wakeLimit":5000000000,"admit":["/bin/sh","-c","exit 0"],"admitLimit":5000000000}]`,
		Members:   []store.GrantMember{{Host: unansweredHost, Pool: "gpu", Member: "gpu-1"}},
		Granted:   unansweredGranted(),
	}
}

// unansweredRequest is the request the re-adoption of the gate makes: the step gate of task, or of no task, on the gate's
// host, as the caller of a step gate sets it.
func unansweredRequest(task string) grants.Request {
	req := gateGrantRequest()
	req.Kind = grants.KindStepGate
	req.Epic, req.Ref, req.Task = "epic-a", "step-9", task
	req.Repository, req.Workspace = "/repos/epic-a", "/repos/epic-a/work"
	req.Host = unansweredHost
	req.Limit = time.Minute
	return req
}

// unansweredPlanner is the planner of a task's run in the test. It records each run it is handed, and carries out the
// choice it is given on the broker, as the build's planner carries out a ruling (carryRuling).
type unansweredPlanner struct {
	control RunControl
	choice  ExceptionalChoice

	mu     sync.Mutex
	handed []ExceptionalRun
}

// Exceptional records the run and carries out the planner's choice on it.
func (p *unansweredPlanner) Exceptional(_ context.Context, run ExceptionalRun) error {
	p.mu.Lock()
	p.handed = append(p.handed, run)
	p.mu.Unlock()
	grant := run.Run.Grant
	switch p.choice {
	case ExceptionalRerun:
		return p.control.StopRun(grants.RunStop{Grant: grant, Reason: "past its failure point"})
	case ExceptionalStop:
		return p.control.StopRun(grants.RunStop{Grant: grant, End: true, Reason: "the run is stopped"})
	case ExceptionalLetRun:
		return p.control.LookAgain(grant, time.Minute)
	case ExceptionalHandoff, ExceptionalRecovery:
		return fmt.Errorf("the test planner has no fleet control for %s", grant)
	case ExceptionalMove:
		return fmt.Errorf("the test planner rules no move on %s", grant)
	}
	return fmt.Errorf("the planner offers no choice %s", p.choice)
}

// handedRuns returns the runs the planner was handed, in order.
func (p *unansweredPlanner) handedRuns() []ExceptionalRun {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]ExceptionalRun(nil), p.handed...)
}

// unansweredStepRow returns the row of a warden step that ends done with choice on the run of lateGrant.
func unansweredStepRow(choice ExceptionalChoice) store.StepRow {
	return wardenDoneRow(fmt.Sprintf(
		`{"status":"done","choice":%q,"run":%q,"reason":"the run is past its failure point","nextCheckSeconds":60}`,
		choice, lateGrant,
	))
}

// unansweredRunOf returns the run of lateGrant on the gate's host's board, and whether the board holds one.
func unansweredRunOf(broker *grants.Broker) (grants.BoardRun, bool) {
	for _, run := range broker.Board(unansweredHost).Running {
		if run.Grant == lateGrant {
			return run, true
		}
	}
	return grants.BoardRun{}, false
}

// unansweredCounter returns how many times the gate's child has started, from its counter file.
func unansweredCounter(t *testing.T, counter string) int {
	t.Helper()
	data, err := os.ReadFile(counter)
	if err != nil {
		t.Fatalf("read the gate's counter: %v", err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("counter %q: %v", data, err)
	}
	return n
}

// TestGateUnansweredRuled re-adopts a gate after a restart, through a broker that restores its grant, while the gate's
// holder holds its lock and withholds its answer. The reclaimed grant is a granted run of its kind on its host's board,
// with its points counted from its grant. Moving the broker's clock past the failure point marks the run and wakes the
// warden, and the ExceptionalRun its task's planner is handed, or the warden's step for a run with no task, says the
// holder holds its lock and has not answered its re-attach, and since when. A rerun or stop ruling ends the wait and
// the gate, as it ends a running gate. A let_run leaves the gate waiting until its holder answers.
func TestGateUnansweredRuled(t *testing.T) {
	t.Parallel()
	t.Run("task rerun", func(t *testing.T) {
		t.Parallel()
		runUnansweredRuled(t, true, ExceptionalRerun)
	})
	t.Run("task stop", func(t *testing.T) {
		t.Parallel()
		runUnansweredRuled(t, true, ExceptionalStop)
	})
	t.Run("task let run", func(t *testing.T) {
		t.Parallel()
		runUnansweredRuled(t, true, ExceptionalLetRun)
	})
	t.Run("warden rerun", func(t *testing.T) {
		t.Parallel()
		runUnansweredRuled(t, false, ExceptionalRerun)
	})
	t.Run("warden let run", func(t *testing.T) {
		t.Parallel()
		runUnansweredRuled(t, false, ExceptionalLetRun)
	})
}

// runUnansweredRuled runs the scenario of TestGateUnansweredRuled for one ruling: on a run with a task when hasTask, which
// its planner rules on, and on a run with no task otherwise, which the warden rules on.
func runUnansweredRuled(t *testing.T, hasTask bool, choice ExceptionalChoice) {
	t.Helper()
	g := startUnansweredGate(t)
	ctx := t.Context()
	clock := newUnansweredClock(unansweredGranted())
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(ctx, path, storetest.NoSync())
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := st.Close(); closeErr != nil {
			t.Errorf("close the store: %v", closeErr)
		}
	})
	wakes := make(chan grants.WardenWake, 64)
	broker := grants.NewBroker(grants.Config{
		Host:      unansweredController,
		Store:     st,
		Now:       clock.Now,
		AfterFunc: clock.AfterFunc,
		Normal: func(context.Context, grants.NormalQuery) (time.Duration, int, error) {
			return unansweredNormal, 12, nil
		},
		Wake: func(wake grants.WardenWake) { wakes <- wake },
	})
	t.Cleanup(broker.Close)
	if err = st.AddGrant(ctx, unansweredGrantRow(g.dir)); err != nil {
		t.Fatalf("store the grant of the gate: %v", err)
	}
	if err = broker.Restore(ctx); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	live := NewLiveRuns(broker.ReportMachine)
	planner := &unansweredPlanner{control: broker, choice: choice}
	steps := newWardenFakeSteps()
	if !hasTask {
		steps.queue(unansweredStepRow(choice))
	}
	warden := NewWarden(WardenConfig{
		Broker:     broker,
		Owner:      &wardenFakeOwner{},
		Steps:      steps,
		Store:      &wardenFakeStore{history: map[string][]store.ProcessRun{}},
		HostLoad:   func(context.Context, string) (node.Load, error) { return node.Load{LoadPercent: 150}, nil },
		Getenv:     wardenTestGetenv(t),
		Now:        clock.Now,
		After:      unansweredNever,
		Tasks:      planner,
		Live:       live,
		Controller: wardenTestController,
		Home:       func(context.Context) (string, error) { return wardenTestHome, nil },
	})

	task := ""
	if hasTask {
		task = "T1"
	}
	remote := g.remote
	remote.Live = live
	remote.After = unansweredNever
	outcomes := make(chan lateOutcome, 1)
	go func() {
		result, readErr := readoptGrantedGate(ctx, broker, unansweredRequest(task), remote, lateGrant)
		outcomes <- lateOutcome{result: result, err: readErr}
	}()
	ended, readopted := waittest.Closed(outcomes)

	// The holder withholds its answer past one attempt, so its follow reports the wait the attempt began at.
	g.fleet.AwaitAttachWaits(t, lateAgent, holder.AttachTimeout, 1, ended)
	since := g.fleet.AttachClockNow(t, lateAgent)
	g.fleet.AdvanceAttachClock(t, lateAgent, holder.AttachTimeout)
	g.fleet.AwaitAttachWaits(t, lateAgent, holder.AttachTimeout, 2, ended)
	waittest.Until(t, ended, "the holder's unanswered re-attach is reported", func() bool {
		got, ok := live.Live(ctx, lateGrant)
		return ok && got.AttachWait.Waiting
	})
	if got, _ := live.Live(ctx, lateGrant); !got.AttachWait.Since.Equal(since) {
		t.Fatalf("attach wait since %v, want the start of the first attempt, %v", got.AttachWait.Since, since)
	}

	// The reclaimed grant is a granted run of its kind on its host's board, and its points are counted from its grant.
	waittest.Until(t, ended, "the reclaimed grant has its exceptional points", func() bool {
		run, ok := unansweredRunOf(broker)
		return ok && run.Point > 0
	})
	run, _ := unansweredRunOf(broker)
	failure, disaster := grants.ExceptionalPoints(unansweredNormal)
	if run.Kind != grants.KindStepGate || run.Epic != "epic-a" || run.Task != task ||
		!run.Since.Equal(unansweredGranted()) || run.Point != failure || run.Disaster != disaster || run.Mark != "" {
		t.Fatalf("board run %+v, want a step gate of epic-a, task %q, granted at %v, points %v and %v, unmarked",
			run, task, unansweredGranted(), failure, disaster)
	}

	// The clock passes the failure point: the run is marked and the warden is woken for it.
	clock.Advance(failure)
	wake := unansweredWakeFor(t, wakes, grants.WakeExceptional, ended)
	if wake.Host != unansweredHost {
		t.Fatalf("exceptional wake for host %q, want %q", wake.Host, unansweredHost)
	}
	if run, _ := unansweredRunOf(broker); run.Mark != grants.MarkFailure {
		t.Fatalf("run mark %q after the failure point, want %q", run.Mark, grants.MarkFailure)
	}
	warden.Wake(ctx, wake)

	// Each ruling is given the run with the wait its holder has.
	if hasTask {
		waittest.Until(t, ended, "the planner is handed the run", func() bool {
			return len(planner.handedRuns()) == 1
		})
		handed := planner.handedRuns()[0]
		if !handed.AttachWait.Waiting || !handed.AttachWait.Since.Equal(since) {
			t.Fatalf("planner handed attach wait %+v, want waiting since %v", handed.AttachWait, since)
		}
	} else {
		started := <-steps.starts
		prompt := steps.stepStarts()[0].Prompt
		want := "Its holder holds its lock and has not answered its re-attach, since " +
			since.UTC().Format(time.RFC3339)
		if !strings.Contains(prompt, want) || !strings.Contains(prompt, "- Grant "+lateGrant+", mark failure") {
			t.Fatalf("step %s prompt lacks %q or the marked run:\n%s", started, want, prompt)
		}
	}

	unansweredRuling(t, g, choice, broker, live, readopted, ended)
}

// unansweredWakeFor receives the wakes of the broker until one names reason, and returns it.
func unansweredWakeFor(
	t *testing.T, wakes <-chan grants.WardenWake, reason grants.WakeReason, ended <-chan struct{},
) grants.WardenWake {
	t.Helper()
	for {
		select {
		case wake := <-wakes:
			for _, got := range wake.Reasons {
				if got == reason {
					return wake
				}
			}
		case <-ended:
			t.Fatalf("the re-adoption returned before the broker woke the warden with %s", reason)
		}
	}
}

// requireEnded checks that the holder the gate was re-adopted with, and the child it runs, have been killed, so the lock
// that holder held is free. Its holder and child are the ones its pids record names.
func requireEnded(t *testing.T, g unansweredGate) {
	t.Helper()
	if running, err := holder.Running(g.pids.Holder, g.pids.HolderStart); err != nil || running {
		t.Fatalf("holder %d running = %v, err %v after the ruling, want it killed", g.pids.Holder, running, err)
	}
	if running, err := holder.Running(g.pids.Child, g.pids.ChildStart); err != nil || running {
		t.Fatalf("child %d running = %v, err %v after the ruling, want it killed", g.pids.Child, running, err)
	}
}

// unansweredRuling checks what choice did to the re-adopted gate, and finishes the gate. The gate's holder answers a
// let_run once it is resumed and the attach clock passes its retry, and its child is then released to end.
func unansweredRuling(
	t *testing.T, g unansweredGate, choice ExceptionalChoice, broker *grants.Broker, live *LiveRuns,
	readopted <-chan lateOutcome, ended <-chan struct{},
) {
	t.Helper()
	switch choice {
	case ExceptionalRerun:
		// The rerun ends the wait and the gate, and the gate runs again on its grant under a new holder.
		waittest.Until(t, ended, "the gate starts its rerun", func() bool {
			return unansweredCounter(t, g.counter) == 2
		})
		requireEnded(t, g)
		g.releaseGate(t)
		got := <-readopted
		if got.err != nil || got.result.Exit != 3 || !strings.Contains(got.result.Stdout, "done") {
			t.Fatalf("rerun outcome = %+v, %v, want the rerun's exit 3 and its output", got.result, got.err)
		}
	case ExceptionalStop:
		got := <-readopted
		if got.err != nil || !got.result.TimedOut || !strings.Contains(got.result.Reason, "stopped by a ruling") {
			t.Fatalf("stop outcome = %+v, %v, want the gate killed by its ruling", got.result, got.err)
		}
		requireEnded(t, g)
		if live, err := holder.Live(g.dir); err != nil || live {
			t.Fatalf("holder of %s live = %v, err %v after stop, want none", g.dir, live, err)
		}
		if _, ok := unansweredRunOf(broker); ok {
			t.Fatalf("the stop ended the gate, but its run is still granted on the board")
		}
		if unansweredCounter(t, g.counter) != 1 {
			t.Fatalf("the gate ran again after the stop ended it")
		}
	case ExceptionalLetRun:
		// The look is set and the gate waits: its holder still holds its lock, and its run is still granted and marked.
		select {
		case <-ended:
			t.Fatalf("the re-adoption returned after let_run, while its holder withheld its answer")
		default:
		}
		if run, ok := unansweredRunOf(broker); !ok || run.Mark != grants.MarkFailure {
			t.Fatalf("after let_run the run is %+v (granted %t), want it still granted and marked failure", run, ok)
		}
		if running, err := holder.Live(g.dir); err != nil || !running {
			t.Fatalf("holder of %s live = %v, err %v after let_run, want its lock still held", g.dir, running, err)
		}
		if running, err := holder.Running(g.pids.Holder, g.pids.HolderStart); err != nil || !running {
			t.Fatalf("holder %d running = %v, err %v after let_run, want it not killed", g.pids.Holder, running, err)
		}
		if err := syscall.Kill(g.pids.Holder, syscall.SIGCONT); err != nil {
			t.Fatalf("resume holder %d: %v", g.pids.Holder, err)
		}
		g.fleet.AdvanceAttachClock(t, lateAgent, holder.AttachTimeout)
		waittest.Until(t, ended, "the holder's attach is answered", func() bool {
			wait, ok := live.Live(t.Context(), lateGrant)
			return ok && !wait.AttachWait.Waiting
		})
		g.releaseGate(t)
		got := <-readopted
		if got.err != nil || got.result.Exit != 3 || !strings.Contains(got.result.Stdout, "done") {
			t.Fatalf("let_run outcome = %+v, %v, want the gate's exit 3 and its output", got.result, got.err)
		}
	case ExceptionalMove, ExceptionalHandoff, ExceptionalRecovery:
		t.Fatalf("%s is not a ruling on a run that waits on its holder in this test", choice)
	}
}
