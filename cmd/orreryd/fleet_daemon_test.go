package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"reflect"
	"testing"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/store"
)

// daemonWhoIs names the relay's own address as an untagged device of the owner at 127.0.0.1, which both the relay's
// startup login check and JournalEndpoint need.
type daemonWhoIs struct{}

// WhoIs implements node.WhoIs.
func (daemonWhoIs) WhoIs(_ context.Context, _ string) (*apitype.WhoIsResponse, error) {
	return &apitype.WhoIsResponse{
		Node: &tailcfg.Node{
			StableID:  "stable-controller",
			Addresses: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
		},
		UserProfile: &tailcfg.UserProfile{LoginName: relayOwnerLogin},
	}, nil
}

// TestFleetDaemon_RelayAllocation checks the relay that startup allocates before the fleet is activated: an ordinary
// controller allocates none, a configured one binds the agents of hosts.toml without serving them, and a configured one
// with no fleet secret is refused before anything is activated.
func TestFleetDaemon_RelayAllocation(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	t.Run("no relay listen allocates nothing", func(t *testing.T) {
		getenv, _ := hostMigrationEnv(t, relayHostsFile)
		prepared, err := allocateRelay(t.Context(), options{}, nil, getenv, logger)
		if err != nil || prepared.relay != nil {
			t.Fatalf("allocate without --relay-listen: prepared=%v err=%v", prepared, err)
		}
	})
	t.Run("configured relay is bound but not serving", func(t *testing.T) {
		getenv, _ := hostMigrationEnv(t, relayHostsFile)
		opts := options{relayListen: "127.0.0.1:0", fleetSecret: relaySecretFile(t), relayWhoIs: daemonWhoIs{}}
		prepared, err := allocateRelay(t.Context(), opts, nil, getenv, logger)
		if err != nil || prepared.relay == nil {
			t.Fatalf("allocate with hosts listed: prepared=%v err=%v", prepared, err)
		}
		t.Cleanup(func() {
			if err := prepared.relay.Abort(); err != nil {
				t.Errorf("abort the allocated relay: %v", err)
			}
		})
		addr := prepared.relay.Relay().Addr()
		if addr == nil {
			t.Fatal("allocated relay has no bound address")
		}
		conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", addr.String())
		if err != nil {
			t.Fatalf("bound relay at %s refused a dial: %v", addr, err)
		}
		if err := conn.Close(); err != nil {
			t.Errorf("close the dial to %s: %v", addr, err)
		}
		if len(prepared.file.Hosts) != 1 || prepared.file.Hosts[0].Name != relayAgentName {
			t.Fatalf("allocated agents %+v, want the hosts.toml agent %q", prepared.file.Hosts, relayAgentName)
		}
	})
	t.Run("missing fleet secret is refused before activation", func(t *testing.T) {
		getenv, _ := hostMigrationEnv(t, relayHostsFile)
		prepared, err := allocateRelay(t.Context(), options{relayListen: "127.0.0.1:0"}, nil, getenv, logger)
		if err == nil || prepared.relay != nil {
			t.Fatalf("allocate with no --fleet-secret: prepared=%v err=%v", prepared, err)
		}
	})
	t.Run("hosts file listing no host allocates nothing", func(t *testing.T) {
		getenv, _ := hostMigrationEnv(t, "")
		opts := options{relayListen: "127.0.0.1:0", fleetSecret: relaySecretFile(t)}
		prepared, err := allocateRelay(t.Context(), opts, nil, getenv, logger)
		if err != nil || prepared.relay != nil {
			t.Fatalf("allocate with no hosts listed: prepared=%v err=%v", prepared, err)
		}
	})
}

// TestFleetDaemon_ActivationJournalAndKeeper checks that an activation of a bound relay gives the opener a real journal
// endpoint on that relay and the Keeper of the fleet, with the relay not yet serving. A failed activation then frees the
// relay's address.
func TestFleetDaemon_ActivationJournalAndKeeper(t *testing.T) {
	ctx := t.Context()
	fixture := productionFixture(t)
	logger := slog.New(slog.DiscardHandler)
	getenv, _ := hostMigrationEnv(t, relayHostsFile)
	opts := options{relayListen: "127.0.0.1:0", fleetSecret: relaySecretFile(t), relayWhoIs: daemonWhoIs{}}
	prepared, err := allocateRelay(ctx, opts, fixture.state.Store, getenv, logger)
	if err != nil || prepared.relay == nil {
		t.Fatalf("allocate relay: prepared=%v err=%v", prepared, err)
	}
	daemon := newSessionHost(logger)
	daemon.prepared = prepared
	keeper := new(fleetctl.Keeper)
	fleet := &enginehost.Fleet{Keeper: keeper}
	connections := ProductionConnections{Keeper: fleetKeeper(fleet)}
	opened := false
	open := func(call context.Context, s ControllerState, conn ProductionConnections) (ControllerServices, error) {
		opened = true
		if conn.Keeper != keeper {
			t.Errorf("opener got Keeper %p, want the fleet's Keeper %p", conn.Keeper, keeper)
		}
		if s.Relay == nil || s.Relay != prepared.relay.Relay() {
			t.Errorf("opener got relay %p, want the prepared relay %p", s.Relay, prepared.relay.Relay())
		}
		if _, err := s.Relay.JournalEndpoint(call, s.Controller); err != nil {
			t.Errorf("journal endpoint at activation: %v", err)
		}
		return ControllerServices{}, errors.New("stop after the journal check")
	}
	err = daemon.startActivatedFleet(
		ctx, open, fixture.state.Store, fixture.state.Controller, fixture.state.StateDir, fixture.state.Getenv,
		fixture.state.Hosts, connections, fleetPorts{}, logger,
	)
	if err == nil || !opened {
		t.Fatalf("activation with a failing opener: opened=%v err=%v", opened, err)
	}
	if daemon.relayDone != nil || daemon.stopRelay != nil {
		t.Fatal("the relay serves before startRelay binds its handler")
	}
	daemon.abortRelayOnFailure(&err)
	requireFreeAddress(t, prepared.relay.Relay().Addr().String())
}

