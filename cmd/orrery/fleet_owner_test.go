package main

import (
	"context"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory/inventorytest"
	"github.com/joshsymonds/orrery/internal/fleettransport"
)

type nodeInstallation struct {
	clock.Clock
	fleettransport.Authority
	*inventorytest.Channel
}

func (p nodeInstallation) Now() time.Time { return p.Observed }

type controllerLink struct {
	host    fleet.Authority
	offline bool
}

func (l *controllerLink) Peer() (fleet.Authority, bool) { return l.host, !l.offline }
func (l *controllerLink) Exchange(context.Context) (fleettransport.EvidenceStream, error) {
	panic("heartbeat requested work")
}

func TestFleetR9_NodeOwner(t *testing.T) {
	home := inventorytest.New(t)
	probe := nodeInstallation{Channel: home.Worker}
	name, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	probe.Binding.Name = name
	host := probe.Binding.Snapshot()
	pins := home.Installed.Pins
	link := &controllerLink{host: home.Origin.Binding.Snapshot()}
	link.host.Controller = true
	cfg := nodeConfig{installation: &fleetinstall.WorkerInstallation{
		Root: t.TempDir(), Probe: probe, Controller: link,
		Installed: func(context.Context) (fleet.Authority, fleet.ExecutionPins, error) { return host, pins, nil },
		Authority: fleettransport.DestinationAuthority{Clock: probe, Site: probe,
			Sample: func(context.Context) (fleettransport.WorkerIdentity, error) {
				return fleettransport.WorkerIdentity{
					Helper: pins.Helper,
					Runner: pins.Runner,
					Observation: fleet.Observation{
						Host:      host.Name,
						Machine:   host.Machine,
						BootID:    host.BootID,
						Mapping:   host.Mapping,
						Freshness: probe.Status.Peer.Freshness,
					},
				}, nil
			}},
	}}
	if err = os.Chmod(cfg.installation.Root, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Run("controller-excluded", func(t *testing.T) {
		local := cfg
		local.sessionSocket = "/private/sessions.sock"
		local.controller = host.Name
		if local.nodeOwner(t.Context(), name, slog.Default()) != nil {
			t.Fatal("controller started owner")
		}
		host.LaunchedClass = "agentless"
		if cfg.nodeOwner(t.Context(), name, slog.Default()) != nil {
			t.Fatal("agentless started node owner")
		}
		host.LaunchedClass = ""
	})
	t.Run("withdrawal", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		cfg.seams.now = probe.Now
		cfg.seams.build = "installed"
		cfg.seams.clock = probe
		reports, reportErr := nodeReports(ctx, cfg, nil, nil, t.TempDir(), slog.Default())
		if reportErr != nil {
			t.Fatal(reportErr)
		}
		read := reports.Executor
		if read == nil {
			t.Fatal("missing recovered service")
		}
		_, _, status, err := read(ctx)
		if err != nil || !status.Recovered {
			t.Fatal("fixed owner unavailable", err)
		}
		link.offline = true
		if _, _, status, err = read(ctx); err == nil || status.Recovered {
			t.Fatal("missing controller authority advertised")
		}
		link.offline = false
		probe.Revoked = true
		if _, _, status, err = read(ctx); err == nil || status.Recovered {
			t.Fatal("revoked binding advertised")
		}
		probe.Revoked = false
		cancel()
		if _, _, status, err = read(t.Context()); err == nil || status.Recovered {
			t.Fatal("stopped service advertised")
		}
	})
}
