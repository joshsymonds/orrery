package main

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

// Keep independent registrations under relay shutdown. A missing managed
// journal or unavailable deployment leaves ordinary host traffic alone.
// The registrations follow the activated fleet's publications (see fixedSource), so a peer discovered after
// the start is served, and one withdrawn is no longer served.
func (h *sessionHost) serveFixed(
	ctx context.Context,
	relay *hostrelay.Relay,
	controller string,
	logger *slog.Logger,
) error {
	lifetime, cancel := context.WithCancel(ctx)
	var serving sync.WaitGroup
	if read := enginehost.FixedOwnerReads(h.fixedController); read != nil {
		register := func(call context.Context, peer hostrelay.FixedPeer) error {
			return relay.ServeExchanges(peer)(call, peer.Binding.Owner, read)
		}
		source := h.fixedSource()
		serving.Go(func() { serveFixedPeers(lifetime, source, controller, register, logger) })
	}
	err := relay.Serve(lifetime)
	cancel()
	serving.Wait()
	if err != nil {
		return fmt.Errorf("serve fixed relay: %w", err)
	}
	return nil
}

// fixedSource reads the fixed peers serveFixed serves. An activated fleet's peers are the newest snapshot of its
// services, with the signal of the publication after it. A fleet opened without an activation serves its static peers
// and has no signal.
func (h *sessionHost) fixedSource() fixedPeerSource {
	if h.fixedServices.live == nil {
		peers := h.fixedPeers
		return func() ([]hostrelay.FixedPeer, <-chan struct{}) { return peers, nil }
	}
	services := h.fixedServices
	return func() ([]hostrelay.FixedPeer, <-chan struct{}) {
		snapshot, changed := services.Watch()
		return fixedPeers(snapshot), changed
	}
}

// stopFleetDiscovery ends the discovery pass of the activated fleet and waits for the pass to end. The pass ends once
// its context is cancelled, and it publishes nothing after that, so no serving pass sees a later peer. It does nothing
// once run, and with no activated fleet.
func (h *sessionHost) stopFleetDiscovery() {
	if h.fixedStop == nil {
		return
	}
	h.fixedStop()
	h.fixedStop = nil
	// Join with a background context returns nil only once the pass has ended, and it never returns an error.
	_ = h.fixedServices.Join(context.Background())
}
