package grants

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// fleetWakeRecorder collects the fleet wakes a broker delivers to its OnFleetWake function.
type fleetWakeRecorder struct {
	mu    sync.Mutex
	wakes []FleetWake
}

// record is the function a test broker's OnFleetWake sets: it keeps the wake.
func (r *fleetWakeRecorder) record(w FleetWake) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.wakes = append(r.wakes, w)
}

// settled returns the fleet wakes delivered so far. It first waits until no member command or host sample runs, and
// until each wake those started has been delivered, so every wake the last event caused is among them.
func (r *fleetWakeRecorder) settled(t *testing.T, b *Broker, ends <-chan struct{}) []FleetWake {
	t.Helper()
	awaitQuiet(b, ends)
	b.commands.Wait()
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.wakes)
}

// wantFleetWakes fails the test unless got holds one wake for each of want, in order, and each has the reasons given.
func wantFleetWakes(t *testing.T, got []FleetWake, want ...[]FleetWakeReason) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("fleet wakes = %+v, want %d", got, len(want))
	}
	for i, reasons := range want {
		if !slices.Equal(got[i].Reasons, reasons) {
			t.Fatalf("fleet wake %d = %+v, want reasons %v", i, got[i], reasons)
		}
	}
}

// grantUnder runs req on b under ctx and returns its grant and its call once the request is granted. Canceling ctx ends
// the grant; the call is then read by finish.
func grantUnder(ctx context.Context, t *testing.T, b *Broker, req Request) (*Grant, *call) {
	t.Helper()
	c := start(ctx, b, req)
	if e := c.next(t); e.Position == 0 {
		t.Fatalf("first event = %+v, want the request's position", e)
	}
	e := c.next(t)
	if e.Grant == nil {
		t.Fatalf("second event = %+v, want the grant", e)
	}
	return e.Grant, c
}

// liveRun is the request placeRun makes, from this test process rather than pid 4242. A requeued request is watched until
// its client is gone, and this process lives for the whole test, so the requeued request waits for its reclaim.
func liveRun(def pools.Pool, host, name, command string, routes ...Route) Request {
	req := placeRun(def, host, name, command, routes...)
	req.ClientPID = os.Getpid()
	return req
}

// endGrant ends the grant of the call c by canceling its context, and fails the test unless c returns the cancellation.
func endGrant(t *testing.T, cancel context.CancelFunc, c *call) {
	t.Helper()
	cancel()
	if err := c.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("finish = %v, want the cancellation", err)
	}
}

// fitBrokerWithTimers is fitBroker for a test that changes the host state the broker reads. It also returns the timers the
// broker's samples are armed on, so the test fires the sample that reads the changed state.
func fitBrokerWithTimers(
	t *testing.T, s *store.Store, hosts *admitHosts, expect expectFunc,
) (*Broker, <-chan struct{}, *retryTimers) {
	t.Helper()
	timers := &retryTimers{}
	b := NewBroker(Config{
		Host: testHost, Store: s, Environ: commandEnv(), Now: fixedNow,
		Logger: slog.New(slog.DiscardHandler), AfterFunc: timers.arm, Sample: hosts.sample, Expect: expect,
	})
	t.Cleanup(b.Close)
	if err := b.Restore(t.Context()); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	return b, endSignals(b), timers
}

// TestFleetWardenWakeNoRoomOnceForEachRequest checks that a request which fits no candidate, while a launched class it
// may run on is below its most, wakes the Warden for no room once. The class has no machines yet, and testHost, the only
// candidate, has no cores free, so the request waits for cores. A settle with no new request wakes no one, and a new
// request that waits the same way wakes the Warden again.
func TestFleetWardenWakeNoRoomOnceForEachRequest(t *testing.T) {
	s := openStore(t)
	states := newAdmitHosts()
	states.set(testHost, placeState(2, 2))
	sizes := newFitSizes()
	sizes.set("wide", placeCores(2))
	b, ends := fitBroker(t, s, states, sizes.expect, nil, nil)
	rec := &fleetWakeRecorder{}
	b.OnFleetWake(rec.record)
	b.SetClasses([]hosts.Class{placeGateClass()}, "")
	def := awakePool(t, "fleet", 4, "m1", "m2", "m3")
	route := Route{Runner: "ssh", Classes: []string{placeGate}}

	first := start(t.Context(), b, placeRun(def, testHost, "a", "wide", route))
	first.next(t)
	wantFleetWakes(t, rec.settled(t, b, ends), []FleetWakeReason{FleetWakeNoRoom})

	b.SetInstances(placeGate, nil, "")
	wantFleetWakes(t, rec.settled(t, b, ends), []FleetWakeReason{FleetWakeNoRoom})

	second := start(t.Context(), b, placeRun(def, testHost, "b", "wide", route))
	second.next(t)
	woken := rec.settled(t, b, ends)
	wantFleetWakes(t, woken, []FleetWakeReason{FleetWakeNoRoom}, []FleetWakeReason{FleetWakeNoRoom})
	if !strings.Contains(woken[1].Why, placeGate) {
		t.Fatalf("Why of the second wake = %q, want it to name class %s", woken[1].Why, placeGate)
	}
}

