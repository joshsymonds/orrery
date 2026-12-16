package main

import (
	"context"
	"fmt"
	"slices"
	"sync"

	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/hosts"
)

// progressivePeers probes every target concurrently and publishes as the answers
// arrive. After each answer it calls publish with the answers received so far, in
// target order, so a verified peer is published while another is still silent.
// complete is true when every target has an answer, which for a re-probe is the
// case from then on.
//
// wakes is nil for a finite pass, which returns once every probe has answered.
// With wakes, the pass runs until ctx ends, and each wake for a configured target
// re-probes that target alone: the probe for a target never waits for the silent
// probes of other targets, and at most one probe per target is in flight. Wakes
// that arrive while a re-probe runs coalesce into one more re-probe after it.
//
// publish runs on this goroutine only, so publications never overlap, and every
// probe result is handled here in arrival order. A result from a probe that a
// newer one superseded is dropped, and nothing is published once ctx has ended.
// The pass returns once every probe it started has ended, with ctx's error when
// it was cancelled. A failed publish stops further publications, and its error is
// returned once the probes have finished.
func progressivePeers(
	ctx context.Context,
	targets []hosts.Host,
	probe func(context.Context, hosts.Host) peerDiscovery,
	publish func(answers []peerDiscovery, complete bool) error,
	wakes *peerWakes,
) ([]peerDiscovery, error) {
	if len(targets) == 0 {
		if err := publish(nil, true); err != nil || wakes == nil {
			return nil, err
		}
	}
	pass := newProgressivePass(ctx, targets, probe, publish, wakes)
	for i := range targets {
		pass.launch(ctx, i)
	}
	for pass.running > 0 || (wakes != nil && !pass.stopping) {
		select {
		case result := <-pass.results:
			pass.handleResult(ctx, result)
		case <-pass.wakeSignal:
			pass.handleWakes(ctx)
		case <-pass.ctxDone:
			pass.stop()
			pass.ctxDone = nil
		}
	}
	return pass.finish(ctx)
}

// progressivePass is the state of one progressivePeers call. Only the goroutine that runs the pass reads and writes
// it; probes touch only their own result and the results channel.
type progressivePass struct {
	probe      func(context.Context, hosts.Host) peerDiscovery
	publish    func(answers []peerDiscovery, complete bool) error
	wakes      *peerWakes
	targets    []hosts.Host
	index      map[string]int
	answers    []peerDiscovery
	answered   []bool
	inflight   []bool
	rerun      []bool
	generation []uint64
	results    chan probeResult
	running    int
	stopping   bool
	publishErr error
	wakeSignal <-chan struct{}
	ctxDone    <-chan struct{}
}

func newProgressivePass(
	ctx context.Context,
	targets []hosts.Host,
	probe func(context.Context, hosts.Host) peerDiscovery,
	publish func(answers []peerDiscovery, complete bool) error,
	wakes *peerWakes,
) *progressivePass {
	p := &progressivePass{
		probe:      probe,
		publish:    publish,
		wakes:      wakes,
		targets:    targets,
		index:      make(map[string]int, len(targets)),
		answers:    make([]peerDiscovery, len(targets)),
		answered:   make([]bool, len(targets)),
		inflight:   make([]bool, len(targets)),
		rerun:      make([]bool, len(targets)),
		generation: make([]uint64, len(targets)),
		// Each probe sends one result, and a target has at most one probe in flight, so results never block a probe.
		results: make(chan probeResult, len(targets)),
		ctxDone: ctx.Done(),
	}
	for i, target := range targets {
		p.index[target.Name] = i
	}
	if wakes != nil {
		p.wakeSignal = wakes.signal
	}
	return p
}

// launch starts a probe of target i, and marks it in flight under a new generation.
func (p *progressivePass) launch(ctx context.Context, i int) {
	p.generation[i]++
	p.inflight[i] = true
	p.running++
	gen := p.generation[i]
	target := p.targets[i]
	go func() {
		answer := p.probe(ctx, target)
		answer.index = i
		p.results <- probeResult{answer: answer, generation: gen}
	}()
}

// stop ends publication: no further publication is made, and no wake is taken.
func (p *progressivePass) stop() {
	p.stopping = true
	p.wakeSignal = nil
}

// handleResult takes one probe's answer. A result is published only while it is the newest probe of its target and
// the pass has not ended. A wake that arrived while this probe ran starts one more probe, once this one is handled.
func (p *progressivePass) handleResult(ctx context.Context, result probeResult) {
	i := result.answer.index
	p.running--
	p.inflight[i] = false
	if ctx.Err() != nil {
		p.stop()
	}
	if !p.stopping && result.generation == p.generation[i] {
		p.answers[i] = result.answer
		p.answered[i] = true
		p.publishRound()
	}
	if p.rerun[i] {
		p.rerun[i] = false
		if !p.stopping {
			p.launch(ctx, i)
		}
	}
}

