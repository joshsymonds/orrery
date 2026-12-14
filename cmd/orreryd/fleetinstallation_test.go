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
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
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

type fixedProbe struct {
	*inventorytest.Channel
	fleetinstall.Exports
	fleettransport.Busy
	acquired string
}

func (p *fixedProbe) Acquire(_ context.Context, _ *wire.Fence, id string) error {
	if id == "" {
		return fleet.ErrCapacityUnavailable
	}
	p.acquired = id
	return nil
}

func TestFleetR9_DerivationPorts(t *testing.T) {
	home := inventorytest.New(t)
	probe := &fixedProbe{Channel: home.Worker}
	verify := func(context.Context, string) (fleetinstall.Runtime, error) { panic("verified during construction") }
	identity := fleetinstall.ServiceIdentity{
		Principal: "worker",
		Protocol:  fleetinstall.FixedOwner,
		Revision:  "installed",
	}
	fixed := workServices{
		origins: func(context.Context, string, string) (enginehost.FleetOrigin, error) { panic("read origin") },
		lookup:  home.Lookup,
		source:  func(context.Context, fleet.Binding) (fleettransport.Builder, error) { panic("built source") },
		resolve: func(context.Context, *wire.Fence) (fleetinstall.RouteBinding, error) {
			ep := home.Installed.Endpoints[1]
			ep.Node = true
			ep.Channel = probe
			return fleetinstall.RouteBinding{
				Endpoint: ep, Expected: identity, Pins: home.Installed.Pins,
				Authenticate: func() (fleetinstall.ServiceIdentity, bool) { return identity, true },
			}, nil
		},
	}
	work := func(runtime fleetinstall.VerifyRuntime, exports fleetinstall.Exports) (workServices, error) {
		if runtime == nil || exports != probe {
			return workServices{}, fleet.ErrCapacityUnavailable
		}
		return fixed, nil
	}
	t.Run("incomplete", func(t *testing.T) {
		got, err := deriveInstallation(work, verify, probe, capacityInputs{}, home.Now)
		if err == nil || got != nil {
			t.Fatal("silently downgraded incomplete spot installation")
		}
	})
	t.Run("fixed-without-spot", func(t *testing.T) {
		spot := capacityInputs{
			unavailable: "provider identity unavailable",
			authority: enginehost.CapacityAuthority{
				Slot: "protected", Class: fleet.Class{Name: "spot", Launcher: "private"},
			},
			guard: func(context.Context, fleet.CapacityOperation, func() error) error { panic("entered guard") },
		}
		got, err := deriveInstallation(work, verify, probe, spot, home.Now)
		if err != nil || got == nil || got.capacity.unavailable != spot.unavailable ||
			got.capacity.authority.Slot != "protected" || got.capacity.guard != nil || probe.Owners != 0 {
			t.Fatalf("closed spot lost protection or fixed services: %v", err)
		}
		inst, err := got.lookup(t.Context(), home.Installed.Request.RequestId)
		busy, ok := got.owner.(fleettransport.Busy)
		if err != nil || !ok {
			t.Fatalf("ordinary route unavailable: %v", err)
		}
		fence := &wire.Fence{Machine: inst.Endpoints[1].Host.Machine}
		err = busy.Acquire(t.Context(), fence, "fixed")
		if err != nil || probe.acquired != "fixed" || probe.Owners != 1 {
			t.Fatalf("fixed custody unavailable: %v", err)
		}
	})
}