// requireFreeAddress fails the test unless addr can be listened on, which it can once the relay that held it is aborted.
func requireFreeAddress(t *testing.T, addr string) {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatalf("the aborted relay still holds %s: %v", addr, err)
	}
	if err := ln.Close(); err != nil {
		t.Fatalf("close the re-listen at %s: %v", addr, err)
	}
}

// TestFleetDaemon_ActivationFailureHasNoFallback checks that a fleet activation that fails fails the start: the legacy
// broker is not published in its place, and no machines, signals or loss judge are wired.
func TestFleetDaemon_ActivationFailureHasNoFallback(t *testing.T) {
	ctx := t.Context()
	fixture := productionFixture(t)
	logger := slog.New(slog.DiscardHandler)
	getenv, _ := hostMigrationEnv(t, relayHostsFile)
	opts := options{relayListen: "127.0.0.1:0", fleetSecret: relaySecretFile(t), relayWhoIs: daemonWhoIs{}}
	prepared, err := allocateRelay(ctx, opts, fixture.state.Store, getenv, logger)
	if err != nil || prepared.relay == nil {
		t.Fatalf("allocate relay: prepared=%v err=%v", prepared, err)
	}
	daemon := newSessionHost(logger)
	daemon.prepared = prepared
	// No hosts resolver is a refusal the activation makes before any service is built, so the start fails there.
	err = daemon.startActivatedFleet(ctx, NewProductionController, fixture.state.Store, fixture.state.Controller,
		fixture.state.StateDir, fixture.state.Getenv, nil, ProductionConnections{}, fleetPorts{}, logger)
	if err == nil {
		t.Fatal("fleet activation without a host resolver started")
	}
	if daemon.broker != nil || daemon.pools != nil || daemon.fixedController != nil {
		t.Fatal("a failed fleet activation published fleet ports")
	}
	if daemon.machines != nil || daemon.lost != nil || !reflect.ValueOf(daemon.signals).IsZero() {
		t.Fatal("a failed fleet activation wired the machine reads")
	}
	daemon.abortRelayOnFailure(&err)
	requireFreeAddress(t, prepared.relay.Relay().Addr().String())
}

// TestFleetDaemon_SharedMachines checks that the machine reads, signals and loss judge are wired from a broker and its
// live runs by the one shared step that the legacy broker and an activated fleet both run.
func TestFleetDaemon_SharedMachines(t *testing.T) {
	st := productionFixture(t).state.Store
	daemon := newSessionHost(slog.New(slog.DiscardHandler))
	daemon.broker = new(grants.Broker)
	daemon.wireMachines(st, slog.New(slog.DiscardHandler))
	if daemon.machines == nil || daemon.lost == nil || reflect.ValueOf(daemon.signals).IsZero() {
		t.Fatalf("wired machines=%v signals=%v lost=%v, want all three",
			daemon.machines != nil, !reflect.ValueOf(daemon.signals).IsZero(), daemon.lost != nil)
	}
}

// stubHosts is a non-nil hosts resolver for activation guards. Activation refuses before it resolves a host.
type stubHosts struct{ hostexec.Hosts }

// TestActivateFleetFailureEndsDiscovery checks that an activation which fails after its services are opened ends their
// discovery pass and waits for it, so no discovery outlives a failed start. The pass ends only when its context is
// cancelled, so the activation returns only after that cancellation reached it.
func TestActivateFleetFailureEndsDiscovery(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	var live *controllerLive
	open := func(ctx context.Context, _ ControllerState, _ ProductionConnections) (ControllerServices, error) {
		live = newControllerLive(ControllerServices{})
		go live.discover(ctx, func(call context.Context, _ func(ControllerServices, bool)) error {
			<-call.Done()
			return call.Err()
		})
		return live.load(), nil
	}
	state := ControllerState{
		FleetInstallation: enginehost.FleetInstallation{
			Store:      &store.Store{},
			Clock:      clock.System{},
			Controller: "lab",
			StateDir:   t.TempDir(),
			Getenv:     func(string) string { return "" },
			Hosts:      stubHosts{},
		},
		Relay: &hostrelay.Relay{},
	}
	h := &sessionHost{}
	_, err := activateFleet(
		t.Context(),
		h,
		open,
		state,
		ProductionConnections{},
		fleetStartupRuled(logger, fleetPorts{}),
	)
	if err == nil {
		t.Fatal("activation with an unconfigured service set succeeded, want a configure failure")
	}
	if live == nil {
		t.Fatal("activation never opened the fleet services")
	}
	select {
	case <-live.stopped:
	default:
		t.Fatalf("discovery pass still running after the failed activation returned: %v", err)
	}
	if h.fixedStop != nil || h.fixedServices.live != nil || h.broker != nil {
		t.Fatal("failed activation left fleet state on the host")
	}
}
