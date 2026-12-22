package grants

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// wardenClock is the clock of a warden test: Now reads it, and AfterFunc arms a timer that advance fires once the clock
// reaches the timer's time. No test waits on the wall clock.
type wardenClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*wardenTimer
}

// wardenTimer is a timer armed on a wardenClock: the time it is due, the function it runs, and whether it still waits.
type wardenTimer struct {
	at      time.Time
	f       func()
	pending bool
}

// newWardenClock returns a clock that reads fixedNow, with no timer armed.
func newWardenClock() *wardenClock {
	return &wardenClock{now: fixedNow()}
}

// Now returns the time the clock reads.
func (c *wardenClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// AfterFunc arms f to run once the clock has advanced by d. It returns the stop that ends the timer, as
// time.AfterFunc's does.
func (c *wardenClock) AfterFunc(d time.Duration, f func()) func() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	timer := &wardenTimer{at: c.now.Add(d), f: f, pending: true}
	c.timers = append(c.timers, timer)
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		wasPending := timer.pending
		timer.pending = false
		return wasPending
	}
}

// advance moves the clock forward by d. Each timer due on the way runs in order of its time, with the clock reading
// that time, and the clock ends at the target. A timer runs without the clock's lock held, since it may arm timers.
func (c *wardenClock) advance(d time.Duration) {
	c.mu.Lock()
	target := c.now.Add(d)
	c.mu.Unlock()
	for {
		c.mu.Lock()
		timer := c.dueLocked(target)
		if timer == nil {
			c.now = target
			c.mu.Unlock()
			return
		}
		timer.pending = false
		if timer.at.After(c.now) {
			c.now = timer.at
		}
		c.mu.Unlock()
		timer.f()
	}
}

// dueLocked returns the pending timer due earliest at or before target, or nil when none is due.
func (c *wardenClock) dueLocked(target time.Time) *wardenTimer {
	var due *wardenTimer
	for _, timer := range c.timers {
		if timer.pending && !timer.at.After(target) && (due == nil || timer.at.Before(due.at)) {
			due = timer
		}
	}
	return due
}

// pending returns how many timers still wait to fire.
func (c *wardenClock) pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, timer := range c.timers {
		if timer.pending {
			n++
		}
	}
	return n
}

// wardenWakes returns a wake for a broker's Config, which delivers each wake on the channel it returns.
func wardenWakes() (func(WardenWake), <-chan WardenWake) {
	wakes := make(chan WardenWake, 16)
	return func(w WardenWake) { wakes <- w }, wakes
}

// wardenBroker returns a broker on s whose commands run with env, whose clock is clock, and whose wakes go to wake,
// which may be nil. Its requests of each project expect the run times in runs. The broker is closed when the test ends.
func wardenBroker(
	t *testing.T, s *store.Store, env []string, clock *wardenClock, wake func(WardenWake), runs map[string]Expectation,
) *Broker {
	t.Helper()
	b := NewBroker(Config{
		Host: testHost, Store: s, Environ: commandEnv(env...), Now: clock.Now, Logger: slog.New(slog.DiscardHandler),
		AfterFunc: clock.AfterFunc, Wake: wake,
		Expect: func(_ context.Context, project, _, _ string, _ Kind, _ []string) (Expectation, error) {
			return runs[project], nil
		},
	})
	t.Cleanup(b.Close)
	return b
}

// secondRun returns the expectation of a run measured to take one second.
func secondRun() Expectation {
	return Expectation{RunUsec: time.Second.Microseconds(), Measured: true}
}

// captureRequest asks for one member of def for project, for a capture: a request with a Kind, which the warden counts.
func captureRequest(def pools.Pool, project string) Request {
	req := request(project, def, 1)
	req.Kind = KindCapture
	return req
}

