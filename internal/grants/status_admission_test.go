package grants

import (
	"context"
	"log/slog"
	"reflect"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// queueShownExpected is what each request of the queue-shown tests is expected to cost: a measured peak and CPU time.
func queueShownExpected() Expectation {
	return Expectation{PeakBytes: admitPeak, CPUUsec: 2_500_000, Measured: true}
}

// queueShownBroker returns a broker on s that reads its clock from clock and host states from hosts, arms its sample
// timers on timers, follows the hosts in follows, and expects every request to cost queueShownExpected(). Each end of a
// member command or host sample comes on the returned channel. The broker is closed when the test ends.
func queueShownBroker(
	t *testing.T, s *store.Store, clock *stepClock, hosts *admitHosts, timers *retryTimers,
	follows map[string]HostProcesses,
) (*Broker, <-chan struct{}) {
	t.Helper()
	b := NewBroker(Config{
		Host: testHost, Hosts: follows, Store: s, Environ: commandEnv(), Now: clock.now,
		Logger: slog.New(slog.DiscardHandler), AfterFunc: timers.arm, Sample: hosts.sample,
		Expect: func(context.Context, string, string, string, Kind, []string) (Expectation, error) {
			return queueShownExpected(), nil
		},
	})
	t.Cleanup(b.Close)
	return b, endSignals(b)
}

// TestAdmissionQueueShownWaiterReasonAndExpectation checks the reason and the expected cost a waiter is shown. The host
// has room for one request's peak, so one of the two requests is granted, and the other waits for memory, with the cost
// it is expected to have. Which one is granted depends on which is first admitted, not on arrival order, so the test
// asserts only on the broker's state. Once the host's memory pressure stalls, the waiter is shown as waiting for a
// stall, still at the same cost: its reason is the one the latest decision gave it.
func TestAdmissionQueueShownWaiterReasonAndExpectation(t *testing.T) {
	s := openStore(t)
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(400, 0))
	timers := &retryTimers{}
	clock := newStepClock()
	b, ends := queueShownBroker(t, s, clock, hosts, timers, nil)
	def := awakePool(t, "fleet", 2, "m1", "m2")
	ctx := t.Context()
	first := start(ctx, b, admitRequest(def, "a"))
	second := start(ctx, b, admitRequest(def, "b"))
	first.next(t)
	second.next(t)
	awaitQuiet(b, ends)
	if got := runNames(b); len(got) != 1 {
		t.Fatalf("runs %v granted, want exactly one: the host has room for one peak", got)
	}

	waiter := soleWaiter(t, b)
	if waiter.Reason != WaitMemory || waiter.Expected != queueShownExpected() || waiter.Position != 1 {
		t.Fatalf("waiter = %+v, want position 1 waiting for memory at %+v", waiter, queueShownExpected())
	}

	hosts.update(func(state *HostState) { state.PressureSomeAvg10 = 1.5 })
	clock.advance(5)
	timers.fireAfter(t, sampleInterval)
	awaitQuiet(b, ends)
	waiter = soleWaiter(t, b)
	if waiter.Reason != WaitMemory || waiter.Expected != queueShownExpected() {
		t.Fatalf(
			"waiter under memory pressure = %+v, want still waiting for memory at %+v", waiter, queueShownExpected(),
		)
	}
}

// TestAdmissionQueueShownHostSamplesWithTheirCPUShare checks the host samples Status shows. The broker's own host is
// read, and another host, desk, has no state, so its sample is unread and says why. Between the host's first and second
// samples the gate slice used 2 seconds of CPU time on a host of 4 CPUs over 5 seconds, which is 10 percent. The waiter
// of desk is shown waiting for its host to be read.
func TestAdmissionQueueShownHostSamplesWithTheirCPUShare(t *testing.T) {
	s := openStore(t)
	hosts := newAdmitHosts()
	box := HostState{
		PressureRead: true, PressureSomeAvg10: 0.25, MemTotal: 8000, MemAvailable: 4000, CPUs: 4,
		GateSliceCPUUsec: 1_000_000, GateSliceMemory: 512, Scopes: map[string]uint64{},
	}
	hosts.set(testHost, box)
	timers := &retryTimers{}
	clock := newStepClock()
	b, ends := queueShownBroker(t, s, clock, hosts, timers, map[string]HostProcesses{otherHost: nil})
	local := awakePool(t, "local", 1, "l1")
	remote := onHost(awakePool(t, "remote", 1, "d1"), otherHost)
	ctx := t.Context()
	localCall := start(ctx, b, admitRequest(local, "a"))
	remoteReq := admitRequest(remote, "b")
	remoteReq.Host = otherHost
	remoteCall := start(ctx, b, remoteReq)
	localCall.next(t)
	remoteCall.next(t)
	awaitQuiet(b, ends)

	st := b.Status()
	wantHostSample(t, st.Hosts, HostSample{At: at(0), Read: true, State: box, Host: testHost})
	wantHostSample(t, st.Hosts, HostSample{At: at(0), Unread: "host desk has no state", Host: otherHost})
	if waiter := poolNamed(t, st, "remote").Waiters; len(waiter) != 1 || waiter[0].Reason != WaitHostUnread ||
		waiter[0].Expected != queueShownExpected() {
		t.Fatalf("waiters of remote = %+v, want one waiting for its host to be read at %+v",
			waiter, queueShownExpected())
	}

	later := box
	later.GateSliceCPUUsec = 3_000_000
	hosts.set(testHost, later)
	clock.advance(5)
	timers.fireAfter(t, sampleInterval)
	awaitQuiet(b, ends)

	st = b.Status()
	wantHostSample(t, st.Hosts, HostSample{
		At: at(5), Read: true, State: later, Host: testHost, GateSliceCPUPercent: 10,
	})
	wantHostSample(t, st.Hosts, HostSample{At: at(5), Unread: "host desk has no state", Host: otherHost})
}

// soleWaiter returns the one request waiting for the fleet pool of b, and fails the test when there is not exactly one.
func soleWaiter(t *testing.T, b *Broker) WaiterStatus {
	t.Helper()
	waiters := poolNamed(t, b.Status(), "fleet").Waiters
	if len(waiters) != 1 {
		t.Fatalf("waiters of fleet = %+v, want exactly one", waiters)
	}
	return waiters[0]
}

// wantHostSample fails the test unless samples holds the sample of want's host as want describes it, with the time
// compared as an instant and the state compared deeply.
func wantHostSample(t *testing.T, samples []HostSample, want HostSample) {
	t.Helper()
	i := slices.IndexFunc(samples, func(h HostSample) bool { return h.Host == want.Host })
	if i < 0 {
		t.Fatalf("samples %+v have no sample of host %s", samples, want.Host)
	}
	got := samples[i]
	if !got.At.Equal(want.At) || got.Read != want.Read || got.Unread != want.Unread ||
		!reflect.DeepEqual(got.State, want.State) || got.GateSliceCPUPercent != want.GateSliceCPUPercent {
		t.Fatalf("sample of %s = %+v, want %+v", want.Host, got, want)
	}
}
