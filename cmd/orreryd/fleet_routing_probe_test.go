package main

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// routingProbeHost is a hostexec.Host that counts the git calls made through it. It never runs git, so a probe that
// reaches it proves only which Host the call resolved to.
type routingProbeHost struct {
	hostexec.Host
	calls *int
}

// Git counts the call and returns nothing.
func (h routingProbeHost) Git(_ context.Context, _ hostexec.GitCall) ([]byte, error) {
	*h.calls++
	return nil, nil
}

// TestFleetRoutingProbe checks the routing of an activated fleet's start through startFleetService. The interpreter's
// pass has its hosts initialized before the fleet is activated, host b resolves to the host the start was given, and
// the controller's own host is wrapped by the options for administrative operations. The fleet's steps run on the
// controller and resolve every host through the same hosts, under the step-worktrees directory of the state directory.
// The activation fails on a runtime that cannot be verified, so no real traffic and no fallback to the legacy broker.
func TestFleetRoutingProbe(t *testing.T) {
	ctx := t.Context()
	fixture := productionFixture(t)
	logger := slog.New(slog.DiscardHandler)
	getenv, _ := hostMigrationEnv(t, relayHostsFile)
	controller, stateDir := fixture.state.Controller, fixture.state.StateDir
	var bCalls, ownCalls int
	failed := errors.New("injected runtime")
	opts := options{
		relayListen: "127.0.0.1:0", fleetSecret: relaySecretFile(t), relayWhoIs: daemonWhoIs{},
		fleetRuntime: &fleetRuntimeSeam{
			executable: func() (string, error) { return "", failed },
			release: func(context.Context) (fleetinstall.RuntimeRelease, error) {
				return fleetinstall.RuntimeRelease{}, failed
			},
		},
		hostWrap: func(name string, host hostexec.Host) hostexec.Host {
			if name == controller {
				return routingProbeHost{Host: host, calls: &ownCalls}
			}
			return host
		},
	}
	hosts := hostexec.Map{"b": routingProbeHost{calls: &bCalls}}
	prepared, err := allocateRelay(ctx, opts, fixture.state.Store, getenv, logger)
	if err != nil || prepared.relay == nil {
		t.Fatalf("allocate relay: prepared=%v err=%v", prepared, err)
	}
	daemon := newSessionHost(logger)
	daemon.prepared = prepared
	err = daemon.startFleetService(
		ctx, opts, controller, fixture.state.Store, stateDir, nil, getenv, hosts, nil, nil, nil, nil, logger,
	)
	daemon.abortRelayOnFailure(&err)
	if err == nil {
		t.Fatal("activation with an unverifiable runtime started")
	}
	requireFreeAddress(t, prepared.relay.Relay().Addr().String())

	if daemon.passHosts == nil {
		t.Fatal("the interpreter's pass hosts are not initialized by the relay start")
	}
	b, err := daemon.passHosts.Host("b")
	if err != nil {
		t.Fatalf("pass hosts resolve b: %v", err)
	}
	if _, err := b.Git(ctx, hostexec.GitCall{}); err != nil || bCalls != 1 {
		t.Fatalf("pass hosts b reached the supplied host %d times, want 1: err=%v", bCalls, err)
	}
	own, err := daemon.passHosts.Host(controller)
	if err != nil {
		t.Fatalf("pass hosts resolve the controller: %v", err)
	}
	if _, err := own.Git(ctx, hostexec.GitCall{}); err != nil || ownCalls != 1 {
		t.Fatalf("pass hosts controller reached its wrapped host %d times, want 1: err=%v", ownCalls, err)
	}
	if _, err := daemon.passHosts.Host("nowhere"); !errors.Is(err, hostexec.ErrUnknownHost) {
		t.Fatalf("pass hosts resolve a name no host has: err=%v, want ErrUnknownHost", err)
	}

	ruled := fleetActivationRuled(logger, fleetPorts{}, controller, stateDir, hosts)
	if ruled.Steps.Host != controller {
		t.Fatalf("ruled steps host = %q, want the controller %q", ruled.Steps.Host, controller)
	}
	if want := filepath.Join(stateDir, "step-worktrees"); ruled.Steps.Worktrees != want {
		t.Fatalf("ruled steps worktrees = %q, want %q", ruled.Steps.Worktrees, want)
	}
	stepHost, err := ruled.Steps.Hosts.Host("b")
	if err != nil {
		t.Fatalf("ruled steps hosts resolve b: %v", err)
	}
	if _, err := stepHost.Git(ctx, hostexec.GitCall{}); err != nil || bCalls != 2 {
		t.Fatalf("ruled steps b reached the supplied host %d times in total, want 2: err=%v", bCalls, err)
	}
	if _, err := ruled.Steps.Hosts.Host("nowhere"); !errors.Is(err, hostexec.ErrUnknownHost) {
		t.Fatalf("ruled steps resolve a name no host has: err=%v, want ErrUnknownHost", err)
	}
}