// waitingID returns the id the broker queued the waiting request of project under.
func waitingID(t *testing.T, b *Broker, project string) string {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, w := range b.waiting {
		if w.req.Project == project {
			return w.id
		}
	}
	t.Fatalf("no request of project %s waits", project)
	return ""
}

// awaitGrant waits for the grant of c, whose next event must carry it.
func awaitGrant(t *testing.T, c *call) {
	t.Helper()
	if e := c.next(t); e.Grant == nil {
		t.Fatalf("event = %+v, want the grant", e)
	}
}

// wantReasons fails the test unless w is a wake of testHost for exactly reasons, with one Why line for each.
func wantReasons(t *testing.T, w WardenWake, reasons ...WakeReason) {
	t.Helper()
	if w.Host != testHost || !slices.Equal(w.Reasons, reasons) || len(w.Why) != len(reasons) {
		t.Fatalf("wake = %+v, want a wake of %s for reasons %v, with one Why line each", w, testHost, reasons)
	}
}

// wantNames fails the test unless the first Why line of w names the request with id.
func wantNames(t *testing.T, w WardenWake, id string) {
	t.Helper()
	if !strings.Contains(w.Why[0], "request "+id+" (") {
		t.Fatalf("Why = %q, want it to name request %s", w.Why[0], id)
	}
}

// wardenRig is a broker on a fake clock whose wakes arrive on wakes, with the pool fleet. f holds the files of the fake
// commands of a stuck rig (see newStuckRig).
type wardenRig struct {
	b     *Broker
	clock *wardenClock
	wakes <-chan WardenWake
	fleet pools.Pool
	f     fakes
}

// newWardenRig returns a rig whose fleet pool has one awake member, and whose requests of each project expect the run
// times in runs.
func newWardenRig(t *testing.T, runs map[string]Expectation) *wardenRig {
	t.Helper()
	clock := newWardenClock()
	wake, wakes := wardenWakes()
	return &wardenRig{
		b:     wardenBroker(t, openStore(t), nil, clock, wake, runs),
		clock: clock, wakes: wakes, fleet: awakePool(t, "fleet", 1, "m1"),
	}
}

// newStuckRig returns a rig whose fleet pool has one member that its status leaves unavailable: a request for it waits,
// and nothing runs.
func newStuckRig(t *testing.T) *wardenRig {
	t.Helper()
	f := newFakes(t)
	clock := newWardenClock()
	wake, wakes := wardenWakes()
	fleet := poolOf(t, "fleet", 1, []string{"m1"}, statusBody, failing, healthy)
	f.setMode(t, "m1", "down")
	return &wardenRig{
		b:     wardenBroker(t, openStore(t), f.env(), clock, wake, nil),
		clock: clock, wakes: wakes, fleet: fleet, f: f,
	}
}

// queue starts a capture of project under the rig's broker, and waits for its position: the request queues.
func (r *wardenRig) queue(t *testing.T, project string) *call {
	t.Helper()
	c := start(t.Context(), r.b, captureRequest(r.fleet, project))
	if e := c.next(t); e.Position < 1 {
		t.Fatalf("event of %s = %+v, want its queue position", project, e)
	}
	return c
}

// grantHolder starts the holder capture, of project "a", under a context it returns the cancel of, and waits for its
// grant. The member is awake only after its status runs, so the request waits on members with nothing running while
// the pool prepares it, and that wakes no one (see testWardenPreparingWakesNothing).
func (r *wardenRig) grantHolder(t *testing.T) (*call, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	c := start(ctx, r.b, captureRequest(r.fleet, "a"))
	if e := c.next(t); e.Position != 1 {
		t.Fatalf("holder event = %+v, want position 1", e)
	}
	awaitGrant(t, c)
	r.noWake(t)
	return c, cancel
}

// idOf returns the id of the waiting request of project.
func (r *wardenRig) idOf(t *testing.T, project string) string {
	t.Helper()
	return waitingID(t, r.b, project)
}

