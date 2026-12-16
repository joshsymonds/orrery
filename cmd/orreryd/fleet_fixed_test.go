package main

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostrelay"
)

// TestFixedSourceStaticServesOpenedPeers checks that a fleet opened without an activated snapshot serves the peers it
// was opened with, as one fixed set that never changes.
func TestFixedSourceStaticServesOpenedPeers(t *testing.T) {
	h := &sessionHost{fixedPeers: []hostrelay.FixedPeer{livePeer("lab", "owner-a")}}
	peers, changed := h.fixedSource()()
	if len(peers) != 1 || peers[0].Binding.Worker.Name != "lab" {
		t.Fatalf("static peers %v, want lab", peers)
	}
	if changed != nil {
		t.Fatal("static source has a publication signal, want none")
	}
}

// TestFixedSourceFollowsPublications checks that an activated fleet's source reports the peers of each publication, and
// that its signal closes at the next one.
func TestFixedSourceFollowsPublications(t *testing.T) {
	live := newControllerLive(ControllerServices{})
	h := &sessionHost{fixedServices: live.load()}
	source := h.fixedSource()
	peers, changed := source()
	if len(peers) != 0 || changed == nil {
		t.Fatalf("initial snapshot peers %d signal %v, want none and a signal", len(peers), changed != nil)
	}
	live.publish(snapshotWith(livePeer("lab", "owner-a")))
	select {
	case <-changed:
	case <-t.Context().Done():
		t.Fatal("publication did not close the signal of the snapshot before it")
	}
	peers, _ = source()
	if len(peers) != 1 || peers[0].Binding.Worker.Name != "lab" {
		t.Fatalf("published peers %v, want lab", peers)
	}
}

// TestStopFleetDiscoveryEndsPassAndWaits checks that shutdown cancels the discovery pass of the activated fleet, waits
// for the pass to end, and does nothing once run again.
func TestStopFleetDiscoveryEndsPassAndWaits(t *testing.T) {
	live := newControllerLive(ControllerServices{})
	ctx, cancel := context.WithCancel(t.Context())
	go live.discover(ctx, func(call context.Context) (ControllerServices, error) {
		<-call.Done()
		return ControllerServices{}, call.Err()
	})
	h := &sessionHost{fixedServices: live.load(), fixedStop: cancel}

	h.stopFleetDiscovery()
	select {
	case <-live.stopped:
	default:
		t.Fatal("discovery pass still running after stopFleetDiscovery returned")
	}
	if h.fixedStop != nil {
		t.Fatal("stopFleetDiscovery kept its cancel function")
	}
	h.stopFleetDiscovery()
}
