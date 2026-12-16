package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

const testController = "control"

// livePeerOf is a peer of worker name, owned by owner, served by controller. Its binding is valid and its current read
// returns that binding.
func livePeerOf(name, owner, controller string) hostrelay.FixedPeer {
	binding := fleetinstall.FixedBinding{
		Worker: fleet.Authority{
			Name: name, Mapping: "private", Worker: true, BootID: "boot-" + name,
			Machine: &fv.FleetMachine{MachineId: name, Incarnation: "service"},
		},
		Controller: fleet.Authority{
			Name: controller, Mapping: "private", Controller: true, BootID: "boot-" + controller,
			Machine: &fv.FleetMachine{MachineId: controller + "-machine", Incarnation: "service"},
		},
		Owner: fleetinstall.ServiceIdentity{Principal: owner, Protocol: fleetinstall.FixedOwner, Revision: "release"},
		Journal: fleetinstall.ServiceIdentity{
			Principal: "journal", Protocol: fleetinstall.FixedJournal, Revision: "release",
		},
	}
	return hostrelay.FixedPeer{
		Binding: binding,
		Current: func(context.Context) (fleetinstall.FixedBinding, error) { return binding, nil },
	}
}

func livePeer(name, owner string) hostrelay.FixedPeer { return livePeerOf(name, owner, testController) }

// snapshotWith is a controller snapshot that publishes peers under their worker names.
func snapshotWith(peers ...hostrelay.FixedPeer) ControllerServices {
	fixed := make(map[string]FixedService, len(peers))
	for _, peer := range peers {
		fixed[peer.Binding.Worker.Name] = FixedService{Peer: peer}
	}
	return ControllerServices{InstalledServices: InstalledServices{Fixed: fixed}}
}

// registration is one event of the fake relay: a peer registered, or a registration that ended.
type registration struct {
	worker, owner string
	ended         bool
}

// registrar stands in for the relay's ServeExchanges. It counts the live registrations of each worker and records the
// peak, so a duplicate registration shows as a peak above one.
type registrar struct {
	mu     sync.Mutex
	active map[string]int
	peak   map[string]int
	events chan registration
}

func newRegistrar() *registrar {
	return &registrar{active: map[string]int{}, peak: map[string]int{}, events: make(chan registration, 64)}
}

func (r *registrar) register(ctx context.Context, peer hostrelay.FixedPeer) error {
	name, owner := peer.Binding.Worker.Name, peer.Binding.Owner.Principal
	r.mu.Lock()
	r.active[name]++
	r.peak[name] = max(r.peak[name], r.active[name])
	r.mu.Unlock()
	r.events <- registration{worker: name, owner: owner}
	<-ctx.Done()
	r.mu.Lock()
	r.active[name]--
	r.mu.Unlock()
	r.events <- registration{worker: name, owner: owner, ended: true}
	return nil
}

// awaitEvent reads relay events until one matches the worker, its owner and whether it ended.
func awaitEvent(t *testing.T, r *registrar, want registration) {
	t.Helper()
	for {
		select {
		case got := <-r.events:
			if got == want {
				return
			}
		case <-t.Context().Done():
			t.Fatalf("no relay event %+v before the test ended", want)
		}
	}
}

// TestServeFixedPeersPublishesAfterEmptySnapshot checks that a peer published after an empty initial snapshot is
// registered, and that its registration ends when the lifetime is cancelled.
func TestServeFixedPeersPublishesAfterEmptySnapshot(t *testing.T) {
	live := newControllerLive(ControllerServices{})
	h := &sessionHost{fixedServices: live.load()}
	ctx, cancel := context.WithCancel(t.Context())
	reg := newRegistrar()
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveFixedPeers(ctx, h.fixedSource(), testController, reg.register, slog.New(slog.DiscardHandler))
	}()

	live.publish(snapshotWith(livePeer("lab", "owner-a")))
	awaitEvent(t, reg, registration{worker: "lab", owner: "owner-a"})

	cancel()
	awaitEvent(t, reg, registration{worker: "lab", owner: "owner-a", ended: true})
	<-done
	if reg.active["lab"] != 0 {
		t.Fatalf("registrations still live after cancel: %d", reg.active["lab"])
	}
}