// flush waits until the broker's goroutines end, so every wake dispatched so far is on the wakes channel. The test
// calls it only when every member command has ended and no call of its own is still settling the broker.
func (r *wardenRig) flush() {
	r.b.commands.Wait()
}

// nextWake returns the wake the broker dispatched for the step the test just took. It fails the test if none is on the
// channel once the broker's goroutines end, so a fact that does not fire fails at once rather than waiting.
func (r *wardenRig) nextWake(t *testing.T) WardenWake {
	t.Helper()
	r.flush()
	select {
	case w := <-r.wakes:
		return w
	default:
		t.Fatal("warden not woken, want a wake")
		return WardenWake{}
	}
}

// noWake fails the test if the broker has delivered a wake the test has not taken.
func (r *wardenRig) noWake(t *testing.T) {
	t.Helper()
	r.flush()
	select {
	case w := <-r.wakes:
		t.Fatalf("warden woken %+v, want no wake", w)
	default:
	}
}

// TestWardenWakesOnNoProgress checks when the broker wakes a host's warden: once for nothing runs, when a request with
// a Kind waits and no granted run with a Kind holds on the host; once for behind forecast, when a waiting request has
// waited longer than the longest measured run among the runs on the host; and at each named check. A fact wakes once
// until progress, and progress with neither fact holding wakes nothing. The clock is a fake, so no test waits on the
// wall clock.
func TestWardenWakesOnNoProgress(t *testing.T) {
	t.Run("nothing runs", testWardenNothingRuns)
	t.Run("members being prepared wake nothing", testWardenPreparingWakesNothing)
	t.Run("behind forecast", testWardenBehindForecast)
	t.Run("named check", testWardenNamedCheck)
	t.Run("one wake per fact until progress", testWardenOneWakePerFact)
	t.Run("progress with neither fact wakes nothing", testWardenProgressWakesNothing)
	t.Run("why each wake fired", testWardenWhyEachWakeFired)
	t.Run("nil wake arms nothing", testWardenNilWakeArmsNothing)
	t.Run("close stops armed timers", testWardenCloseStopsTimers)
}

// testWardenNothingRuns checks that a request with a Kind that waits on a member its status left unavailable wakes the
// warden once, for nothing runs, with a Why line that names the request, and that a request queued behind it wakes
// nothing.
func testWardenNothingRuns(t *testing.T) {
	r := newStuckRig(t)
	r.queue(t, "a")
	w := r.nextWake(t)
	wantReasons(t, w, WakeNothingRuns)
	wantNames(t, w, r.idOf(t, "a"))
	// The status exits 1, so m1 is asleep, and its wake fails, which leaves m1 unavailable: nothing runs, and the request
	// waits on.
	awaitStatuses(t, r.b, r.f, 1)
	if state, _ := memberOf(t, r.b, "fleet", "m1"); state != Unavailable {
		t.Fatalf("m1 is %v, want unavailable after its failed wake", state)
	}
	r.queue(t, "b")
	r.noWake(t)
}

// testWardenPreparingWakesNothing checks that a request waiting on members the pool is preparing does not make nothing
// runs hold. On an idle host a request queues on a pool whose member's state is unknown: it waits on members while the
// member's status and then its admit run, with no run granted, and is granted when they end. That wait is the pool's
// own work and ends on its own, so the warden is not woken for it, neither while the commands run nor once the request
// is granted. A Kind request queued behind the granted run then waits with a run holding, which wakes no one either.
func testWardenPreparingWakesNothing(t *testing.T) {
	r := newWardenRig(t, nil)
	c := start(t.Context(), r.b, captureRequest(r.fleet, "a"))
	if e := c.next(t); e.Position != 1 {
		t.Fatalf("event = %+v, want position 1", e)
	}
	awaitGrant(t, c)
	r.noWake(t)
	r.queue(t, "b")
	r.noWake(t)
}

