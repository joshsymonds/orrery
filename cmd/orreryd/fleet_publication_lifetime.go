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
	mu      sync.Mutex
	current ControllerServices
	// changed is closed by the next publication and replaced by a fresh channel
	// in the same critical section, so a watcher never misses one.
	changed  chan struct{}
	settled  chan struct{}
	settleOn sync.Once
	// stopped closes once the lifetime has no pass left running.
	stopped chan struct{}
	stopOn  sync.Once
}

// newControllerLive makes first the current snapshot. The snapshot is not
// settled until the first discovery pass finishes.
func newControllerLive(first ControllerServices) *controllerLive {
	l := &controllerLive{
		changed: make(chan struct{}),
		settled: make(chan struct{}),
		stopped: make(chan struct{}),
	}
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

// watch returns the newest snapshot with the signal of the publication that
// follows it, read in one critical section.
func (l *controllerLive) watch() (ControllerServices, <-chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.current, l.changed
}

// publish makes next the current snapshot and signals its watchers. Only
// discover calls it.
func (l *controllerLive) publish(next ControllerServices) {
	l.mu.Lock()
	defer l.mu.Unlock()
	next.live = l
	l.current = next
	close(l.changed)
	l.changed = make(chan struct{})
}

// settle closes the settled signal once. It is idempotent.
func (l *controllerLive) settle() {
	l.settleOn.Do(func() { close(l.settled) })
}

// finish closes the stopped signal once. It is idempotent.
func (l *controllerLive) finish() {
	l.stopOn.Do(func() { close(l.stopped) })
}

// idle ends a lifetime that starts no discovery: it is settled and stopped at once.
func (l *controllerLive) idle() {
	l.settle()
	l.finish()
}

// discover runs one background discovery pass. The pass publishes each snapshot
// it builds through emit, as soon as it has one, so a verified peer is watched
// while another is still silent. A pass that fails publishes the current
// snapshot with the failure recorded under "discovery". Ending ctx stops the
// pass: emit publishes nothing once ctx has ended, and the settled signal stays
// open, so a consumer waits with its own context. The settled signal closes
// when the pass has ended.
func (l *controllerLive) discover(
	ctx context.Context,
	pass func(context.Context, func(ControllerServices)) error,
) {
	defer l.finish()
	emit := func(next ControllerServices) {
		if ctx.Err() == nil {
			l.publish(next)
		}
	}
	err := pass(ctx, emit)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		next := l.load()
		failures := make(map[string]error, len(next.Unavailable)+1)
		for key, failure := range next.Unavailable {
			failures[key] = failure
		}
		failures["discovery"] = err
		next.Unavailable = failures
		l.publish(next)
	}
	l.settle()
}

// Watch returns the newest snapshot and a signal that closes at the next
// publication after it. The snapshot and the signal are read together, so a
// publication is never missed between them. A static snapshot has no
// publications and returns a nil signal, which never fires.
func (out ControllerServices) Watch() (ControllerServices, <-chan struct{}) {
	if out.live == nil {
		return out, nil
	}
	return out.live.watch()
}

// Join waits until the lifetime's discovery pass has ended. It returns nil
// once the pass ends, which happens after its context is cancelled, and
// ctx.Err() if ctx ends first. A static snapshot has no pass and returns at once.
func (out ControllerServices) Join(ctx context.Context) error {
	if out.live == nil {
		return nil
	}
	select {
	case <-out.live.stopped:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