// publishRound publishes the answers received so far, in target order. A failed publish ends the pass.
func (p *progressivePass) publishRound() {
	var round []peerDiscovery
	for j := range p.answers {
		if p.answered[j] {
			round = append(round, p.answers[j])
		}
	}
	p.publishErr = p.publish(round, len(round) == len(p.targets))
	if p.publishErr != nil {
		p.stop()
	}
}

// handleWakes re-probes each named target alone: a target with a probe in flight is marked to run once more.
func (p *progressivePass) handleWakes(ctx context.Context) {
	for _, name := range p.wakes.take() {
		i, ok := p.index[name]
		if !ok {
			continue
		}
		if p.inflight[i] {
			p.rerun[i] = true
			continue
		}
		p.launch(ctx, i)
	}
}

// finish returns the answers and the error of the pass: the context's error when it was cancelled, else the error of
// the last failed publish.
func (p *progressivePass) finish(ctx context.Context) ([]peerDiscovery, error) {
	if err := ctx.Err(); err != nil {
		return p.answers, fmt.Errorf("publication refresh: %w", err)
	}
	return p.answers, p.publishErr
}

// probeResult is one probe's answer, with the generation of the probe that made it.
type probeResult struct {
	answer     peerDiscovery
	generation uint64
}

// peerWakes carries the OnReady notices of a Keeper to the publisher of a pass. A
// notice names a host, and only the configured peers of the pass count. Pending
// names coalesce: a second notice for a name that is already pending adds
// nothing. notify never blocks, and signal holds at most one pending wake.
type peerWakes struct {
	configured map[string]bool
	signal     chan struct{}
	mu         sync.Mutex
	pending    map[string]bool
}

// newPeerWakes returns wakes that accept notices for the named peers only.
func newPeerWakes(names []string) *peerWakes {
	w := &peerWakes{
		configured: make(map[string]bool, len(names)),
		signal:     make(chan struct{}, 1),
		pending:    make(map[string]bool),
	}
	for _, name := range names {
		w.configured[name] = true
	}
	return w
}

// notify records a wake for name when name is configured. It is the OnReady hook,
// so it returns at once and never waits on the publisher.
func (w *peerWakes) notify(name string) {
	if !w.configured[name] {
		return
	}
	w.mu.Lock()
	w.pending[name] = true
	w.mu.Unlock()
	select {
	case w.signal <- struct{}{}:
	default:
	}
}

// take returns the pending names in sorted order and clears them.
func (w *peerWakes) take() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	names := make([]string, 0, len(w.pending))
	for name := range w.pending {
		names = append(names, name)
	}
	clear(w.pending)
	slices.Sort(names)
	return names
}

// registrationLedger is what a discovery pass holds with the relay: for each fixed
// peer, the registration the relay serves for it and the identity it was made
// under. The relay keeps one registration per name for as long as its context
// lives, so a registration is reused rather than made again. Only the publisher
// of the pass calls it, so it takes no lock.
type registrationLedger struct {
	held map[string]ledgerEntry
}

type ledgerEntry struct {
	registration *fixedRegistration
	site         deployedSite
}

func newRegistrationLedger() *registrationLedger {
	return &registrationLedger{held: make(map[string]ledgerEntry)}
}

// carry makes each answer use the registration the ledger holds for its peer, before
// a publication is built from the answers. A failed answer makes the held
// registration unready, and keeps it held, so the peer's next answer with the same
// identity reuses it. An answer whose identity changed fails, and its held
// registration is made unready: the relay cannot take a second one beside it.
func (l *registrationLedger) carry(answers []peerDiscovery) {
	for i := range answers {
		answer := &answers[i]
		if answer.origin {
			continue
		}
		entry, held := l.held[answer.name]
		if !held {
			continue
		}
		switch {
		case answer.err != nil || answer.registration == nil:
			entry.registration.ready.Store(false)
		case !sameIdentity(entry.site, answer.site):
			entry.registration.ready.Store(false)
			answer.err = fi.ErrApprovalStale
			answer.registration = nil
		default:
			answer.registration = entry.registration
		}
	}
}

// remember holds the registration of each answer the relay took in this publication.
// outcomes records, per peer, the result of its registration: a registration the
// relay refused is not held, and a name already held keeps its entry.
func (l *registrationLedger) remember(answers []peerDiscovery, outcomes map[string]error) {
	for _, answer := range answers {
		if answer.origin || answer.registration == nil {
			continue
		}
		if _, held := l.held[answer.name]; held {
			continue
		}
		if err, registered := outcomes[answer.name]; !registered || err != nil {
			continue
		}
		l.held[answer.name] = ledgerEntry{registration: answer.registration, site: answer.site}
	}
}

// sameIdentity reports whether two answers name the same worker and the same owner,
// so that a registration made for one serves the other.
func sameIdentity(a, b deployedSite) bool {
	return fleetinventory.SameBinding(a.Endpoint.Host, b.Endpoint.Host) &&
		a.Measurement.Expected.ServiceIdentity == b.Measurement.Expected.ServiceIdentity
}
