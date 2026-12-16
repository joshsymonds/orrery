package main

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
)

// TestFleetLiveServicesResolveCurrentSnapshot configures factories from the
// controller-only snapshot that NewProductionController returns, then publishes
// verified Tools through the live handle. Later inventory must see the verified
// route, and a newer snapshot without Tools must withdraw it.
func TestFleetLiveServicesResolveCurrentSnapshot(t *testing.T) {
	ctx := t.Context()
	f := &stagingFixture{installedHome: newInstalledHome(t)}
	f.services.Evaluate = nil
	top := f.services.Work.Topology
	f.services.Work.Topology = func(ctx context.Context, id string) ([]fleetinventory.Path, []PolicyEndpoint, error) {
		paths, sites, err := top(ctx, id)
		for i := range sites {
			sites[i].Local.Tool.ClosureSHA256 = ""
		}
		return paths, sites, err
	}
	p := f.ports(t)
	live := newControllerLive(ControllerServices{InstalledServices: f.services, Tools: map[string]fi.DeploymentPorts{}})
	opened := live.load()
	cfg := enginehost.FleetCutoverConfig{}
	cfg.Controller.Broker.Store = f.Store
	cfg.Controller.Broker.Clock = heldClock{at: f.At}
	stagingCheck(t, opened.Configure(ctx, &cfg))
	binding := f.jobs["original"].Binding
	probe := func() (routes int, code, field string) {
		t.Helper()
		site, err := cfg.Factories.Inventory(
			ctx,
			enginehost.FleetInstallation{
				Store:      f.Store,
				Controller: "control",
				Clock:      cfg.Controller.Broker.Clock,
				Getenv:     f.Getenv,
				StateDir:   f.State,
			},
			enginehost.FleetProvider{},
		)
		stagingCheck(t, err)
		version, readErr := site.Inventory(ctx, binding, f.At)
		stagingCheck(t, readErr)
		if len(version.Findings) > 0 {
			code, field = version.Findings[0].Code, version.Findings[0].Field
		}
		return len(version.Routes), code, field
	}
	t.Run("controller-only-snapshot-has-no-tools", func(t *testing.T) {
		routes, _, field := probe()
		if routes != 0 || field != "toolchain" {
			t.Fatalf("controller-only snapshot authorized tools: routes=%d field=%q", routes, field)
		}
	})
	t.Run("published-verified-tools-reach-later-work", func(t *testing.T) {
		live.publish(ControllerServices{InstalledServices: f.services, Tools: map[string]fi.DeploymentPorts{"lab": p}})
		routes, code, _ := probe()
		if routes != 1 || code != "cold" {
			t.Fatalf("published verified route not visible to later work: routes=%d code=%q", routes, code)
		}
	})
	t.Run("newer-snapshot-without-tools-withdraws-route", func(t *testing.T) {
		live.publish(ControllerServices{InstalledServices: f.services, Tools: map[string]fi.DeploymentPorts{}})
		routes, _, field := probe()
		if routes != 0 || field != "toolchain" {
			t.Fatalf("stale tools authorized after newer snapshot: routes=%d field=%q", routes, field)
		}
	})
}

// TestFleetLiveServicesRefuseWithdrawnSnapshot publishes a newest snapshot whose
// runtime or origin has been withdrawn. Configure must fail closed on it: it
// must neither panic nor fall back to the authority it was configured with.
func TestFleetLiveServicesRefuseWithdrawnSnapshot(t *testing.T) {
	cases := map[string]func(*InstalledServices){
		"runtime-withdrawn": func(s *InstalledServices) { s.Runtime.Release = nil },
		"origin-withdrawn":  func(s *InstalledServices) { s.Work.Origin = nil },
	}
	for name, withdraw := range cases {
		t.Run(name, func(t *testing.T) {
			h := newInstalledHome(t)
			s := h.services
			withdrawn := s
			withdraw(&withdrawn)
			s.current = func() ControllerServices { return ControllerServices{InstalledServices: withdrawn} }
			cfg := enginehost.FleetCutoverConfig{}
			cfg.Controller.Broker.Store = h.Store
			cfg.Controller.Broker.Clock = heldClock{at: h.At}
			if err := s.Configure(t.Context(), &cfg); err == nil {
				t.Fatal("configured from a withdrawn snapshot")
			}
			if cfg.Factories.Provider != nil || cfg.Factories.Transport != nil {
				t.Fatal("withdrawn snapshot left factories bound")
			}
		})
	}
}

// TestFleetLiveGenerationPinsOneSnapshot shows that one production step keeps
// the generation it started with, while a later read sees the newest one.
func TestFleetLiveGenerationPinsOneSnapshot(t *testing.T) {
	live := newControllerLive(ControllerServices{Tools: map[string]fi.DeploymentPorts{"a": {}}})
	opened := live.load()
	service := InstalledServices{current: opened.Current}
	pinned := service.generation()
	live.publish(ControllerServices{Tools: map[string]fi.DeploymentPorts{"b": {}}})
	if _, ok := pinned.tools()["a"]; !ok {
		t.Fatal("pinned step lost its own generation")
	}
	if _, ok := pinned.tools()["b"]; ok {
		t.Fatal("pinned step read a newer generation mid-step")
	}
	if _, ok := service.tools()["b"]; !ok {
		t.Fatal("later read did not see the newest generation")
	}
}