// testWardenBehindForecast checks that a request with a Kind waiting behind a granted run with a measured time wakes
// the warden for behind forecast once it has waited longer than that time, at the instant its timer fires.
func testWardenBehindForecast(t *testing.T) {
	r := newWardenRig(t, map[string]Expectation{"a": secondRun()})
	r.grantHolder(t)
	r.queue(t, "b")
	id := r.idOf(t, "b")
	if n := r.clock.pending(); n != 1 {
		t.Fatalf("%d timers pending, want the one behind-forecast timer", n)
	}
	r.clock.advance(2 * time.Second)
	w := r.nextWake(t)
	wantReasons(t, w, WakeBehindForecast)
	wantNames(t, w, id)
	if !w.At.After(fixedNow().Add(time.Second)) {
		t.Fatalf("woken at %v, want after the one second forecast", w.At)
	}
}

// testWardenNamedCheck checks that a named check wakes the warden with WakeCheck at the time it was asked for, that a
// later call replaces the check armed for the host, and that an after of zero clears it.
func testWardenNamedCheck(t *testing.T) {
	r := newWardenRig(t, nil)
	r.b.WardenCheck(testHost, time.Minute)
	r.b.WardenCheck(testHost, 5*time.Minute)
	r.clock.advance(time.Minute)
	r.noWake(t)
	r.clock.advance(4 * time.Minute)
	w := r.nextWake(t)
	wantReasons(t, w, WakeCheck)
	if !w.At.Equal(fixedNow().Add(5 * time.Minute)) {
		t.Fatalf("woken at %v, want the five minute check's time", w.At)
	}
	r.b.WardenCheck(testHost, time.Minute)
	r.b.WardenCheck(testHost, 0)
	if n := r.clock.pending(); n != 0 {
		t.Fatalf("%d timers pending after the check was cleared, want none", n)
	}
	r.clock.advance(time.Hour)
	r.noWake(t)
}

// testWardenOneWakePerFact checks that a request wakes the warden once for falling behind. A request behind a run's
// forecast wakes the warden once, however long it waits on, and a request queued behind it afterwards wakes nothing
// until it has waited past the forecast itself. When the run ends and the queue moves, the request still waiting has
// its forecast armed, and it wakes the warden once when it passes.
func testWardenOneWakePerFact(t *testing.T) {
	r := newWardenRig(t, map[string]Expectation{"a": secondRun(), "b": secondRun()})
	holder, cancel := r.grantHolder(t)
	waiter := r.queue(t, "b")
	idB := r.idOf(t, "b")
	r.clock.advance(2 * time.Second)
	first := r.nextWake(t)
	wantReasons(t, first, WakeBehindForecast)
	wantNames(t, first, idB)
	r.clock.advance(10 * time.Second)
	r.noWake(t)

	r.queue(t, "c")
	idC := r.idOf(t, "c")
	r.noWake(t)

	cancel()
	if err := holder.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("holder Acquire = %v, want context.Canceled", err)
	}
	awaitGrant(t, waiter)
	r.noWake(t)

	r.clock.advance(2 * time.Second)
	second := r.nextWake(t)
	wantReasons(t, second, WakeBehindForecast)
	wantNames(t, second, idC)
	r.clock.advance(10 * time.Second)
	r.noWake(t)
}

// testWardenProgressWakesNothing checks that progress with neither fact holding wakes nothing: a request queued behind
// a run is granted within its forecast once the run ends, so no fact holds, and the forecast timer is stopped.
func testWardenProgressWakesNothing(t *testing.T) {
	r := newWardenRig(t, map[string]Expectation{"a": secondRun()})
	holder, cancel := r.grantHolder(t)
	waiter := r.queue(t, "b")
	if n := r.clock.pending(); n != 1 {
		t.Fatalf("%d timers pending while the request waits, want the one behind-forecast timer", n)
	}
	cancel()
	if err := holder.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("holder Acquire = %v, want context.Canceled", err)
	}
	awaitGrant(t, waiter)
	r.noWake(t)
	if n := r.clock.pending(); n != 0 {
		t.Fatalf("%d timers pending once the queue moved, want the forecast stopped", n)
	}
	r.clock.advance(time.Hour)
	r.noWake(t)
}

