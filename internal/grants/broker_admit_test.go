package grants

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// The admission tests run a host with admitMemory bytes available, and requests each expected to peak at admitPeak bytes.
// A host reads admitTotal bytes of memory in all, far more than any request of the tests, so the total never refuses one.
const (
	admitMemory  = 1000
	admitPeak    = 300
	admitProject = "orrery"
	admitTotal   = 1 << 40
)

// admitHosts stands in for the host reads of a broker's Sample: the state of each host, which a test sets, and how many
// times each host has been read.
type admitHosts struct {
	mu     sync.Mutex
	states map[string]HostState
	reads  map[string]int
}

// newAdmitHosts returns host reads with no host's state set yet.
func newAdmitHosts() *admitHosts {
	return &admitHosts{states: make(map[string]HostState), reads: make(map[string]int)}
}

// admitState is a host whose memory pressure was read at pressure, with available bytes of memory free, and no scope.
func admitState(available uint64, pressure float64) HostState {
	return HostState{
		PressureRead: true, PressureSomeAvg10: pressure, MemTotal: admitTotal, MemAvailable: available,
		Scopes: map[string]uint64{},
	}
}

// sample is the Sample of a broker. It counts the read, and returns a copy of the host's state. A host whose state the
// test has not set cannot be read.
func (h *admitHosts) sample(_ context.Context, host string) (HostState, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reads[host]++
	state, ok := h.states[host]
	if !ok {
		return HostState{}, fmt.Errorf("host %s has no state", host)
	}
	state.Scopes = maps.Clone(state.Scopes)
	return state, nil
}

// set sets the state host reads as state.
func (h *admitHosts) set(host string, state HostState) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.states[host] = state
}

// update changes the state the broker's own host, testHost, reads by change.
func (h *admitHosts) update(change func(*HostState)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	state := h.states[testHost]
	change(&state)
	h.states[testHost] = state
}

// ownReads returns how many times the broker's own host, testHost, has been read.
func (h *admitHosts) ownReads() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reads[testHost]
}

// admitBroker returns a broker on s that reads host states from hosts and expects every request to peak at admitPeak
// bytes. Its sample timers are the fakes in timers, and it follows the hosts in follows. Each end of a member command or
// host sample comes on the returned channel. The broker is closed when the test ends.
func admitBroker(
	t *testing.T, s *store.Store, hosts *admitHosts, timers *retryTimers, follows map[string]HostProcesses,
) (*Broker, <-chan struct{}) {
	t.Helper()
	b := NewBroker(Config{
		Host: testHost, Hosts: follows, Store: s, Environ: commandEnv(), Now: fixedNow,
		Logger: slog.New(slog.DiscardHandler), AfterFunc: timers.arm, Sample: hosts.sample,
		Expect: func(context.Context, string, string, string, Kind, []string) (Expectation, error) {
			return Expectation{PeakBytes: admitPeak, Measured: true}, nil
		},
	})
	t.Cleanup(b.Close)
	return b, endSignals(b)
}

// admitRequest asks for one member of def for admitProject, for a capture whose holder directory is named name. The
// scope of its run is scopeOf(name).
func admitRequest(def pools.Pool, name string) Request {
	req := request(admitProject, def, 1)
	req.Kind = KindCapture
	req.Holder = filepath.Join("/holders", name)
	return req
}

// scopeOf returns the unit name of the scope of the run whose holder directory is named name.
func scopeOf(name string) string {
	return holdScopePrefix + name + "-0123456789abcdef.scope"
}

// runNames returns the holder names of the runs the broker holds, sorted.
func runNames(b *Broker) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	names := make([]string, 0, len(b.attached))
	for _, run := range b.attached {
		names = append(names, filepath.Base(run.req.Holder))
	}
	slices.Sort(names)
	return names
}

// quiet reports whether no member command and no host sample runs.
func quiet(b *Broker) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.cancels) == 0 && len(b.sampling) == 0
}

// awaitQuiet returns once no member command and no host sample runs. It rechecks after each end the broker sends on ends.
func awaitQuiet(b *Broker, ends <-chan struct{}) {
	for !quiet(b) {
		<-ends
	}
}

// pendingSamples returns how many armed sample timers of the fakes still wait to fire.
func (ts *retryTimers) pendingSamples() int {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	n := 0
	for _, a := range ts.arms {
		if a.pending && a.d == sampleInterval {
			n++
		}
	}
	return n
}

