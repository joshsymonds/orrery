package main

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/joshsymonds/orrery/internal/fleetinstall"
)

// Cold publication is the asynchronous lifetime behind coldLifecycle for one
// protected slot. Its boundaries:
//   - newColdPublication is passive. It checks its seams and makes no call.
//   - Start launches one worker that performs the first Refresh in the
//     background. Start returns without waiting on any remote read, so restoring
//     a controller never blocks on a probe. A failed first refresh leaves no
//     generation held, and Acquire keeps the route closed.
//   - Refresh reads the journal head. It probes only when the head names an
//     identity other than the held one. The probe runs outside the lock and is
//     bound to the lifetime, so Cancel unblocks it.
//   - A probed identity replaces the held generation only if the journal still
//     names it afterwards and no newer refresh has already installed. A stale
//     probe is discarded with errColdStale and never replaces the current one.
//   - Acquire pins the held generation for one attempt. Replacement never takes
//     the pin away: the attempt keeps its own release, and Join waits for it.
//   - Cancel stops new acquisitions and refreshes, then cancels the lifetime.
//     Join waits for the worker and every live pin, or returns when its context
//     ends.

// errColdStale reports a probe whose identity was overtaken by the journal or by
// a newer refresh. Its result is dropped.
var (
	errColdStale   = errors.New("cold probe overtaken by a newer generation")
	errColdStopped = errors.New("cold publication lifetime stopped")
	errColdRunning = errors.New("cold publication join before cancel")
	errColdStarted = errors.New("cold publication already started")
)

// coldSource is the publication's view of the slot. Head is the local journal
// read; Probe is the remote read for one identity and must honor its context.
type coldSource struct {
	Head  func(context.Context) (fleetinstall.PremeasureIdentity, error)
	Probe func(context.Context, fleetinstall.PremeasureIdentity) error
}

func (s coldSource) complete() bool { return s.Head != nil && s.Probe != nil }

// coldPublication holds the lifetime state. Every field is guarded by mu except
// the WaitGroups, which are ordered by the stopped flag: no pin or worker is
// added once Cancel has set it.
type coldPublication struct {
	source    coldSource
	lifetime  func() context.Context
	stopLife  context.CancelFunc
	mu        sync.Mutex
	started   bool
	stopped   bool
	held      bool
	current   fleetinstall.PremeasureIdentity
	sequence  uint64
	installed uint64
	worker    sync.WaitGroup
	pins      sync.WaitGroup
}

// newColdPublication returns the coldLifecycle for one slot. A missing seam
// refuses here, before anything runs.
func newColdPublication(source coldSource) (coldLifecycle, error) {
	if !source.complete() {
		return coldLifecycle{}, errColdPort
	}
	lifetime, stopLife := context.WithCancel(context.Background())
	p := &coldPublication{
		source:   source,
		lifetime: func() context.Context { return lifetime },
		stopLife: stopLife,
	}
	return coldLifecycle{
		Start:   p.start,
		Refresh: p.refresh,
		Acquire: p.acquire,
		Cancel:  p.cancel,
		Join:    p.join,
	}, nil
}

func (p *coldPublication) start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("start cold publication: %w", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return errColdStopped
	}
	if p.started {
		return errColdStarted
	}
	p.started = true
	p.worker.Add(1)
	go func() {
		defer p.worker.Done()
		// The first refresh's error is intentionally not surfaced: the held
		// generation stays empty, Acquire refuses, and the route stays closed.
		_ = p.refresh(p.lifetime())
	}()
	return nil
}

// refreshBind joins the caller's context with the lifetime, so either ends a
// remote read. The returned stop releases both bindings.
func (p *coldPublication) refreshBind(ctx context.Context) (context.Context, context.CancelFunc) {
	bound, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(p.lifetime(), cancel)
	return bound, func() {
		stop()
		cancel()
	}
}

func (p *coldPublication) refresh(ctx context.Context) error {
	ticket, err := p.begin()
	if err != nil {
		return err
	}
	bound, release := p.refreshBind(ctx)
	defer release()
	head, err := p.source.Head(bound)
	if err != nil {
		return fmt.Errorf("read cold head: %w", err)
	}
	if p.matches(head) {
		return nil
	}
	if err := p.source.Probe(bound, head); err != nil {
		return fmt.Errorf("probe cold generation: %w", err)
	}
	after, err := p.source.Head(bound)
	if err != nil {
		return fmt.Errorf("reread cold head: %w", err)
	}
	if after != head {
		return errColdStale
	}
	return p.install(ticket, head)
}

// begin takes a ticket for one refresh while the lifetime is still open.
func (p *coldPublication) begin() (uint64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return 0, errColdStopped
	}
	p.sequence++
	return p.sequence, nil
}

func (p *coldPublication) matches(id fleetinstall.PremeasureIdentity) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.held && p.current == id
}

// install replaces the held generation unless the lifetime stopped or a newer
// refresh already installed.
func (p *coldPublication) install(ticket uint64, id fleetinstall.PremeasureIdentity) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return errColdStopped
	}
	if ticket <= p.installed {
		return errColdStale
	}
	p.installed = ticket
	p.held = true
	p.current = id
	return nil
}

func (p *coldPublication) acquire(
	ctx context.Context,
	want fleetinstall.PremeasureIdentity,
) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("acquire cold generation: %w", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return nil, errColdStopped
	}
	if !p.held || p.current != want {
		return nil, errColdGeneration
	}
	p.pins.Add(1)
	var once sync.Once
	return func() { once.Do(p.pins.Done) }, nil
}

func (p *coldPublication) cancel() {
	p.mu.Lock()
	p.stopped = true
	p.mu.Unlock()
	p.stopLife()
}

func (p *coldPublication) join(ctx context.Context) error {
	p.mu.Lock()
	stopped := p.stopped
	p.mu.Unlock()
	if !stopped {
		return errColdRunning
	}
	done := make(chan struct{})
	go func() {
		p.worker.Wait()
		p.pins.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("join cold publication: %w", ctx.Err())
	}
}
