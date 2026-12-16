package main

import (
	"context"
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
		t.Fatalf("cancelled discovery changed the snapshot: fixed=%d unavailable=%v", len(current.Fixed), current.Unavailable)
	}
}
