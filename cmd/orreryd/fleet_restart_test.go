package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

type pinnedProcess struct {
	grants.HostProcesses
	holder string
	live   bool
}

func (p *pinnedProcess) HolderAlive(_ context.Context, holder string) (bool, error) {
	if !p.live || p.holder != holder {
		return false, os.ErrNotExist
	}
	return true, nil
}

func TestFleetR9_DaemonRestart(t *testing.T) {
	ctx := t.Context()
	h := productionFixture(t)
	stagingCheck(t, os.Mkdir(filepath.Join(h.State, "fleet"), 0700))
	peer := &pinnedProcess{holder: "legacy-run"}
	open := func() *sessionHost {
		t.Helper()
		services, err := productionController(ctx, h.state, h.connections, h.executable)
		services = awaitControllerSettled(t, services)
		stagingCheck(t, err)
		cfg := enginehost.FleetCutoverConfig{StateDir: h.State, Getenv: h.Getenv}
		cfg.Controller.Broker = grants.Config{
			Store: h.Store,
			Host:  h.state.Controller,
			Clock: h.state.Clock,
			Hosts: map[string]grants.HostProcesses{"desk": peer},
		}
		stagingCheck(t, services.Configure(ctx, &cfg))
		daemon := newSessionHost(slog.New(slog.DiscardHandler))
		daemon.controllerHosts = h.state.Hosts
		c, err := daemon.OpenFleetRuntime(ctx, cfg, services.Fixed["lab"].Peer)
		stagingCheck(t, err)
		if shellConfig(daemon).Pools != c.Shell || daemon.pools != c.Managed || daemon.commandRuns != c.Commands ||
			daemon.live != c.Live ||
			daemon.checks != c.Checks ||
			daemon.steps != c.Steps ||
			daemon.warden != c.Watchdog ||
			daemon.fleetWarden != c.Fleet ||
			!enginehost.FleetRuled(daemon.pools) {
			c.Close()
			t.Fatal("daemon published inconsistent fleet ports")
		}
		return daemon
	}
	first := open()
	err := shellConfig(first).Pools.Hold(ctx, "", "part1")
	first.fixedController.Close()
	stagingCheck(t, err)
	row := store.GrantRow{
		ID:         "existing",
		Project:    "original",
		Holder:     peer.holder,
		Host:       "desk",
		Granted:    h.At,
		Kind:       string(grants.KindNodeCheck),
		ClientHost: "control",
		Command:    []string{"old-runner"},
		Pools:      `[{"name":"kit","host":"desk","cap":1,"members":["part2"]}]`,
		Members:    []store.GrantMember{{Pool: "kit", Host: "desk", Member: "part2"}},
	}
	stagingCheck(t, h.Store.AddGrant(ctx, row))
	second := open()
	defer second.fixedController.Close()
	status := shellConfig(second).Pools.Status()
	if len(status.Holds) != 1 || status.Holds[0].Member != "part1" || status.Holds[0].Host != h.state.Controller ||
		!status.Holds[0].Since.Equal(h.At) {
		t.Fatalf("lost operator hold %+v", status.Holds)
	}
	stagingCheck(t, shellConfig(second).Pools.Free(ctx, "", "part1"))
	if len(second.pools.Status().Holds) != 0 {
		t.Fatal("owner free failed to reach managed broker")
	}
	t.Logf(
		"restored operator hold %s on %s, free visible to managed work",
		status.Holds[0].Member,
		status.Holds[0].Host,
	)
	req := grants.Request{
		GrantID: row.ID,
		Holder:  row.Holder,
		Host:    row.Host,
		Project: row.Project,
		Kind:    grants.KindNodeCheck,
	}
	err = second.pools.Acquire(ctx, req, func(grants.Event) error { return errors.New("unexpected delivery") })
	if !errors.Is(err, grants.ErrNoGrant) {
		t.Fatal("uncertain owner accepted", err)
	}
	rows, err := h.Store.Grants(ctx)
	stagingCheck(t, err)
	if len(rows) != 1 || rows[0].ID != row.ID || len(rows[0].Members) != 1 || rows[0].Members[0].Member != "part2" {
		t.Fatal("uncertain occupancy lost")
	}
	peer.live = true
	life, finish := context.WithCancel(ctx)
	defer finish()
	var delivered string
	err = second.pools.Acquire(life, req, func(event grants.Event) error {
		if event.Grant == nil || event.Grant.Fleet == nil || !event.Grant.Fleet.Reattached ||
			event.Grant.Fleet.Use.Attempt.AttemptID != "" ||
			!errors.Is(event.Grant.Fleet.BeforeStart(ctx), fleet.ErrRulingsUnavailable) {
			return errors.New("legacy reattachment changed ownership")
		}
		delivered = event.Grant.ID
		finish()
		return nil
	})
	if !errors.Is(err, context.Canceled) || delivered != row.ID {
		t.Fatal("legacy holder could not finish", err)
	}
	left, err := h.Store.Grants(ctx)
	stagingCheck(t, err)
	if len(left) != 0 {
		t.Fatal("legacy occupancy retained after confirmed finish")
	}
	t.Logf(
		"uncertain holder kept %d grant, reattached pinned holder=%s grant=%s remaining=%d",
		len(rows),
		row.Holder,
		delivered,
		len(left),
	)
	t.Run("origin", testOriginChannel)
}

