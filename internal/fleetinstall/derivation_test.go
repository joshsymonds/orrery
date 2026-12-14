package fleetinstall

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/fleetinventory/inventorytest"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

type localProbe struct {
	clock.Clock
	fleettransport.Authority
	ControllerLink
	Measurement
}

type routeProbe struct {
	*inventorytest.Channel
	fleettransport.Busy
}

func TestFleetR9_DerivationPorts(t *testing.T) {
	home := inventorytest.New(t)
	probe := &localProbe{}
	local := LocalServices{
		Root: home.State, Clock: probe, Site: probe, Controller: probe, Probe: home.Worker, Measure: probe,
	}
	identity := ServiceIdentity{Principal: "worker", Process: "service", Revision: "deployment"}
	binding := RouteBinding{
		Endpoint: home.Installed.Endpoints[1], Expected: identity, Pins: home.Installed.Pins,
		Authenticate: func() (ServiceIdentity, bool) { return identity, true },
	}
	binding.Endpoint.Channel = &routeProbe{Channel: home.Worker}
	fence := &wire.Fence{Machine: home.Worker.Binding.Machine}
	var reads int
	routes, err := NewRoutes(func(context.Context, *wire.Fence) (RouteBinding, error) {
		reads++
		return binding, nil
	}, home.Now)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("no-effects", func(t *testing.T) {
		worker, buildErr := local.Worker()
		if buildErr != nil || !worker.configured() || reads != 0 || home.Worker.Owners != 0 {
			t.Fatalf("passive assembly: %v, reads %d", buildErr, reads)
		}
	})
	t.Run("incomplete", func(t *testing.T) {
		bad := local
		bad.Site = nil
		if _, err := bad.Worker(); err == nil {
			t.Fatal("accepted missing local policy")
		}
		if got, err := NewRoutes(nil, home.Now); err == nil || got != nil {
			t.Fatal("accepted missing resolver")
		}
		if err := new(Routes).Acquire(t.Context(), fence, "marker"); err == nil {
			t.Fatal("zero routes acquired custody")
		}
	})
	t.Run("typed-nil", func(t *testing.T) {
		bad := local
		bad.Measure = (*localProbe)(nil)
		if _, err := bad.Worker(); err == nil {
			t.Fatal("accepted typed nil measurement")
		}
	})
	if ep, err := routes.Current(t.Context(), fence); err != nil || ep.Channel != binding.Endpoint.Channel {
		t.Fatalf("healthy route unavailable: %v", err)
	}
	t.Run("fixed-protocol", func(t *testing.T) {
		original := binding
		defer func() { binding = original; identity = original.Expected }()
		binding.Endpoint.Node = true
		if _, e := routes.Current(t.Context(), fence); e == nil {
			t.Fatal("SSH identity substituted for fixed service")
		}
		identity = ServiceIdentity{Principal: "device", Protocol: FixedOwner, Revision: "deployment"}
		binding.Expected = identity
		if _, e := routes.Current(t.Context(), fence); e != nil {
			t.Fatal(e)
		}
		binding.Endpoint.Node = false
		if _, e := routes.Current(t.Context(), fence); e == nil {
			t.Fatal("fixed protocol substituted for SSH authentication")
		}
	})
	t.Run("mixed-provenance", func(t *testing.T) {
		identity.Revision = "rotated"
		defer func() { identity = binding.Expected }()
		if ep, err := routes.Current(t.Context(), fence); err == nil || ep.Channel != nil {
			t.Fatal("reused stale service")
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		before := reads
		if _, err := routes.Current(ctx, fence); err == nil || reads != before {
			t.Fatal("cancelled attempt reached resolver")
		}
	})
	t.Run("unrecovered", func(t *testing.T) {
		home.Worker.Status.Recovered = false
		if err := routes.Release(t.Context(), fence, "marker"); err == nil {
			t.Fatal("released through unrecovered owner")
		}
	})
}
