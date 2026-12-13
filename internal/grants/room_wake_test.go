package grants

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/pools"
)

// roomRig is a broker that samples its own host on a fake clock, whose warden wakes arrive on wakes and whose member
// command and sample ends arrive on ends. Its pool fleet has four awake members on testHost, and each request is
// expected to cost what expect gives its project. No test of it waits on the wall clock: the samples and the forecast
// fire as the clock advances, and the test waits only on the broker's signals.
type roomRig struct {
	b     *Broker
	clock *wardenClock
	hosts *admitHosts
	wakes <-chan WardenWake
	ends  <-chan struct{}
	fleet pools.Pool
}

// newRoomRig returns a rig whose host reads as state, and whose requests of each project expect what expect gives.
func newRoomRig(t *testing.T, state HostState, expect func(project string) Expectation) *roomRig {
	t.Helper()
	clock := newWardenClock()
	wake, wakes := wardenWakes()
	hosts := newAdmitHosts()
	hosts.set(testHost, state)
	b := NewBroker(Config{
		Host: testHost, Store: openStore(t), Environ: commandEnv(), Now: clock.Now,
		Logger: slog.New(slog.DiscardHandler), AfterFunc: clock.AfterFunc, Sample: hosts.sample, Wake: wake,
		Expect: func(_ context.Context, project, _, _ string, _ Kind, _ []string) (Expectation, error) {
			return expect(project), nil
		},
	})
	t.Cleanup(b.Close)
	return &roomRig{
		b: b, clock: clock, hosts: hosts, wakes: wakes, ends: endSignals(b),
		fleet: awakePool(t, "fleet", 4, "m1", "m2", "m3", "m4"),
	}
}

// queue starts a capture of project under ctx, takes its queue position, and waits until the broker is quiet, so it has
// decided whether the request is granted.
func (r *roomRig) queue(ctx context.Context, t *testing.T, project string) *call {
	t.Helper()
	c := start(ctx, r.b, captureRequest(r.fleet, project))
	if e := c.next(t); e.Position < 1 {
		t.Fatalf("event of %s = %+v, want its queue position", project, e)
	}
	r.quiet()
	return c
}

// grant queues a capture of project under a context it returns the cancel of, and takes its grant.
func (r *roomRig) grant(t *testing.T, project string) (*call, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	c := r.queue(ctx, t, project)
	awaitGrant(t, c)
	return c, cancel
}

// end ends the granted run of c by cancel, and waits until the broker is quiet.
func (r *roomRig) end(t *testing.T, c *call, cancel context.CancelFunc) {
	t.Helper()
	cancel()
	if err := c.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("Acquire = %v, want context.Canceled", err)
	}
	r.quiet()
}

// sampleAgain advances the clock by one sample interval, which fires the armed sample, and waits until the broker is
// quiet.
func (r *roomRig) sampleAgain() {
	r.clock.advance(sampleInterval)
	r.quiet()
}

// quiet waits until no member command and no host sample runs, then until each wake dispatched so far is on wakes.
func (r *roomRig) quiet() {
	awaitQuiet(r.b, r.ends)
	r.b.commands.Wait()
}

// next returns the wake on wakes, and fails the test when there is none. The test is quiet first.
func (r *roomRig) next(t *testing.T) WardenWake {
	t.Helper()
	select {
	case w := <-r.wakes:
		return w
	default:
		t.Fatal("warden not woken, want a wake")
		return WardenWake{}
	}
}

// none fails the test when a wake is on wakes. The test is quiet first.
func (r *roomRig) none(t *testing.T) {
	t.Helper()
	select {
	case w := <-r.wakes:
		t.Fatalf("warden woken %+v, want no wake", w)
	default:
	}
}

// reasonOf returns the reason the waiting request of project waits for.
func (r *roomRig) reasonOf(t *testing.T, project string) WaitReason {
	t.Helper()
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	for _, w := range r.b.waiting {
		if w.req.Project == project {
			return w.reason
		}
	}
	t.Fatalf("no request of project %s waits", project)
	return ""
}

