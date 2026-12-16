package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleetinventory/inventorytest"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
)

// silentHost is a peer whose reads never answer until the caller's context ends.
// It reports each entry so a test can see the constructor reach the peer.
type silentHost struct {
	hostexec.Host
	entered chan struct{}
	ended   chan struct{}
}

func (s silentHost) wait(ctx context.Context) {
	select {
	case s.entered <- struct{}{}:
	default:
	}
	<-ctx.Done()
	select {
	case s.ended <- struct{}{}:
	default:
	}
}

func (s silentHost) ReadFile(ctx context.Context, _ string) ([]byte, error) {
	s.wait(ctx)
	return nil, ctx.Err()
}

func (s silentHost) Command(ctx context.Context, _ hostexec.CommandCall) ([]byte, error) {
	s.wait(ctx)
	return nil, ctx.Err()
}

// silentPeerFixture is a controller whose fixed peer "lab" never answers. The
// relay and the installation stop with ctx.
func silentPeerFixture(
	t *testing.T,
	ctx context.Context,
) (ControllerState, ProductionConnections, func() (string, error), silentHost) {
	t.Helper()
	h := inventorytest.New(t)
	publicationProjects(t, h)
	h.Files["hosts.toml"] = strings.ReplaceAll(h.Files["hosts.toml"], "lab.invalid", "127.0.0.2")
	if err := os.WriteFile(filepath.Join(h.Config, "hosts.toml"), []byte(h.Files["hosts.toml"]), 0600); err != nil {
		t.Fatal(err)
	}
	machines, err := hosts.Load(h.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	runtime, commit := installedArtifacts(t)
	accepted, err := runtime.Release(ctx)
	if err != nil {
		t.Fatal(err)
	}
	running := accepted.Output
	exe := func() (string, error) { return filepath.Join(running, "bin/orreryd"), nil }
	release := func(call context.Context) (fi.RuntimeRelease, error) {
		return fi.ReleaseOutput(call, accepted.Output, commit)
	}
	peer := silentHost{Host: hostexec.NewLocal(), entered: make(chan struct{}, 16), ended: make(chan struct{}, 16)}
	// A listening loopback relay with synthetic WhoIs, bound as TestFleetR9_DeploymentPublication binds one.
	who := new(publicationWho)
	relay, err := hostrelay.Listen(ctx, hostrelay.Config{
		WhoIs:   who,
		Secret:  "synthetic-silent-peer-secret",
		Address: "127.0.0.1:0",
		Hosts:   machines.Hosts,
		Handler: http.NotFoundHandler(),
	})
	if err != nil {
		t.Fatal(err)
	}
	who.address = relay.Addr().String()
	go func() { _ = relay.Serve(ctx) }()
	state := ControllerState{
		Machines: machines,
		Relay:    relay,
		FleetInstallation: enginehost.FleetInstallation{
			Store:      h.Store,
			Controller: "control",
			Clock:      heldClock{at: h.At},
			StateDir:   h.State,
			Getenv:     h.Getenv,
			Hosts: hostexec.Map{
				"lab": peer,
				"desk": &productionOrigin{
					Host:    hostexec.NewLocal(),
					machine: h.Origin.Binding.Machine.MachineId,
					boot:    h.Origin.Binding.BootID,
				},
				"control": &productionOrigin{Host: hostexec.NewLocal(), machine: "control", boot: "controller-boot"},
			},
		},
	}
	connections := ProductionConnections{
		Release: release,
		Channel: func(_ context.Context, name string) (fleetinventory.Channel, error) {
			if name == "desk" {
				return h.Origin, nil
			}
			return nil, fi.ErrApprovalAbsent
		},
	}
	return state, connections, exe, peer
}

func TestFleetPublication_SilentPeerDoesNotHoldConstructor(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	state, connections, exe, peer := silentPeerFixture(t, ctx)
	type result struct {
		out ControllerServices
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := productionController(ctx, state, connections, exe)
		done <- result{out, err}
	}()

	// The constructor returns on its own; discovery reaches the silent peer in the background.
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("constructor: %v", r.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("constructor waits on a silent peer that never answers")
	}
	select {
	case <-peer.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("background discovery never reached the silent peer")
	}
}

func TestFleetPublication_CancelStopsDiscovery(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	state, connections, exe, peer := silentPeerFixture(t, ctx)
	out, err := productionController(ctx, state, connections, exe)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-peer.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("background discovery never reached the silent peer")
	}

	cancel()
	select {
	case <-out.live.stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("discovery ignored cancellation")
	}
	// A cancelled pass publishes nothing and settles nothing.
	select {
	case <-out.Settled():
		t.Fatal("cancelled discovery settled a snapshot")
	default:
	}
	if current := out.Current(); len(current.Fixed) != 0 || current.Unavailable["discovery"] != nil {
		t.Fatalf(
			"cancelled discovery changed the snapshot: fixed=%d unavailable=%v",
			len(current.Fixed),
			current.Unavailable,
		)
	}
}