// TestBrokerAdmitWhenItFitsRampsA28RequestAFewAtATime checks that 28 requests brought to an idle host are admitted a few
// at a time, never all at once. The host has room for three peaks, so three are granted at once. Each further request is
// granted only once a granted run's memory shows its peak, which the next sample reads, and no run ends.
func TestBrokerAdmitWhenItFitsRampsA28RequestAFewAtATime(t *testing.T) {
	const requests = 28
	s := openStore(t)
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(admitMemory, 0))
	timers := &retryTimers{}
	b, ends := admitBroker(t, s, hosts, timers, nil)
	members := make([]string, 0, requests)
	for i := range requests {
		members = append(members, fmt.Sprintf("m%02d", i))
	}
	def := awakePool(t, "fleet", requests, members...)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := make([]*call, 0, requests)
	for i := range requests {
		calls = append(calls, start(ctx, b, admitRequest(def, fmt.Sprintf("r%02d", i))))
	}
	for _, c := range calls {
		if e := c.next(t); e.Grant != nil {
			t.Fatalf("queued request got grant %+v before the host was judged", e.Grant)
		}
	}
	awaitQuiet(b, ends)
	if reads := hosts.ownReads(); reads != 1 {
		t.Fatalf("host read %d times before any timer fired, want once, at once", reads)
	}
	if got := len(runNames(b)); got != 3 {
		t.Fatalf("%d runs granted on the idle host, want 3 of %d", got, requests)
	}
	shown := make(map[string]bool)
	for k := 1; k <= requests; k++ {
		name := ""
		for _, run := range runNames(b) {
			if !shown[run] {
				name = run
				break
			}
		}
		if name == "" {
			t.Fatalf("no granted run is left to show its memory at step %d", k)
		}
		shown[name] = true
		hosts.update(func(state *HostState) { state.Scopes[scopeOf(name)] = admitPeak })
		timers.fireAfter(t, sampleInterval)
		awaitQuiet(b, ends)
		if got, want := len(runNames(b)), min(requests, 3+k); got != want {
			t.Fatalf("after %d runs showed their peak, %d runs granted, want %d", k, got, want)
		}
	}
	if n := timers.pendingSamples(); n != 1 {
		t.Fatalf("%d samples armed with 28 settled grants, want one", n)
	}
	before := hosts.ownReads()
	timers.fireAfter(t, sampleInterval)
	awaitQuiet(b, ends)
	if hosts.ownReads() != before+1 {
		t.Fatal("settled grants no longer sampled")
	}
	for _, c := range calls {
		if c.next(t).Grant == nil {
			t.Fatal("missing granted event")
		}
	}
	cancel()
	for _, c := range calls {
		if err := c.finish(t); !errors.Is(err, context.Canceled) {
			t.Fatalf("ending grant: %v", err)
		}
	}
	if n := timers.pendingSamples(); n != 0 {
		t.Fatalf("%d samples armed once every grant ended and nothing waits, want none", n)
	}
}

// TestBrokerAdmitWhenItFitsAdmitsWhenSessionsFreeTheirMemory checks that a request which the memory its host's sessions
// hold keeps waiting is granted once the next sample reads that memory freed, with no run ending. The request queues
// without waiting for the timer, since its host has no sample yet.
func TestBrokerAdmitWhenItFitsAdmitsWhenSessionsFreeTheirMemory(t *testing.T) {
	s := openStore(t)
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(admitMemory-900, 0))
	timers := &retryTimers{}
	b, ends := admitBroker(t, s, hosts, timers, nil)
	def := awakePool(t, "fleet", 1, "m1")
	ctx, cancel := context.WithCancel(t.Context())
	c := start(ctx, b, admitRequest(def, "a"))
	if e := c.next(t); e.Position != 1 {
		t.Fatalf("queued event = %+v, want position 1", e)
	}
	awaitQuiet(b, ends)
	if reads := hosts.ownReads(); reads != 1 {
		t.Fatalf("host read %d times before the timer fired, want once, at once", reads)
	}
	if got := runNames(b); len(got) != 0 {
		t.Fatalf("runs %v granted while the sessions hold the memory, want none", got)
	}
	hosts.update(func(state *HostState) { state.MemAvailable = admitMemory })
	timers.fireAfter(t, sampleInterval)
	awaitQuiet(b, ends)
	if got := runNames(b); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("runs %v granted once the sessions freed their memory, want [a]", got)
	}
	if e := c.next(t); e.Grant == nil {
		t.Fatalf("event = %+v, want the grant", e)
	}
	cancel()
	if err := c.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("Acquire = %v, want context.Canceled once its run ends", err)
	}
	if n := timers.pendingSamples(); n != 0 {
		t.Fatalf("%d samples armed after the run ended and nothing waits, want none", n)
	}
}

// TestBrokerAdmitWhenItFitsGrantsDuringMemoryPressure checks that memory pressure on a host holds no request with a
// Kind: the host has the memory for both, so both are granted while its pressure is above zero.
func TestBrokerAdmitWhenItFitsGrantsDuringMemoryPressure(t *testing.T) {
	s := openStore(t)
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(admitMemory, 1.5))
	timers := &retryTimers{}
	b, ends := admitBroker(t, s, hosts, timers, nil)
	def := awakePool(t, "fleet", 2, "m1", "m2")
	ctx := t.Context()
	first := start(ctx, b, admitRequest(def, "a"))
	second := start(ctx, b, admitRequest(def, "b"))
	first.next(t)
	second.next(t)
	awaitQuiet(b, ends)
	if got := runNames(b); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("runs %v granted with memory pressure 1.5 and room for both, want [a b]", got)
	}
}

// TestBrokerAdmitWhenItFitsJudgesARequestByItsOwnHost checks that a request is judged by the state of the host its needs
// name. This host has no memory for a peak, which holds a request from this host, and leaves a request from another
// host, judged by that host's idle state, to be granted. Once this host has the memory, its request is granted too.
func TestBrokerAdmitWhenItFitsJudgesARequestByItsOwnHost(t *testing.T) {
	s := openStore(t)
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(0, 0))
	hosts.set(otherHost, admitState(admitMemory, 0))
	timers := &retryTimers{}
	b, ends := admitBroker(t, s, hosts, timers, map[string]HostProcesses{otherHost: nil})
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
	if got := runNames(b); !slices.Equal(got, []string{"b"}) {
		t.Fatalf("runs %v granted with %s out of memory, want [b], the request from %s", got, testHost, otherHost)
	}
	hosts.update(func(state *HostState) { state.MemAvailable = admitMemory })
	timers.fireAfter(t, sampleInterval)
	awaitQuiet(b, ends)
	if got := runNames(b); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("runs %v granted once %s had the memory, want [a b]", got, testHost)
	}
}