// TestServeFixedPeersReplacesWithoutDuplicates checks that a republished peer replaces its registration: the old one
// ends before the new one starts, and a withdrawn peer's registration ends with nothing to replace it.
func TestServeFixedPeersReplacesWithoutDuplicates(t *testing.T) {
	live := newControllerLive(ControllerServices{})
	h := &sessionHost{fixedServices: live.load()}
	ctx, cancel := context.WithCancel(t.Context())
	reg := newRegistrar()
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveFixedPeers(ctx, h.fixedSource(), testController, reg.register, slog.New(slog.DiscardHandler))
	}()

	live.publish(snapshotWith(livePeer("lab", "owner-a")))
	awaitEvent(t, reg, registration{worker: "lab", owner: "owner-a"})

	live.publish(snapshotWith(livePeer("lab", "owner-b")))
	awaitEvent(t, reg, registration{worker: "lab", owner: "owner-a", ended: true})
	awaitEvent(t, reg, registration{worker: "lab", owner: "owner-b"})

	live.publish(snapshotWith())
	awaitEvent(t, reg, registration{worker: "lab", owner: "owner-b", ended: true})

	cancel()
	<-done
	if reg.peak["lab"] != 1 {
		t.Fatalf("worker lab had %d live registrations at once, want at most 1", reg.peak["lab"])
	}
}

// TestServeFixedPeersServesAuthenticatedPeersOnly checks that only a peer of the serving controller whose binding is
// valid and whose read exists is registered, once per worker.
func TestServeFixedPeersServesAuthenticatedPeersOnly(t *testing.T) {
	unread := livePeer("unread", "owner-u")
	unread.Current = nil
	unpinned := livePeer("unpinned", "owner-p")
	unpinned.Binding.Worker.Machine = nil
	peers := []hostrelay.FixedPeer{
		livePeer("lab", "owner-a"),
		livePeerOf("other", "owner-o", "elsewhere"),
		unread,
		unpinned,
		livePeer("lab", "owner-dup"),
	}
	reg := newRegistrar()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	// The snapshot never changes, so its change signal is a channel nothing ever closes.
	unchanged := make(chan struct{})
	source := func() ([]hostrelay.FixedPeer, <-chan struct{}) { return peers, unchanged }
	go func() {
		defer close(done)
		serveFixedPeers(ctx, source, testController, reg.register, slog.New(slog.DiscardHandler))
	}()

	awaitEvent(t, reg, registration{worker: "lab", owner: "owner-a"})
	cancel()
	awaitEvent(t, reg, registration{worker: "lab", owner: "owner-a", ended: true})
	<-done
	if len(reg.peak) != 1 || reg.peak["lab"] != 1 {
		t.Fatalf("registered workers %v, want only lab once", reg.peak)
	}
}

// errStaleRead is what a superseded publication's read now returns, so a registration reading through it is visible.
var errStaleRead = errors.New("superseded read")

// nextEvent returns the next relay event, which must come without waiting for another.
func nextEvent(t *testing.T, r *registrar) registration {
	t.Helper()
	select {
	case got := <-r.events:
		return got
	case <-t.Context().Done():
		t.Fatal("no relay event before the test ended")
	}
	return registration{}
}

// signalWriter sends on ch each write that contains text, so a test can wait for a log line.
type signalWriter struct {
	text string
	ch   chan<- struct{}
}

func (w signalWriter) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(w.text)) {
		select {
		case w.ch <- struct{}{}:
		default:
		}
	}
	return len(p), nil
}