// TestControllerLiveSettlesOnInitialRoundBeforePassEnds checks that the first complete publication settles the lifetime
// while its pass is still running: a pass that stays up for OnReady revalidation does not hold Settled back, and Join
// waits for the pass to end, which here is cancellation.
func TestControllerLiveSettlesOnInitialRoundBeforePassEnds(t *testing.T) {
	l := newControllerLive(ControllerServices{Unavailable: map[string]error{}})
	out := l.load()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	complete := make(chan struct{})
	go l.discover(ctx, func(call context.Context, emit func(ControllerServices, bool)) error {
		emit(ControllerServices{Unavailable: map[string]error{}}, false)
		select {
		case <-complete:
		case <-call.Done():
			return call.Err()
		}
		emit(ControllerServices{Unavailable: map[string]error{}}, true)
		<-call.Done()
		return call.Err()
	})
	select {
	case <-out.Settled():
		t.Fatal("an incomplete round settled the lifetime")
	case <-time.After(50 * time.Millisecond):
	}
	close(complete)
	select {
	case <-out.Settled():
	case <-time.After(10 * time.Second):
		t.Fatal("the initial round did not settle the lifetime")
	}
	joined := make(chan error, 1)
	go func() { joined <- out.Join(t.Context()) }()
	select {
	case err := <-joined:
		t.Fatalf("join returned while the pass still runs: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-joined:
		if err != nil {
			t.Fatalf("join after cancel: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("join did not return after the pass was cancelled")
	}
}

// TestControllerLiveFinitePassSettlesAndEnds checks the legacy finite pass, which has no Keeper: it emits its complete
// round and returns, so Settled and Join both finish without any cancellation.
func TestControllerLiveFinitePassSettlesAndEnds(t *testing.T) {
	l := newControllerLive(ControllerServices{Unavailable: map[string]error{}})
	out := l.load()
	go l.discover(t.Context(), func(_ context.Context, emit func(ControllerServices, bool)) error {
		emit(ControllerServices{Unavailable: map[string]error{}}, true)
		return nil
	})
	select {
	case <-out.Settled():
	case <-time.After(10 * time.Second):
		t.Fatal("a finite pass did not settle")
	}
	if err := out.Join(t.Context()); err != nil {
		t.Fatalf("join after a finite pass: %v", err)
	}
}

// blockingPass is a discovery pass that answers nothing until its context ends.
func blockingPass(call context.Context, _ func(ControllerServices, bool)) error {
	<-call.Done()
	return call.Err()
}

// A verified peer reaches Watch while another peer is silent, and the silent peer holds the lifetime until cancellation.
func TestFleetPublication_ReachablePeerWatchedBeforeSilentPeer(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	l := newControllerLive(ControllerServices{Unavailable: map[string]error{}})
	_, changed := l.load().Watch()
	probe := func(call context.Context, host hosts.Host) peerDiscovery {
		if host.Name == "silent" {
			<-call.Done()
			return peerDiscovery{name: host.Name}
		}
		return peerDiscovery{name: host.Name}
	}
	pass := func(call context.Context, emit func(ControllerServices, bool)) error {
		_, err := progressivePeers(
			call,
			[]hosts.Host{{Name: "reachable"}, {Name: "silent"}},
			probe,
			func(answers []peerDiscovery, complete bool) error {
				next := ControllerServices{Fixed: make(map[string]FixedService), Unavailable: map[string]error{}}
				for _, answer := range answers {
					next.Fixed[answer.name] = FixedService{}
				}
				emit(next, complete)
				return nil
			},
			nil,
		)
		return err
	}
	go l.discover(ctx, pass)

	select {
	case <-changed:
	case <-time.After(10 * time.Second):
		t.Fatal("verified peer was not published while the other was silent")
	}
	current := l.load()
	if _, ok := current.Fixed["reachable"]; !ok {
		t.Fatalf("published snapshot lacks the reachable peer: %v", current.Fixed)
	}
	if _, ok := current.Fixed["silent"]; ok {
		t.Fatal("published snapshot includes the silent peer before it answered")
	}
	select {
	case <-l.stopped:
		t.Fatal("discovery ended while a peer is silent")
	default:
	}
	select {
	case <-current.Settled():
		t.Fatal("snapshot settled before every peer answered")
	default:
	}

	cancel()
	if err := current.Join(t.Context()); err != nil {
		t.Fatalf("join after cancel: %v", err)
	}
}

func TestControllerLiveWatchSignalsNextPublication(t *testing.T) {
	l := newControllerLive(ControllerServices{Unavailable: map[string]error{}})
	out := l.load()
	snap, changed := out.Watch()
	if changed == nil {
		t.Fatal("a live snapshot has no publication signal")
	}
	select {
	case <-changed:
		t.Fatal("signal fired before any publication")
	default:
	}

	next := ControllerServices{Unavailable: map[string]error{"lab": errors.New("late")}}
	l.publish(next)
	select {
	case <-changed:
	default:
		t.Fatal("publication did not signal the watcher")
	}
	if len(snap.Unavailable) != 0 {
		t.Fatalf("watched snapshot changed: %v", snap.Unavailable)
	}

	again, nextChanged := out.Watch()
	if nextChanged == changed {
		t.Fatal("a publication reused the signal it already closed")
	}
	if again.Unavailable["lab"] == nil {
		t.Fatalf("watch did not return the newest snapshot: %v", again.Unavailable)
	}
	select {
	case <-nextChanged:
		t.Fatal("signal for the next publication fired early")
	default:
	}
}

func TestControllerServicesWatchStaticHasNoSignal(t *testing.T) {
	static := ControllerServices{Unavailable: map[string]error{"x": errors.New("y")}}
	snap, changed := static.Watch()
	if changed != nil {
		t.Fatal("a static snapshot has a publication signal")
	}
	if snap.Unavailable["x"] == nil {
		t.Fatal("static watch did not return its own snapshot")
	}
}

func TestControllerServicesJoinStaticReturnsAtOnce(t *testing.T) {
	if err := (ControllerServices{}).Join(t.Context()); err != nil {
		t.Fatalf("static join: %v", err)
	}
}

func TestControllerLiveJoinWaitsForDiscoveryEnd(t *testing.T) {
	l := newControllerLive(ControllerServices{})
	out := l.load()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go l.discover(ctx, blockingPass)

	joined := make(chan error, 1)
	go func() { joined <- out.Join(t.Context()) }()
	select {
	case err := <-joined:
		t.Fatalf("join returned before discovery ended: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-joined:
		if err != nil {
			t.Fatalf("join after cancel: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("join did not return after discovery was cancelled")
	}
}

func TestControllerLiveJoinHonoursItsOwnContext(t *testing.T) {
	l := newControllerLive(ControllerServices{})
	out := l.load()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go l.discover(ctx, blockingPass)

	joinCtx, end := context.WithCancel(t.Context())
	end()
	if err := out.Join(joinCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("join with a finished context returned %v, want context.Canceled", err)
	}
}

func TestControllerLiveIdleJoinReturnsAtOnce(t *testing.T) {
	l := newControllerLive(ControllerServices{})
	l.idle()
	out := l.load()
	select {
	case <-out.Settled():
	default:
		t.Fatal("an idle lifetime is not settled")
	}
	if err := out.Join(t.Context()); err != nil {
		t.Fatalf("join of an idle lifetime: %v", err)
	}
}

func TestControllerLiveFailedPassSignalsWatcher(t *testing.T) {
	l := newControllerLive(ControllerServices{Unavailable: map[string]error{"lab": errors.New("slow")}})
	out := l.load()
	_, changed := out.Watch()
	gate := make(chan struct{})
	go l.discover(t.Context(), func(context.Context, func(ControllerServices, bool)) error {
		<-gate
		return errors.New("pass failed")
	})
	close(gate)
	select {
	case <-changed:
	case <-time.After(10 * time.Second):
		t.Fatal("a finished pass did not signal the watcher")
	}
	current := out.Current()
	if current.Unavailable["discovery"] == nil || current.Unavailable["lab"] == nil {
		t.Fatalf("failed pass did not publish its failure beside the old failures: %v", current.Unavailable)
	}
	if err := out.Join(t.Context()); err != nil {
		t.Fatalf("join after a finished pass: %v", err)
	}
}

func TestFleetPublication_WatchHoldsUntilCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	state, connections, exe, peer := silentPeerFixture(t, ctx)
	out, err := productionController(ctx, state, connections, exe)
	if err != nil {
		t.Fatal(err)
	}
	_, changed := out.Watch()
	if changed == nil {
		t.Fatal("a live controller has no publication signal")
	}
	select {
	case <-peer.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("background discovery never reached the silent peer")
	}
	select {
	case <-changed:
		t.Fatal("a silent peer published a snapshot")
	default:
	}

	cancel()
	if err := out.Join(t.Context()); err != nil {
		t.Fatalf("join after cancel: %v", err)
	}
	select {
	case <-changed:
		t.Fatal("a cancelled pass signalled a publication")
	default:
	}
}