// wantWaits fails the test unless the waiting request of project waits for want.
func (r *roomRig) wantWaits(t *testing.T, project string, want WaitReason) {
	t.Helper()
	if reason := r.reasonOf(t, project); reason != want {
		t.Fatalf("%s waits for %q, want %q", project, reason, want)
	}
}

// names reports whether a Why line of w names the request with id.
func names(w WardenWake, id string) bool {
	return strings.Contains(strings.Join(w.Why, "\n"), "request "+id+" (")
}

// roomSized is the expectation of a sized command that peaks at peak bytes and keeps cores cores busy, with no measured
// run time.
func roomSized(peak, cores int64) Expectation {
	return Expectation{PeakBytes: peak, CPUUsec: cores * 1_000_000, WorkUsec: 1_000_000, Measured: true}
}

// TestUnsizedRequestsAreAdmittedOnePerFreshReading checks the pacing of unsized requests on an idle machine with a
// reading: three queue at once, the first is granted on the reading, and each of the others waits with the reason
// awaiting a fresh reading until a sample taken after the grant before it comes in. None of them ends: the pace is the
// readings, not the runs. A sized request that queues right after an unsized grant is not paced, and is granted at
// once by room.
func TestUnsizedRequestsAreAdmittedOnePerFreshReading(t *testing.T) {
	state := admitState(admitMemory, 0)
	state.CPUs = 8
	r := newRoomRig(t, state, func(project string) Expectation {
		if project == "sized" {
			return roomSized(admitPeak, 2)
		}
		return Expectation{}
	})
	first := r.queue(t.Context(), t, "a")
	second := r.queue(t.Context(), t, "b")
	third := r.queue(t.Context(), t, "c")
	awaitGrant(t, first)
	r.wantWaits(t, "b", WaitFreshReading)
	r.wantWaits(t, "c", WaitFreshReading)

	r.sampleAgain()
	awaitGrant(t, second)
	r.wantWaits(t, "c", WaitFreshReading)

	sized := r.queue(t.Context(), t, "sized")
	awaitGrant(t, sized)
	r.wantWaits(t, "c", WaitFreshReading)

	r.sampleAgain()
	awaitGrant(t, third)
	if running := r.b.Board(testHost).Running; len(running) != 4 {
		t.Fatalf("%d runs on %s, want all four running: none ended for another to start", len(running), testHost)
	}
}

