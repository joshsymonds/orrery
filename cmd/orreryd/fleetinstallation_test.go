package main

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetagent"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory/inventorytest"
	"github.com/joshsymonds/orrery/internal/fleettransport"
)

// Unimplemented effect methods panic on any accidental dispatch.
type installProbe struct {
	clock.Clock
	fleet.InventoryReader
	fleettransport.Authority
	fleettransport.OwnerHandoff
	fleettransport.DestructionVerifier
	enginehost.CapacityObserver
	*inventorytest.Channel
}

func (p *installProbe) Now() time.Time { return p.Observed }

func TestFleetR9_InstallPorts(t *testing.T) {
	home := inventorytest.New(t)
	probe := &installProbe{Channel: home.Worker}
	in := fleetInstallation{
		origins: func(context.Context, string, string) (enginehost.FleetOrigin, error) { panic("bound work") },
		lookup:  home.Lookup, owner: probe,
		source: func(context.Context, fleet.Binding) (fleettransport.Builder, error) { panic("built source") },
		capacity: capacityInputs{
			authority: enginehost.CapacityAuthority{
				Slot: "protected", Class: fleet.Class{Name: "fixed", Launcher: "private"}, Inventory: probe,
			},
			facts: probe, destruction: probe,
			guard: func(context.Context, fleet.CapacityOperation, func() error) error { panic("entered guard") },
		},
	}
	t.Run("zero", func(t *testing.T) { rejectInstall(t, fleetInstallation{}) })
	t.Run("typed-nil", func(t *testing.T) {
		bad := in
		bad.capacity.facts = (*installProbe)(nil)
		rejectInstall(t, bad)
	})
	t.Run("incomplete", func(t *testing.T) {
		bad := in
		bad.capacity.guard = nil
		rejectInstall(t, bad)
		bad = in
		bad.source = nil
		rejectInstall(t, bad)
	})
	t.Run("optional-proof", func(t *testing.T) {
		got, err := bindInstallation(in)
		if err != nil || got == nil || got.owner != probe || got.proof != nil {
			t.Fatalf("ordinary installation: %v", err)
		}
	})
	t.Run("no-effects", func(t *testing.T) {
		cfg := fleettransport.ExecutorConfig{Owner: probe}
		got, err := fleettransport.NewManagedExecutor(cfg, fleet.LocalBinder{}, in.source)
		if err == nil || got != nil {
			t.Fatal("published partial managed executor")
		}
		if probe.Owners != 0 || probe.Reads != 0 {
			t.Fatal("construction contacted worker")
		}
	})
	checkDestination(t, home, probe)
}

func rejectInstall(t *testing.T, in fleetInstallation) {
	t.Helper()
	if got, err := bindInstallation(in); err == nil || err.Error() == "" || got != nil {
		t.Fatal("published incomplete installation")
	}
}

func checkDestination(t *testing.T, home *inventorytest.Home, probe *installProbe) {
	t.Helper()
	d := fleetinstall.Destination{
		Owner: probe,
		Installed: func(context.Context) (fleet.Authority, fleet.ExecutionPins, error) {
			return home.Worker.Binding, home.Installed.Pins, nil
		},
		Authority: fleettransport.DestinationAuthority{
			Clock: probe, Journal: home.Store, Site: probe,
			Lookup: func(context.Context, fleettransport.Key) (fleettransport.Intent, error) { panic("read intent") },
			Sample: func(context.Context) (fleettransport.WorkerIdentity, error) { panic("sampled work") },
		},
	}
	var status fleetagent.Executor = d.Status
	if host, _, owner, err := status(t.Context()); err != nil || host.Name != probe.Binding.Name || !owner.Recovered {
		t.Fatalf("recovered destination: %v", err)
	}
	t.Run("incomplete-destination", func(t *testing.T) {
		bad := d
		bad.Authority.Lookup = nil
		rejectStatus(t, bad.Status)
	})
	t.Run("typed-nil-destination", func(t *testing.T) {
		bad := d
		bad.Owner = (*installProbe)(nil)
		rejectStatus(t, bad.Status)
	})
	t.Run("mismatched", func(t *testing.T) {
		saved := probe.Status
		defer func() { probe.Status = saved }()
		probe.Status.Authority.BootID = "replaced"
		rejectStatus(t, status)
		probe.Status = saved
		probe.Status.Installed.Runner = nil
		rejectStatus(t, status)
	})
	t.Run("unrecovered", func(t *testing.T) {
		probe.Status.Recovered = false
		rejectStatus(t, status)
	})
}

func rejectStatus(t *testing.T, status fleetagent.Executor) {
	t.Helper()
	host, pins, owner, err := status(t.Context())
	if err == nil || !reflect.ValueOf(host).IsZero() || !reflect.ValueOf(pins).IsZero() ||
		!reflect.ValueOf(owner).IsZero() {
		t.Fatal("published partial destination status")
	}
}