// TestServeFixedPeersKeepsUnchangedPeerOnPublication checks that a publication adding another worker leaves the
// registration of an unchanged authenticated peer running. Only the new worker is registered.
func TestServeFixedPeersKeepsUnchangedPeerOnPublication(t *testing.T) {
	live := newControllerLive(ControllerServices{})
	h := &sessionHost{fixedServices: live.load()}
	ctx, cancel := context.WithCancel(t.Context())
	reg := newRegistrar()
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveFixedPeers(ctx, h.fixedSource(), testController, reg.register, slog.New(slog.DiscardHandler))
	}()

	live.publish(snapshotWith(livePeer("lab", "owner-a")))
	awaitEvent(t, reg, registration{worker: "lab", owner: "owner-a"})

	live.publish(snapshotWith(livePeer("lab", "owner-a"), livePeer("other", "owner-b")))
	if got := nextEvent(t, reg); got != (registration{worker: "other", owner: "owner-b"}) {
		t.Fatalf("event after the second worker arrived %+v, want other registered and lab untouched", got)
	}

	cancel()
	<-done
	if reg.peak["lab"] != 1 {
		t.Fatalf("lab had %d live registrations at once, want 1", reg.peak["lab"])
	}
}

// TestServeFixedPeersKeptRegistrationReadsNewestCurrent checks that a kept registration checks its connections against
// the newest publication's read, never the read it started with.
func TestServeFixedPeersKeptRegistrationReadsNewestCurrent(t *testing.T) {
	live := newControllerLive(ControllerServices{})
	h := &sessionHost{fixedServices: live.load()}
	ctx, cancel := context.WithCancel(t.Context())
	reg := newRegistrar()
	var first atomic.Pointer[hostrelay.FixedPeer]
	register := func(call context.Context, peer hostrelay.FixedPeer) error {
		if peer.Binding.Worker.Name == "lab" {
			first.CompareAndSwap(nil, &peer)
		}
		return reg.register(call, peer)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveFixedPeers(ctx, h.fixedSource(), testController, register, slog.New(slog.DiscardHandler))
	}()

	live.publish(snapshotWith(livePeer("lab", "owner-a")))
	awaitEvent(t, reg, registration{worker: "lab", owner: "owner-a"})

	fresh := livePeer("lab", "owner-a")
	fresh.Current = func(context.Context) (fleetinstall.FixedBinding, error) {
		return fleetinstall.FixedBinding{}, errStaleRead
	}
	live.publish(snapshotWith(fresh, livePeer("other", "owner-b")))
	awaitEvent(t, reg, registration{worker: "other", owner: "owner-b"})

	_, err := first.Load().Current(t.Context())
	cancel()
	<-done
	if !errors.Is(err, errStaleRead) {
		t.Fatalf("kept registration read %v, want the newest publication's read", err)
	}
}

// TestServeFixedPeersReadmitsFailedRegistration checks that a registration the relay refused is started again by the
// next publication, and that it is not started before one.
func TestServeFixedPeersReadmitsFailedRegistration(t *testing.T) {
	live := newControllerLive(ControllerServices{})
	h := &sessionHost{fixedServices: live.load()}
	ctx, cancel := context.WithCancel(t.Context())
	reg := newRegistrar()
	var calls atomic.Int32
	register := func(call context.Context, peer hostrelay.FixedPeer) error {
		if calls.Add(1) == 1 {
			return errors.New("refused")
		}
		return reg.register(call, peer)
	}
	refused := make(chan struct{}, 1)
	logger := slog.New(slog.NewTextHandler(signalWriter{text: "fixed owner unavailable", ch: refused}, nil))
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveFixedPeers(ctx, h.fixedSource(), testController, register, logger)
	}()

	live.publish(snapshotWith(livePeer("lab", "owner-a")))
	select {
	case <-refused:
	case <-t.Context().Done():
		t.Fatal("the refused registration was not reported")
	}

	live.publish(snapshotWith(livePeer("lab", "owner-a"), livePeer("other", "owner-b")))
	awaitEvent(t, reg, registration{worker: "lab", owner: "owner-a"})

	cancel()
	<-done
}
