package main

import (
	"context"
	"log/slog"

	"github.com/joshsymonds/orrery/internal/hostrelay"
)

// fixedPeerSource yields the peers a serving pass should hold, and the signal that closes when they change. A nil signal
// never fires, which is a static set of peers.
type fixedPeerSource func() ([]hostrelay.FixedPeer, <-chan struct{})

// fixedRegister registers one peer on the relay and returns once ctx ends.
type fixedRegister func(context.Context, hostrelay.FixedPeer) error

// servedPeer is one peer's registration: cancel ends it, and done closes once its register call has returned.
type servedPeer struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// serveFixedPeers holds a registration for each authenticated peer of source until ctx ends. Each snapshot from source
// replaces the registrations of the one before it. Each one ends, and the relay has dropped it, before its replacement
// starts, so no worker is registered twice and none is served a peer the controller has since published over.
func serveFixedPeers(
	ctx context.Context,
	source fixedPeerSource,
	controller string,
	register fixedRegister,
	logger *slog.Logger,
) {
	var active []*servedPeer
	stop := func() {
		for _, reg := range active {
			reg.cancel()
			<-reg.done
		}
		active = nil
	}
	defer stop()
	for {
		peers, changed := source()
		stop()
		for _, peer := range authenticatedPeers(peers, controller, logger) {
			active = append(active, startServedPeer(ctx, peer, register, logger))
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
	}
}

// startServedPeer runs register for peer on a context that ctx's end or the returned cancel ends.
func startServedPeer(
	ctx context.Context,
	peer hostrelay.FixedPeer,
	register fixedRegister,
	logger *slog.Logger,
) *servedPeer {
	regCtx, cancel := context.WithCancel(ctx)
	reg := &servedPeer{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(reg.done)
		defer cancel()
		if err := register(regCtx, peer); err != nil {
			logger.WarnContext(regCtx, "fixed owner unavailable", "host", peer.Binding.Worker.Name, "err", err)
		}
	}()
	return reg
}

// authenticatedPeers returns the peers that controller may serve, in the order given, with one peer per worker. A peer
// is skipped unless it names controller and its binding is valid with a read to check it, and a second peer for a worker
// is skipped too. With no controller nothing is served.
func authenticatedPeers(peers []hostrelay.FixedPeer, controller string, logger *slog.Logger) []hostrelay.FixedPeer {
	if controller == "" {
		return nil
	}
	seen := make(map[string]bool, len(peers))
	served := make([]hostrelay.FixedPeer, 0, len(peers))
	for _, peer := range peers {
		name := peer.Binding.Worker.Name
		if peer.Binding.Controller.Name != controller {
			continue
		}
		if peer.Current == nil || !peer.Binding.Valid() {
			logger.Warn("fixed peer not authenticated", "host", name)
			continue
		}
		if seen[name] {
			logger.Warn("fixed peer registered twice, keeping the first", "host", name)
			continue
		}
		seen[name] = true
		served = append(served, peer)
	}
	return served
}
