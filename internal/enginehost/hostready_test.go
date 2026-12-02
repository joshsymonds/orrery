package enginehost

import (
	"context"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/holderhost"
)

// readyHost is a host whose readiness the test sets, as a fleet host's Keeper reports it: Set changes it and closes the
// channel the last Ready returned. Each Ready call is signalled on asked. Only Ready is called on it.
type readyHost struct {
	holderhost.Host
	mu      sync.Mutex
	ready   bool
	changed chan struct{}
	asked   chan struct{}
}

func newReadyHost(ready bool) *readyHost {
	return &readyHost{ready: ready, changed: make(chan struct{}), asked: make(chan struct{}, 16)}
}

func (h *readyHost) Ready() (bool, <-chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asked <- struct{}{}
	return h.ready, h.changed
}

func (h *readyHost) Set(ready bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ready = ready
	close(h.changed)
	h.changed = make(chan struct{})
}

// TestAwaitHostReadyWaitsForTheHostToTakeWork checks that a host heard again but not yet ready to take work, as a node
// whose heartbeat has arrived before its Take opened, is waited for, and that the wait ends true once it is ready.
func TestAwaitHostReadyWaitsForTheHostToTakeWork(t *testing.T) {
	t.Parallel()
	host := newReadyHost(false)
	got := make(chan bool, 1)
	go func() { got <- awaitHostReady(t.Context(), host, make(chan struct{})) }()
	<-host.asked
	select {
	case ready := <-got:
		t.Fatalf("awaitHostReady returned %v while the host was not ready and its reach had not changed", ready)
	default:
	}
	host.Set(true)
	if !<-got {
		t.Error("awaitHostReady = false once the host was ready, want true")
	}
}

// TestAwaitHostReadyEndsWhenReachChangesOrCtxEnds checks that the wait for a host that is not ready ends false when the
// host's reach changes first, so the watcher reads its reach again, and when ctx ends.
func TestAwaitHostReadyEndsWhenReachChangesOrCtxEnds(t *testing.T) {
	t.Parallel()
	reach := make(chan struct{})
	close(reach)
	if awaitHostReady(t.Context(), newReadyHost(false), reach) {
		t.Error("awaitHostReady = true after the host's reach changed while it was not ready, want false")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if awaitHostReady(ctx, newReadyHost(false), make(chan struct{})) {
		t.Error("awaitHostReady = true after ctx ended while the host was not ready, want false")
	}
}

// TestAwaitHostReadyTakesAHostWithoutReadinessAsReady checks that a host that does not report readiness, as the
// controller's own Local, is taken as ready whenever it is reachable.
func TestAwaitHostReadyTakesAHostWithoutReadinessAsReady(t *testing.T) {
	t.Parallel()
	if !awaitHostReady(t.Context(), holderhost.NewLocal(holderhost.LocalConfig{}), make(chan struct{})) {
		t.Error("awaitHostReady = false for a host with no readiness, want true")
	}
}
