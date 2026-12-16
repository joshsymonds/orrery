package main

import (
	"context"
	"sync"
)

// controllerLive holds the controller's published snapshots. A snapshot is a
// complete ControllerServices value built from a fresh generation, and its maps
// are never written after it is published. Publish is the only writer; it runs
// under mu, so snapshots appear in the order they were published.
type controllerLive struct {
	mu       sync.Mutex
	current  ControllerServices
	settled  chan struct{}
	settleOn sync.Once
	stopped  chan struct{}
}

// newControllerLive makes first the current snapshot. The snapshot is not
// settled until the first discovery pass finishes.
func newControllerLive(first ControllerServices) *controllerLive {
	l := &controllerLive{settled: make(chan struct{}), stopped: make(chan struct{})}
	first.live = l
	l.current = first
	return l
}

// load returns the newest published snapshot.
func (l *controllerLive) load() ControllerServices {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.current
}

// publish makes next the current snapshot. Only discover calls it.
func (l *controllerLive) publish(next ControllerServices) {
	l.mu.Lock()
	defer l.mu.Unlock()
	next.live = l
	l.current = next
}

// settle closes the settled signal once. It is idempotent.
func (l *controllerLive) settle() {
	l.settleOn.Do(func() { close(l.settled) })
}

// discover runs one background discovery pass and publishes its snapshot. A
// pass that fails publishes the current snapshot with the failure recorded
// under "discovery". Ending ctx stops the pass: nothing is published and the
// settled signal stays open, so a consumer waits with its own context.
func (l *controllerLive) discover(
	ctx context.Context,
	pass func(context.Context) (ControllerServices, error),
) {
	defer close(l.stopped)
	next, err := pass(ctx)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		next = l.load()
		failures := make(map[string]error, len(next.Unavailable)+1)
		for key, failure := range next.Unavailable {
			failures[key] = failure
		}
		failures["discovery"] = err
		next.Unavailable = failures
	}
	l.publish(next)
	l.settle()
}