// testWardenWhyEachWakeFired checks that each wake names only the fact that fired for it: a named check that fires
// while the nothing-runs fact is still held from its own wake carries the check alone.
func testWardenWhyEachWakeFired(t *testing.T) {
	r := newStuckRig(t)
	r.queue(t, "a")
	wantReasons(t, r.nextWake(t), WakeNothingRuns)
	awaitStatuses(t, r.b, r.f, 1)
	r.b.WardenCheck(testHost, 30*time.Second)
	r.clock.advance(30 * time.Second)
	w := r.nextWake(t)
	wantReasons(t, w, WakeCheck)
	if !strings.Contains(w.Why[0], "check on "+testHost) {
		t.Fatalf("Why = %q, want it to name the check on %s", w.Why[0], testHost)
	}
}

// testWardenNilWakeArmsNothing checks that a broker with no Config.Wake arms no timer, neither for a request waiting
// behind a measured run nor for a named check.
func testWardenNilWakeArmsNothing(t *testing.T) {
	clock := newWardenClock()
	b := wardenBroker(t, openStore(t), nil, clock, nil, map[string]Expectation{"a": secondRun()})
	fleet := awakePool(t, "fleet", 1, "m1")
	holder := start(t.Context(), b, captureRequest(fleet, "a"))
	if e := holder.next(t); e.Position != 1 {
		t.Fatalf("holder event = %+v, want position 1", e)
	}
	awaitGrant(t, holder)
	waiter := start(t.Context(), b, captureRequest(fleet, "b"))
	if e := waiter.next(t); e.Position != 1 {
		t.Fatalf("waiter event = %+v, want position 1", e)
	}
	b.WardenCheck(testHost, time.Minute)
	if n := clock.pending(); n != 0 {
		t.Fatalf("%d timers pending with no Config.Wake, want none", n)
	}
}

// testWardenCloseStopsTimers checks that Close stops the armed warden timers, the behind-forecast timer and a named
// check, so no timer fires after Close.
func testWardenCloseStopsTimers(t *testing.T) {
	r := newWardenRig(t, map[string]Expectation{"a": secondRun()})
	r.grantHolder(t)
	r.queue(t, "b")
	r.b.WardenCheck(testHost, time.Minute)
	if n := r.clock.pending(); n != 2 {
		t.Fatalf("%d timers pending, want the behind-forecast timer and the check", n)
	}
	r.b.Close()
	if n := r.clock.pending(); n != 0 {
		t.Fatalf("%d timers pending after Close, want none", n)
	}
	r.clock.advance(time.Hour)
	r.noWake(t)
}

// Three checks from the same project arrive while both members are
// starting. The third waits on the two reservations, not a stalled host.
func TestWardenCapDuringPreparation(t *testing.T) {
	t.Parallel()
	pool := awakePool(t, "gate", 2, "gate1", "gate2")
	req := captureRequest(pool, "example")
	queued := []*waiter{
		{req: req, reason: WaitMembers}, {req: req, reason: WaitMembers}, {req: req, reason: WaitCap},
	}
	key := req.Needs[0].poolOf()
	use := &poolUse{def: pool, running: 2}
	b := Broker{pools: map[poolKey]*poolUse{key: use}}
	if got := b.unpreparedLocked(queued); len(got) != 0 {
		t.Errorf("preparing members caused an idle wake for %d requests", len(got))
	}
	use.running = 0
	if got := b.unpreparedLocked(queued); len(got) != len(queued) {
		t.Fatalf("a stuck pool needs attention, got %d requests", len(got))
	}
}
