package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetagent"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

type fixedServices struct {
	peer  hostrelay.FixedPeer
	local fleetinstall.LocalServices
	id    fleetinstall.ServiceIdentity
	open  fleetinstall.OpenController
	ready *atomic.Pointer[fleetinstall.Destination]
}

// fixedInstallation wires the independently verified opener without dialing.
// Each node lifetime owns its link, independently of the node relay.
func (f fixedServices) fixedInstallation() (*fleetinstall.WorkerInstallation, error) {
	local, id, open := f.local, f.id, f.open
	if open == nil || !id.Fixed(fleetinstall.FixedJournal) ||
		!fleetinstall.Missing(local.Controller) {
		return nil, errors.New("missing or ambiguous controller authentication")
	}
	link := &fixedLink{id: id, open: open}
	link.exchangeStream = func(ctx context.Context) (fleettransport.EvidenceStream, error) {
		session := link.live.Load()
		if _, ok := link.Peer(); !ok || session == nil || session != link.live.Load() {
			return nil, fleettransport.ErrLinkLost
		}
		stream, err := session.Exchange(ctx)
		if err != nil {
			if errors.Is(err, fleettransport.ErrLinkLost) {
				link.live.CompareAndSwap(session, nil)
			}
			return nil, fmt.Errorf("controller exchange: %w", err)
		}
		return stream, nil
	}
	local.Controller = link
	worker, err := local.Worker()
	if err != nil {
		return nil, fmt.Errorf("fixed installation: %w", err)
	}
	if f.peer.Current != nil {
		binding := f.peer.Binding
		installed := worker.Installed
		worker.Installed = func(ctx context.Context) (fleet.Authority, fleet.ExecutionPins, error) {
			host, pins, readErr := installed(ctx)
			if readErr != nil || !fleetinventory.SameBinding(binding.Worker, host) {
				return fleet.Authority{}, fleet.ExecutionPins{}, errors.New("fixed worker deployment changed")
			}
			return host, pins, nil
		}
	}
	return &worker, nil
}

// exchangeStream adapts the per-operation stream selector to ControllerLink.
type exchangeStream[S fleettransport.EvidenceStream] func(context.Context) (S, error)

func (open exchangeStream[S]) Exchange(ctx context.Context) (S, error) { return open(ctx) }

type fixedLink struct {
	exchangeStream[fleettransport.EvidenceStream]
	id   fleetinstall.ServiceIdentity
	open fleetinstall.OpenController
	live atomic.Pointer[fixedSession]
}

type fixedSession struct {
	fleetinstall.ControllerLink
	peer fleet.Authority
}

func (l *fixedLink) Peer() (fleet.Authority, bool) {
	s := l.live.Load()
	if s != nil {
		if peer, ok := s.Peer(); ok && fleetinventory.SameBinding(s.peer, peer) && s == l.live.Load() {
			return peer, true
		}
		l.live.CompareAndSwap(s, nil)
	}
	return fleet.Authority{}, false
}

func (l *fixedLink) Continuity() func() bool {
	s := l.live.Load()
	return func() bool { return s != nil && s == l.live.Load() }
}

func (l *fixedLink) connect(ctx context.Context, expected *fleet.Authority) context.CancelFunc {
	lifetime, cancel := context.WithCancel(ctx)
	link, err := l.open(lifetime, l.id)
	if err == nil && !fleetinstall.Missing(link) {
		peer, ok := link.Peer()
		if ok && peer.Controller && !peer.Worker && fleetinventory.Pinned(peer) &&
			(expected.Name == "" || fleetinventory.SameBinding(*expected, peer)) && lifetime.Err() == nil {
			*expected = peer.Snapshot()
			l.live.Store(&fixedSession{link, *expected})
			return cancel
		}
	}
	cancel()
	return nil
}

// A preconnected installation can supply a self-restoring link. Keep its
// first authenticated binding even when the first recovery fails.
type fixedPeer struct {
	fleetinstall.ControllerLink
	expected fleet.Authority
}

func (p fixedPeer) Peer() (fleet.Authority, bool) {
	peer, ok := p.ControllerLink.Peer()
	return peer, ok && fleetinventory.SameBinding(p.expected, peer)
}

type fixedRecovery struct {
	worker fleetinstall.WorkerInstallation
	ready  *atomic.Pointer[fleetinstall.Destination]
}

func (r *fixedRecovery) start(ctx context.Context, logger *slog.Logger) fleetagent.Executor {
	link, managed := r.worker.Controller.(*fixedLink)
	if !managed && r.recover(ctx, logger) {
		return r.ready.Load().Status
	}
	go r.run(ctx, logger, link)
	return func(beat context.Context) (fleet.Authority, fleet.ExecutionPins, fleet.OwnerStatus, error) {
		if d := r.ready.Load(); d != nil && ctx.Err() == nil {
			return d.Status(beat)
		}
		return fleet.Authority{}, fleet.ExecutionPins{}, fleet.OwnerStatus{}, errors.New("fixed worker unavailable")
	}
}

func (r *fixedRecovery) recover(ctx context.Context, logger *slog.Logger) bool {
	peer, ok := r.worker.Controller.Peer()
	if !ok || !peer.Controller || peer.Worker || !fleetinventory.Pinned(peer) {
		return false
	}
	switch r.worker.Controller.(type) {
	case *fixedLink, fixedPeer:
	default:
		r.worker.Controller = fixedPeer{r.worker.Controller, peer.Snapshot()}
	}
	destination, err := r.worker.Recover(ctx)
	if err != nil {
		logger.WarnContext(ctx, "fixed worker unavailable", "error", err)
		return false
	}
	r.ready.Store(&destination)
	return true
}

func (r *fixedRecovery) run(ctx context.Context, logger *slog.Logger, link *fixedLink) {
	var expected fleet.Authority
	var disconnect context.CancelFunc
	for ctx.Err() == nil {
		if _, ok := r.worker.Controller.Peer(); !ok && link != nil {
			if disconnect != nil {
				disconnect()
			}
			disconnect = link.connect(ctx, &expected)
		}
		if r.ready.Load() == nil && r.recover(ctx, logger) && link == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-r.worker.Authority.Clock.After(time.Second):
		}
	}
}