// TestRoomUnusedWakesTheWardenOncePerRequest checks the room-unused wake, and the admit that answers it. A holder runs
// and its whole peak is counted, so a second request waits for memory though the host's reading has room for it: the
// warden is woken once for it, with one run running, and the line names the request, what it expects and what the
// reading shows. Further samples of the same state, a third request's own wake, and runs that start and end around
// them wake no one for it again. An admit of both waiting requests in one call then grants both, though the engine
// still counts no room for them, and the board shows the ruling on each run.
func TestRoomUnusedWakesTheWardenOncePerRequest(t *testing.T) {
	state := admitState(unreadMemory, 0)
	r := newRoomRig(t, state, func(project string) Expectation {
		if project == "small" {
			return Expectation{PeakBytes: 50, Measured: true}
		}
		return Expectation{PeakBytes: admitPeak, Measured: true}
	})
	r.grant(t, "a")
	r.none(t)

	second := r.queue(t.Context(), t, "b")
	r.wantWaits(t, "b", WaitMemory)
	idB := waitingID(t, r.b, "b")
	w := r.next(t)
	wantReasons(t, w, WakeRoomUnused)
	for _, want := range []string{
		"room unused on " + testHost + ": request " + idB + " (b, capture, waiting on memory) expects cores 0, memory " +
			"300 bytes, GPUs 0 and VRAM 0 bytes",
		"the reading of " + testHost + " shows cores 0, memory 400 bytes, GPUs 0 and VRAM 0 bytes free",
		"granted runs with a kind on " + testHost + ": 1",
	} {
		if !strings.Contains(w.Why[0], want) {
			t.Errorf("Why = %q, want it to hold %q", w.Why[0], want)
		}
	}
	r.sampleAgain()
	r.sampleAgain()
	r.none(t)

	third := r.queue(t.Context(), t, "c")
	r.wantWaits(t, "c", WaitMemory)
	idC := waitingID(t, r.b, "c")
	w = r.next(t)
	wantReasons(t, w, WakeRoomUnused)
	if !names(w, idC) || names(w, idB) {
		t.Fatalf("Why = %q, want it to name request %s and not request %s again", w.Why, idC, idB)
	}

	small, endSmall := r.grant(t, "small")
	r.none(t)
	r.end(t, small, endSmall)
	r.sampleAgain()
	r.none(t)

	rulings := []AdmitRuling{
		{Request: idB, Maker: "warden", Reason: "the holder uses none of its peak"},
		{Request: idC, Maker: "warden", Reason: "the holder uses none of its peak"},
	}
	if err := r.b.Admit(rulings); err != nil {
		t.Fatalf("Admit: %v", err)
	}
	awaitGrant(t, second)
	awaitGrant(t, third)
	r.quiet()
	board := r.b.Board(testHost)
	if len(board.Waiting) != 0 || len(board.Running) != 3 {
		t.Fatalf("board = %+v, want nothing waiting and three runs", board)
	}
	admits := map[string]AdmitRuling{}
	for _, run := range board.Running {
		admits[run.Project] = run.Admit
	}
	if admits["a"] != (AdmitRuling{}) || admits["b"] != rulings[0] || admits["c"] != rulings[1] {
		t.Fatalf("rulings on the runs = %+v, want b and c admitted by %+v and a by none", admits, rulings)
	}

	err := r.b.Admit([]AdmitRuling{{Request: idB, Maker: "warden", Reason: "it runs already"}})
	if !errors.Is(err, ErrNotWaiting) {
		t.Fatalf("Admit of a request that does not wait = %v, want ErrNotWaiting", err)
	}
}

// TestRoomUnusedWakesAgainWhenTheRequestsOwnWaitChanges checks that a request wakes the warden again for room unused
// only when its own wait changes. It waits for memory behind a holder while the reading has room, and wakes the warden
// once. Then the host's memory grows, so the request waits for cores instead, which the reading also has: it is a new
// wait of its own, and it wakes the warden once more. Samples of that state wake no one again.
func TestRoomUnusedWakesAgainWhenTheRequestsOwnWaitChanges(t *testing.T) {
	state := admitState(unreadMemory, 0)
	state.CPUs = 4
	r := newRoomRig(t, state, func(project string) Expectation {
		if project == "b" {
			return roomSized(admitPeak, 3)
		}
		return roomSized(admitPeak, 2)
	})
	r.grant(t, "a")
	r.none(t)
	r.queue(t.Context(), t, "b")
	r.wantWaits(t, "b", WaitMemory)
	wantReasons(t, r.next(t), WakeRoomUnused)
	r.sampleAgain()
	r.none(t)

	r.hosts.update(func(s *HostState) { s.MemAvailable = admitMemory })
	r.sampleAgain()
	r.wantWaits(t, "b", WaitCores)
	w := r.next(t)
	wantReasons(t, w, WakeRoomUnused)
	if want := "waiting on cores) expects cores 3,"; !strings.Contains(w.Why[0], want) {
		t.Errorf("Why = %q, want it to hold %q", w.Why[0], want)
	}
	r.sampleAgain()
	r.sampleAgain()
	r.none(t)
}

