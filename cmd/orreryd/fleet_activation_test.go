package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestFleetR9_Activation(t *testing.T) {
	t.Run("refuses missing inputs before construction", testActivationRefusals)
	t.Run("regular setup publishes once", testActivationRegular)
}

func testActivationRefusals(t *testing.T) {
	ctx := t.Context()
	h := productionFixture(t)
	valid := h.state
	cases := []struct {
		name   string
		daemon bool
		state  func(*ControllerState)
		ruled  func(*enginehost.RuledControllerConfig)
		broker bool
	}{
		{name: "nil daemon", daemon: false},
		{name: "nil store", daemon: true, state: func(s *ControllerState) { s.Store = nil }},
		{name: "nil clock", daemon: true, state: func(s *ControllerState) { s.Clock = nil }},
		{name: "relative state dir", daemon: true, state: func(s *ControllerState) { s.StateDir = "relative" }},
		{name: "nil getenv", daemon: true, state: func(s *ControllerState) { s.Getenv = nil }},
		{name: "nil host resolver", daemon: true, state: func(s *ControllerState) { s.Hosts = nil }},
		{name: "nil relay", daemon: true, state: func(s *ControllerState) { s.Relay = nil }},
		{name: "foreign broker store", daemon: true, ruled: func(r *enginehost.RuledControllerConfig) {
			r.Broker.Store = new(store.Store)
		}},
		{name: "foreign broker clock", daemon: true, ruled: func(r *enginehost.RuledControllerConfig) {
			r.Broker.Clock = valid.Clock
		}},
		{name: "legacy broker already published", daemon: true, broker: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			state := valid
			if c.state != nil {
				c.state(&state)
			}
			ruled := enginehost.RuledControllerConfig{}
			if c.ruled != nil {
				c.ruled(&ruled)
			}
			var daemon *sessionHost
			if c.daemon {
				daemon = newSessionHost(slog.New(slog.DiscardHandler))
			}
			if daemon != nil && c.broker {
				daemon.broker = new(grants.Broker)
			}
			opened := false
			open := func(call context.Context, s ControllerState, conn ProductionConnections) (ControllerServices, error) {
				opened = true
				return NewProductionController(call, s, conn)
			}
			out, err := activateFleet(ctx, daemon, open, state, h.connections, ruled)
			if err == nil || out != nil || opened {
				t.Fatalf("accepted %s: err=%v opened=%v", c.name, err, opened)
			}
			if daemon != nil && (daemon.fixedController != nil || daemon.fixedPeers != nil) {
				t.Fatalf("published fleet ports after refusing %s", c.name)
			}
		})
	}
}

func testActivationRegular(t *testing.T) {
	ctx := t.Context()
	h := productionFixture(t)
	stagingCheck(t, os.Mkdir(filepath.Join(h.State, "fleet"), 0700))
	open := func(call context.Context, s ControllerState, conn ProductionConnections) (ControllerServices, error) {
		return productionController(call, s, conn, h.executable)
	}
	daemon := newSessionHost(slog.New(slog.DiscardHandler))
	c, err := activateFleet(ctx, daemon, open, h.state, h.connections, enginehost.RuledControllerConfig{})
	stagingCheck(t, err)
	defer c.Close()
	if daemon.broker == nil || daemon.fixedController != c || daemon.shellPools() != c.Shell ||
		daemon.pools != c.Managed || daemon.steps != c.Steps || daemon.fleetWarden != c.Fleet ||
		!enginehost.FleetRuled(daemon.pools) || len(daemon.fixedPeers) != 1 {
		t.Fatal("daemon published inconsistent fleet ports")
	}
	if _, err := activateFleet(ctx, daemon, open, h.state, h.connections, enginehost.RuledControllerConfig{}); err == nil {
		t.Fatal("second activation accepted after the broker was published")
	}
	t.Logf("activated fleet ports once with %d fixed peer(s); second activation refused", len(daemon.fixedPeers))
}