type confinedProbe struct {
	publicationHost
	dir string
}

func (p confinedProbe) Command(ctx context.Context, call hostexec.CommandCall) ([]byte, error) {
	if call.Dir != p.dir {
		return nil, os.ErrPermission
	}
	return p.publicationHost.Command(ctx, call)
}

// shellConfig returns the ServeConfig the daemon's public Acquire endpoint is served with, with the pools that
// selection gives it.
func shellConfig(h *sessionHost) enginehost.ServeConfig {
	var cfg enginehost.ServeConfig
	h.setShellPools(&cfg)
	return cfg
}

func testOriginChannel(t *testing.T) {
	h := productionFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	who := new(publicationWho)
	relay, err := hostrelay.Listen(ctx, hostrelay.Config{
		WhoIs: who, Secret: "synthetic", Address: "127.0.0.1:0",
		Hosts: []hosts.Host{{Name: "desk", Address: "127.0.0.2:7443"}}, Handler: http.NotFoundHandler(),
	})
	stagingCheck(t, err)
	who.address = relay.Addr().String()
	ended := make(chan error, 1)
	go func() { ended <- relay.Serve(ctx) }()
	defer func() { cancel(); stagingCheck(t, <-ended) }()
	h.state.Relay = relay
	h.state.Hosts = hostexec.Map{"desk": confinedProbe{publicationHost{h.originHost, h.Home}, h.State}}
	channel, err := h.state.originChannel(ctx, "desk")
	stagingCheck(t, err)
	bound, err := originPort(h.state)(ctx, "desk")
	stagingCheck(t, err)
	if _, ok := bound.Peer(); !ok {
		t.Fatal("port bound an unpinned origin")
	}
	if unbound, err := originPort(h.state)(ctx, h.state.Controller); err == nil || unbound != nil {
		t.Fatal("port bound a channel for the controller itself")
	}
	authority, ok := channel.Peer()
	if !ok || authority.Worker || !authority.OriginPC || authority.Machine.Incarnation != "worker" {
		t.Fatal("unverified origin identity")
	}
	if _, err = channel.Owner(ctx); err == nil {
		t.Fatal("origin acquired worker role")
	}
	call, ok := fleetinventory.FixedProbe("inventory")
	if !ok {
		t.Fatal("inventory probe missing")
	}
	_, err = channel.Command(ctx, call)
	stagingCheck(t, err)
	who.address = ""
	if _, err = channel.Command(ctx, call); err == nil {
		t.Fatal("changed peer permitted")
	}
	t.Logf("origin=%s worker=%v changed peer refused", authority.Name, authority.Worker)
}