// TestFleetWardenWakeNoRoomNoWakeAtMost checks that no room wakes no one for a class at its most. The class has its most
// machines up or launching, one live and one launching, so a request that fits no candidate wakes the Warden for
// nothing. Once the launching machine is gone and the class is below its most, the same request wakes it, once.
// testHost has 8 CPUs, all busy, so the request of 8 cores fits it when idle and waits rather than being refused, while
// the class's machines of 4 CPUs never fit it.
func TestFleetWardenWakeNoRoomNoWakeAtMost(t *testing.T) {
	s := openStore(t)
	states := newAdmitHosts()
	states.set(testHost, placeState(8, 8))
	sizes := newFitSizes()
	sizes.set("wide", placeCores(8))
	b, ends := fitBroker(t, s, states, sizes.expect, nil, nil)
	rec := &fleetWakeRecorder{}
	b.OnFleetWake(rec.record)
	b.SetClasses([]hosts.Class{placeGateClass()}, "")
	gate1 := FleetInstance{Name: "gate-1", State: string(store.FleetHostLive), CPUs: 4, MemBytes: 64 * gib}
	gate2 := FleetInstance{Name: "gate-2", State: string(store.FleetHostLaunching), CPUs: 4, MemBytes: 64 * gib}
	b.SetInstances(placeGate, []FleetInstance{gate1, gate2}, "")
	def := awakePool(t, "fleet", 4, "m1", "m2", "m3")
	route := Route{Runner: "ssh", Classes: []string{placeGate}}

	c := start(t.Context(), b, placeRun(def, testHost, "a", "wide", route))
	c.next(t)
	wantFleetWakes(t, rec.settled(t, b, ends))

	b.SetInstances(placeGate, []FleetInstance{gate1}, "")
	wantFleetWakes(t, rec.settled(t, b, ends), []FleetWakeReason{FleetWakeNoRoom})
}

// TestFleetWardenWakeIdleOncePerRunEnd checks that a live instance that has run nothing since its last run ended wakes the
// Warden for idle once, and that it wakes again only after a new run on it ends. gate-1 is live with 4 CPUs, more than
// testHost's 2 free, so each run of 2 cores is placed on it. No wake comes while a run is on it.
func TestFleetWardenWakeIdleOncePerRunEnd(t *testing.T) {
	s := openStore(t)
	states := newAdmitHosts()
	states.set(testHost, placeState(2, 0))
	sizes := newFitSizes()
	sizes.set("check", placeCores(2))
	b, ends := fitBroker(t, s, states, sizes.expect, nil, nil)
	rec := &fleetWakeRecorder{}
	b.OnFleetWake(rec.record)
	b.SetClasses([]hosts.Class{placeGateClass()}, "")
	gate1 := FleetInstance{Name: "gate-1", State: string(store.FleetHostLive), CPUs: 4, MemBytes: 64 * gib}
	b.SetInstances(placeGate, []FleetInstance{gate1}, "")
	def := awakePool(t, "fleet", 4, "m1", "m2", "m3")
	route := Route{Runner: "ssh", Classes: []string{placeGate}}

	ctx, endFirst := context.WithCancel(t.Context())
	callFirst := fitQueue(ctx, t, b, ends, placeRun(def, testHost, "a", "check", route))
	recordPlacement(t, b, "gate-1")
	first := callFirst.next(t).Grant
	if first == nil || first.Placed.Machine != "gate-1" {
		t.Fatalf("first grant = %+v, want gate-1", first)
	}
	wantFleetWakes(t, rec.settled(t, b, ends))

	endGrant(t, endFirst, callFirst)
	wantFleetWakes(t, rec.settled(t, b, ends), []FleetWakeReason{FleetWakeIdle})

	b.SetInstances(placeGate, []FleetInstance{gate1}, "")
	wantFleetWakes(t, rec.settled(t, b, ends), []FleetWakeReason{FleetWakeIdle})

	ctx, endSecond := context.WithCancel(t.Context())
	callSecond := fitQueue(ctx, t, b, ends, placeRun(def, testHost, "b", "check", route))
	recordPlacement(t, b, "gate-1")
	if e := callSecond.next(t); e.Grant == nil || e.Grant.Placed.Machine != "gate-1" {
		t.Fatalf("second placement: %+v", e)
	}
	wantFleetWakes(t, rec.settled(t, b, ends), []FleetWakeReason{FleetWakeIdle})

	endGrant(t, endSecond, callSecond)
	wantFleetWakes(t, rec.settled(t, b, ends),
		[]FleetWakeReason{FleetWakeIdle}, []FleetWakeReason{FleetWakeIdle})
}

