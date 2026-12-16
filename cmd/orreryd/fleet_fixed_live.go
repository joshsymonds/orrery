package main

import (
	"context"
	"log/slog"
	"sync/atomic"

	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

// fixedPeerSource yields the peers a serving pass should hold, and the signal that closes when they change. A nil signal
// never fires, which is a static set of peers.
type fixedPeerSource func() ([]hostrelay.FixedPeer, <-chan struct{})

// fixedRegister registers one peer on the relay and returns once ctx ends.
type fixedRegister func(context.Context, hostrelay.FixedPeer) error

// servedPeer is one peer's registration. latest is the peer of the newest publication this registration serves, and its
// read is the one every connection check uses. cancel ends the registration, and done closes once its register call has
// returned.
type servedPeer struct {
	latest atomic.Pointer[hostrelay.FixedPeer]
	cancel context.CancelFunc
	done   chan struct{}
}

// serveFixedPeers holds a registration for each authenticated peer of source until ctx ends. Each snapshot from source
// is reconciled with the registrations before it (see reconcileServed), so an unchanged peer keeps its registration.
// Shutdown ends every registration, and the relay drops each one, before serveFixedPeers returns.
func serveFixedPeers(
	ctx context.Context,
	source fixedPeerSource,
	controller string,
	register fixedRegister,
	logger *slog.Logger,
) {
	var active []*servedPeer
	defer func() {
		for _, reg := range active {
			reg.stop()
		}
	}()
	for {
		peers, changed := source()
		active = reconcileServed(ctx, active, authenticatedPeers(peers, controller, logger), register, logger)
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
	}
}

// reconcileServed brings the registrations in line with the authenticated peers of one snapshot. A registration whose
// register call is still running and whose binding matches its worker's peer in full is kept, and it reads through that
// peer from now on, so its checks use the newest read and no superseded one. Any other registration ends, and the relay
// has dropped it, before a replacement for its worker starts. A peer with no kept registration is started.
func reconcileServed(
	ctx context.Context,
	active []*servedPeer,
	peers []hostrelay.FixedPeer,
	register fixedRegister,
	logger *slog.Logger,
) []*servedPeer {
	wanted := make(map[string]hostrelay.FixedPeer, len(peers))
	for _, peer := range peers {
		wanted[peer.Binding.Worker.Name] = peer
	}
	kept := make(map[string]bool, len(peers))
	next := make([]*servedPeer, 0, len(peers))
	for _, reg := range active {
		registered := reg.latest.Load()
		name := registered.Binding.Worker.Name
		if peer, ok := wanted[name]; ok && reg.running() && registered.Binding.Matches(peer.Binding) {
			reg.latest.Store(&peer)
			kept[name] = true
			next = append(next, reg)
			continue
		}
		reg.stop()
	}
	for _, peer := range peers {
		if !kept[peer.Binding.Worker.Name] {
			next = append(next, startServedPeer(ctx, peer, register, logger))
		}
	}
	return next
}

// running reports whether the register call of reg has not returned yet.
func (reg *servedPeer) running() bool {
	select {
	case <-reg.done:
		return false
	default:
		return true
	}
}

// stop ends the registration and returns once the relay has dropped it.
func (reg *servedPeer) stop() {
	reg.cancel()
	<-reg.done
}

// startServedPeer runs register for peer on a context that ctx's end or the returned registration's stop ends. The
// peer it registers reads through the newest publication, which reconcileServed keeps current.
func startServedPeer(
	ctx context.Context,
	peer hostrelay.FixedPeer,
	register fixedRegister,
	logger *slog.Logger,
) *servedPeer {
	regCtx, cancel := context.WithCancel(ctx)
	reg := &servedPeer{cancel: cancel, done: make(chan struct{})}
	reg.latest.Store(&peer)
	served := peer
	served.Current = func(call context.Context) (fleetinstall.FixedBinding, error) {
		return reg.latest.Load().Current(call)
	}
	go func() {
		err := register(regCtx, served)
		cancel()
		close(reg.done)
		if err != nil {
			logger.WarnContext(ctx, "fixed owner unavailable", "host", peer.Binding.Worker.Name, "err", err)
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
