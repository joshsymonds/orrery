package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func serviceSpot(t *testing.T) (*spotTest, *bindingProbe, *fleetInstallation) {
	t.Helper()
	s := newSpotTest(t)
	p := &bindingProbe{spotProvider: s.spotProvider}
	service := &fleetInstallation{capacity: s.inputs}
	service.capacity.facts, service.capacity.destruction = p, p
	service.capacity.authority.Inventory = fleetinventory.Reader{
		Getenv: providerInstallation(s).Getenv, Store: store.NewReader(s.path),
		Trust: fleetinventory.Trust{BudgetsUSD: map[string]float64{"gates": 5},
			Bindings: []fleet.Authority{{Name: "route", Worker: true, LaunchedClass: "gates",
				Machine: &fleetv1.FleetMachine{MachineId: "worker", Incarnation: "boot-1"}}}},
	}
	t.Cleanup(func() {
		t.Logf("guarded checks=%d purchases=%d retirements=%d calls=%v", p.checked, s.purchases, s.retired, s.calls)
	})
	return s, p, service
}

func TestFleetR9_GuardedLauncher(t *testing.T) {
	t.Run("covered-effect", func(t *testing.T) {
		s, p, service := serviceSpot(t)
		s.inputs = productionFleetInputs(service)
		*service.capacity.authority.Class.BudgetUSD = 9
		provider, initial := bindProvider(s)
		view := applyBinding(s, initial, fleet.CapacityLaunch)
		if provider.Destruction == nil || *provider.Launcher.Authority.Class.BudgetUSD != 5 ||
			view.Snapshot.Target.ProviderID != "spot-1" || view.Snapshot.Target.LaunchID == "" ||
			view.Snapshot.Target.Machine.GetIncarnation() != "boot-1" || p.checked != 1 ||
			s.purchases != 1 || s.retired != 0 || s.guarded != nil {
			t.Fatal("lost protected ceiling, guard or exact launch identity")
		}
	})
	t.Run("changed-budget", func(t *testing.T) {
		s, p, service := serviceSpot(t)
		s.inputs = productionFleetInputs(service)
		_, initial := bindProvider(s)
		inventory, ok := service.capacity.authority.Inventory.(fleetinventory.Reader)
		if !ok {
			t.Fatal("missing private reader")
		}
		p.change = func(*fleet.CapacityObservation) { inventory.Trust.BudgetsUSD["gates"] = 4 }
		view := applyBinding(s, initial, fleet.CapacityLaunch)
		if view.Fault == "" || !view.Owners.Closed || p.checked != 1 || s.purchases+s.retired != 0 {
			t.Fatal("changed private ceiling accepted")
		}
	})
	t.Run("changed-identity", func(t *testing.T) {
		s, p, service := serviceSpot(t)
		s.inputs = productionFleetInputs(service)
		_, initial := bindProvider(s)
		view := applyBinding(s, initial, fleet.CapacityLaunch)
		p.change = func(obs *fleet.CapacityObservation) { obs.Target.ProviderID = "different" }
		view = applyBinding(s, view, fleet.CapacityRetire)
		if !view.Snapshot.Draining || view.Snapshot.Pending == nil || p.checked != 2 || s.purchases != 1 ||
			s.retired != 0 {
			t.Fatal("changed provider identity accepted")
		}
	})
	t.Run("unresolved-occupancy", func(t *testing.T) {
		s, _, service := serviceSpot(t)
		s.inputs = productionFleetInputs(service)
		if err := s.st.PutFleetHost(t.Context(), store.FleetHost{Class: s.class.Name, Name: "existing",
			State: store.FleetHostLaunching, Listed: s.clock.Now()}); err != nil {
			t.Fatal(err)
		}
		_, view := bindProvider(s)
		if !view.Owners.Closed || len(view.Owners.Occupancy.Unresolved) != 1 ||
			slices.Contains(view.Actions, fleet.CapacityLaunch) || s.purchases+s.retired != 0 {
			t.Fatal("existing holder treated as vacancy")
		}
	})
	t.Run("absent-guard", func(t *testing.T) {
		s, _, service := serviceSpot(t)
		service.capacity.guard = nil
		s.inputs = productionFleetInputs(service)
		provider, view := bindProvider(s)
		if provider.Launcher.CanBind() || provider.Destruction != nil || !view.Owners.Closed ||
			s.h.broker.Status().ListErrs[s.class.Name] != "external provider guard unavailable" || len(s.calls) != 0 {
			t.Fatal("missing guard failed to close and diagnose protected slot")
		}
	})
	t.Run("independent-fixed-route", testServiceFixed)
}

func testServiceFixed(t *testing.T) {
	s, _, service := serviceSpot(t)
	service.capacity.destruction = (*bindingProbe)(nil)
	s.inputs = productionFleetInputs(service)
	dir := filepath.Join(s.config, "orrery")
	writeRoutingFile(t, filepath.Join(dir, "hosts.toml"), classesWiringHosts+`
[[hosts]]
name = "fixed"
address = "fixed.example.test:7443"
`)
	path := filepath.Join(dir, "classes.toml")
	classes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeRoutingFile(t, path, string(classes)+`
[[classes]]
name = "workstations"
address = "{name}.example.test:7443"
hosts = ["fixed"]
reach = ["ultraviolet"]
`)
	provider, view := bindProvider(s)
	status := s.h.broker.Status()
	if provider.Launcher.CanBind() || !view.Owners.Closed || len(s.calls) != 0 ||
		status.ClassesErr != "" || len(status.Classes) != 2 || !slices.Equal(status.Classes[1].Hosts, []string{"fixed"}) ||
		status.ListErrs[s.class.Name] != "exact destruction verifier unavailable" {
		t.Fatal("incomplete service affected fixed route or allowed provider effects")
	}
}