// TestFleetWardenWakeLaunchEndedOncePerLaunchEnd checks that each launch end wakes the Warden once, with the launcher's
// last lines in Why, and that a settle that changes nothing wakes it again no more.
func TestFleetWardenWakeLaunchEndedOncePerLaunchEnd(t *testing.T) {
	s := openStore(t)
	b, ends := fitBroker(t, s, newAdmitHosts(), nil, nil, nil)
	rec := &fleetWakeRecorder{}
	b.OnFleetWake(rec.record)

	b.LaunchEnded(placeGate, false, "ssh: connect refused\nexit 255")
	wakes := rec.settled(t, b, ends)
	wantFleetWakes(t, wakes, []FleetWakeReason{FleetWakeLaunchEnded})
	if !strings.Contains(wakes[0].Why, "ssh: connect refused\nexit 255") {
		t.Fatalf("Why = %q, want the launcher's last lines", wakes[0].Why)
	}

	b.SetInstances(placeGate, nil, "ssh exited 255")
	wantFleetWakes(t, rec.settled(t, b, ends), []FleetWakeReason{FleetWakeLaunchEnded})

	b.LaunchEnded(placeGate, true, "launched gate-1")
	wakes = rec.settled(t, b, ends)
	wantFleetWakes(t, wakes, []FleetWakeReason{FleetWakeLaunchEnded}, []FleetWakeReason{FleetWakeLaunchEnded})
	if !strings.Contains(wakes[1].Why, "launched gate-1") {
		t.Fatalf("Why = %q, want the second launch's last lines", wakes[1].Why)
	}
}

// TestFleetWardenWakeLostOncePerLoss checks that a machine lost with granted runs wakes the Warden once for each loss. A
// call that names no granted run wakes no one, a run already reported lost wakes no one again, and a run lost after that
// is a new loss.
func TestFleetWardenWakeLostOncePerLoss(t *testing.T) {
	s := openStore(t)
	states := newAdmitHosts()
	states.set(testHost, placeState(8, 0))
	sizes := newFitSizes()
	sizes.set("check", placeCores(1))
	b, ends := fitBroker(t, s, states, sizes.expect, nil, nil)
	rec := &fleetWakeRecorder{}
	b.OnFleetWake(rec.record)
	def := awakePool(t, "fleet", 4, "m1", "m2", "m3")
	first, _ := grantOf(t, b, placeRun(def, testHost, "a", "check"))
	second, _ := grantOf(t, b, placeRun(def, testHost, "b", "check"))

	b.MachineLost(testHost, nil)
	b.MachineLost(testHost, []string{"no-such-grant"})
	wantFleetWakes(t, rec.settled(t, b, ends))

	b.MachineLost(testHost, []string{first.ID})
	wakes := rec.settled(t, b, ends)
	wantFleetWakes(t, wakes, []FleetWakeReason{FleetWakeLost})
	if !strings.Contains(wakes[0].Why, first.ID) {
		t.Fatalf("Why = %q, want it to name grant %s", wakes[0].Why, first.ID)
	}

	b.MachineLost(testHost, []string{first.ID})
	wantFleetWakes(t, rec.settled(t, b, ends), []FleetWakeReason{FleetWakeLost})

	b.MachineLost(testHost, []string{second.ID})
	wantFleetWakes(t, rec.settled(t, b, ends),
		[]FleetWakeReason{FleetWakeLost}, []FleetWakeReason{FleetWakeLost})
}