// TestBehindForecastWakesTheWardenOncePerRequest checks that a starved request wakes the warden once for falling
// behind, however many runs are admitted and end around it. A request too large for the host's memory waits behind
// one-second runs: it wakes the warden once when it passes the forecast. Runs that start and end after that are progress
// on the host, and change nothing for the starved request, so they wake no one. A second request that falls behind
// wakes the warden once more, for itself alone.
func TestBehindForecastWakesTheWardenOncePerRequest(t *testing.T) {
	small := Expectation{PeakBytes: 100, RunUsec: 1_000_000, Measured: true}
	r := newRoomRig(t, admitState(unreadMemory, 0), func(project string) Expectation {
		if strings.HasPrefix(project, "big") {
			return Expectation{PeakBytes: 500, Measured: true}
		}
		return small
	})
	run1, end1 := r.grant(t, "s1")
	r.none(t)

	r.queue(t.Context(), t, "big-1")
	r.wantWaits(t, "big-1", WaitMemory)
	idFirst := waitingID(t, r.b, "big-1")
	r.none(t)
	r.clock.advance(2 * time.Second)
	r.quiet()
	w := r.next(t)
	wantReasons(t, w, WakeBehindForecast)
	if !names(w, idFirst) {
		t.Fatalf("Why = %q, want it to name request %s", w.Why, idFirst)
	}

	run2, end2 := r.grant(t, "s2")
	r.none(t)
	r.end(t, run1, end1)
	r.none(t)
	run3, end3 := r.grant(t, "s3")
	r.end(t, run2, end2)
	r.sampleAgain()
	r.sampleAgain()
	r.none(t)

	r.queue(t.Context(), t, "big-2")
	r.wantWaits(t, "big-2", WaitMemory)
	idSecond := waitingID(t, r.b, "big-2")
	r.none(t)
	r.clock.advance(2 * time.Second)
	r.quiet()
	w = r.next(t)
	wantReasons(t, w, WakeBehindForecast)
	if !names(w, idSecond) || names(w, idFirst) {
		t.Fatalf("Why = %q, want it to name request %s and not request %s again", w.Why, idSecond, idFirst)
	}

	_, end4 := r.grant(t, "s4")
	defer end4()
	r.end(t, run3, end3)
	r.sampleAgain()
	r.none(t)
}

// Let every pool command finish before the first sample. The next settle is
// already on its way and will grant the request without a warden ruling.
func TestFirstSampleInFlightDoesNotWakeIdleWarden(t *testing.T) {
	r := newRoomRig(t, admitState(admitMemory, 0), func(string) Expectation {
		return Expectation{PeakBytes: admitPeak, Measured: true}
	})
	c := func() *call {
		r.hosts.mu.Lock()
		defer r.hosts.mu.Unlock()
		queued := start(t.Context(), r.b, captureRequest(r.fleet, "a"))
		if e := queued.next(t); e.Position != 1 {
			t.Fatalf("event = %+v, want position 1", e)
		}
		for commandsInFlight(r.b) != 0 {
			<-r.ends
		}
		r.wantWaits(t, "a", WaitHostUnread)
		return queued
	}()
	r.quiet()
	awaitGrant(t, c)
	r.none(t)
}

// TestUnsizedWithNoReadingWakesTheWardenOnce checks an unsized request judged on a machine with no reading: it waits
// with the reason unsized with no reading, and wakes the warden once for it, since nothing the engine reads will admit it.
// Further samples wake no one again, and an admit grants it.
func TestUnsizedWithNoReadingWakesTheWardenOnce(t *testing.T) {
	r := newRoomRig(t, admitState(admitMemory, 0), func(project string) Expectation {
		if project == "far" {
			return Expectation{Machine: "far-box"}
		}
		return Expectation{PeakBytes: admitPeak, Measured: true}
	})
	r.grant(t, "a")
	r.none(t)

	far := r.queue(t.Context(), t, "far")
	r.wantWaits(t, "far", WaitNoReading)
	id := waitingID(t, r.b, "far")
	w := r.next(t)
	wantReasons(t, w, WakeNoReading)
	if !names(w, id) {
		t.Fatalf("Why = %q, want it to name request %s", w.Why, id)
	}
	r.sampleAgain()
	r.sampleAgain()
	r.none(t)

	if err := r.b.Admit([]AdmitRuling{{Request: id, Maker: "warden", Reason: "far-box is idle"}}); err != nil {
		t.Fatalf("Admit: %v", err)
	}
	awaitGrant(t, far)
}