// TestFleetWardenWakeRequeuedStuckWhenLostAgain checks that a run requeued after its machine was lost wakes the Warden for
// requeued stuck once it is lost again on the grant it takes when it is reclaimed. The requeue alone wakes no one.
func TestFleetWardenWakeRequeuedStuckWhenLostAgain(t *testing.T) {
	s := openStore(t)
	states := newAdmitHosts()
	states.set(testHost, placeState(8, 0))
	sizes := newFitSizes()
	sizes.set("check", placeCores(1))
	b, ends := fitBroker(t, s, states, sizes.expect, nil, nil)
	rec := &fleetWakeRecorder{}
	b.OnFleetWake(rec.record)
	def := awakePool(t, "fleet", 4, "m1", "m2")
	ctx, endFirst := context.WithCancel(t.Context())
	first, callFirst := grantUnder(ctx, t, b, liveRun(def, testHost, "a", "check"))

	b.MachineLost(testHost, []string{first.ID})
	wantFleetWakes(t, rec.settled(t, b, ends), []FleetWakeReason{FleetWakeLost})

	if err := b.StopRun(RunStop{Grant: first.ID}); err != nil {
		t.Fatalf("StopRun: %v", err)
	}
	if e := callFirst.next(t); e.Ruled == nil {
		t.Fatalf("event = %+v, want the ruling that reruns the run", e)
	}
	endGrant(t, endFirst, callFirst)
	wantFleetWakes(t, rec.settled(t, b, ends), []FleetWakeReason{FleetWakeLost})

	reclaim := start(t.Context(), b, Request{GrantID: first.ID, ClientPID: os.Getpid()})
	reclaim.next(t)
	e := reclaim.next(t)
	if e.Grant == nil {
		t.Fatalf("event = %+v, want the grant the reclaim takes", e)
	}
	wantFleetWakes(t, rec.settled(t, b, ends), []FleetWakeReason{FleetWakeLost})

	b.MachineLost(testHost, []string{e.Grant.ID})
	wantFleetWakes(t, rec.settled(t, b, ends),
		[]FleetWakeReason{FleetWakeLost}, []FleetWakeReason{FleetWakeLost, FleetWakeRequeuedStuck})
}

// TestFleetWardenWakeRequeuedStuckWhenItWaitsAgain checks that a run requeued after its machine was lost wakes the Warden
// for requeued stuck once it waits again for the reason it waited for before its grant. testHost has 4 cores. A blocker
// holds 3, so the subject, which needs 2, waits for cores, and is granted when the blocker ends. Its machine is lost and
// the subject is requeued. Its own release frees its 2 cores, so before it is reclaimed the busy CPUs of testHost rise to
// 3, and the sample the broker fires reads that: 1 CPU is free, and the reclaimed subject waits for cores again. The
// Warden is woken once for it.
func TestFleetWardenWakeRequeuedStuckWhenItWaitsAgain(t *testing.T) {
	s := openStore(t)
	states := newAdmitHosts()
	states.set(testHost, placeState(4, 0))
	sizes := newFitSizes()
	sizes.set("blocker", placeCores(3))
	sizes.set("subject", placeCores(2))
	b, ends, timers := fitBrokerWithTimers(t, s, states, sizes.expect)
	rec := &fleetWakeRecorder{}
	b.OnFleetWake(rec.record)
	def := awakePool(t, "fleet", 4, "m1", "m2", "m3", "m4")

	ctx, endBlocker := context.WithCancel(t.Context())
	_, callBlocker := grantUnder(ctx, t, b, placeRun(def, testHost, "blocker", "blocker"))
	ctx, endSubject := context.WithCancel(t.Context())
	subject := start(ctx, b, liveRun(def, testHost, "subject", "subject"))
	subject.next(t)
	awaitQuiet(b, ends)
	if waiter := soleWaiter(t, b); waiter.Reason != WaitCores {
		t.Fatalf("subject waiter = %+v, want it waiting for cores", waiter)
	}

	endGrant(t, endBlocker, callBlocker)
	granted := subject.next(t)
	if granted.Grant == nil {
		t.Fatalf("event = %+v, want the subject's grant once the blocker ends", granted)
	}
	b.MachineLost(testHost, []string{granted.Grant.ID})
	wantFleetWakes(t, rec.settled(t, b, ends), []FleetWakeReason{FleetWakeLost})

	if err := b.StopRun(RunStop{Grant: granted.Grant.ID}); err != nil {
		t.Fatalf("StopRun: %v", err)
	}
	if e := subject.next(t); e.Ruled == nil {
		t.Fatalf("event = %+v, want the ruling that reruns the subject", e)
	}
	endGrant(t, endSubject, subject)

	states.set(testHost, placeState(4, 3))
	timers.fireAfter(t, sampleInterval)
	awaitQuiet(b, ends)

	reclaim := start(t.Context(), b, Request{GrantID: granted.Grant.ID, ClientPID: os.Getpid()})
	reclaim.next(t)
	wakes := rec.settled(t, b, ends)
	wantFleetWakes(t, wakes, []FleetWakeReason{FleetWakeLost}, []FleetWakeReason{FleetWakeRequeuedStuck})
	if !strings.Contains(wakes[1].Why, "waits again") {
		t.Fatalf("Why = %q, want it to say the run waits again", wakes[1].Why)
	}

	b.SetInstances(placeGate, nil, "")
	wantFleetWakes(t, rec.settled(t, b, ends),
		[]FleetWakeReason{FleetWakeLost}, []FleetWakeReason{FleetWakeRequeuedStuck})
}
