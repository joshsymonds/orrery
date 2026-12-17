package main

import (
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
)

// TestFleetR9_FixedChainPins binds a scoped registered worker whose site carries the chain pins addToolchain approved. The
// live reading reports its tools without chains, as a probe does. Bind keeps an approved chain only where the live pin
// matches its name and digest exactly. An absent or altered digest for an approved chain refuses, and a chain the site
// never approved is not inferred from the live reading.
func TestFleetR9_FixedChainPins(t *testing.T) {
	t.Run("installed approved pin keeps its chain", func(t *testing.T) {
		h := newInstalledHome(t)
		site := h.Installed.Endpoints[1].Tools
		service, policy := h.relayWorkerTools(t, nil, unchainedTools(site), site)
		if err := service.bind(t.Context(), &policy); err != nil {
			t.Fatalf("bind refused the installed approved pin: %v", err)
		}
		got := policy.Route.Endpoint.Tools
		if len(got) != len(site) || got[0].Name != site[0].Name || got[0].SHA256 != site[0].SHA256 ||
			got[0].Chain != site[0].Chain {
			t.Fatalf("bound tools %+v, want the approved pins %+v with their chains", got, site)
		}
	})
	refused := []struct {
		name string
		live func([]fleetinventory.ToolPin) []fleetinventory.ToolPin
	}{
		{name: "absent approved pin", live: func([]fleetinventory.ToolPin) []fleetinventory.ToolPin { return nil }},
		{name: "altered digest", live: func(pins []fleetinventory.ToolPin) []fleetinventory.ToolPin {
			pins[0].SHA256 = policyHash("altered")
			return pins
		}},
	}
	for _, tc := range refused {
		t.Run("refuses "+tc.name, func(t *testing.T) {
			h := newInstalledHome(t)
			site := h.Installed.Endpoints[1].Tools
			service, policy := h.relayWorkerTools(t, nil, tc.live(unchainedTools(site)), site)
			if err := service.bind(t.Context(), &policy); !errors.Is(err, fleet.ErrStaleRuling) {
				t.Fatalf("bind %s: err=%v, want the stale refusal", tc.name, err)
			}
		})
	}
	t.Run("unapproved chain is not inferred from the live reading", func(t *testing.T) {
		h := newInstalledHome(t)
		live := h.Installed.Endpoints[1].Tools
		service, policy := h.relayWorkerTools(t, nil, live, unchainedTools(live))
		if err := service.bind(t.Context(), &policy); err != nil {
			t.Fatalf("bind refused a site with no approved chain: %v", err)
		}
		for _, pin := range policy.Route.Endpoint.Tools {
			if pin.Chain != (fleet.Toolchain{}) {
				t.Fatalf("bound pin %s carries chain %+v, which no approval gave it", pin.Name, pin.Chain)
			}
		}
	})
}

// unchainedTools returns copies of pins with their chains cleared, as a live probe reports them.
func unchainedTools(pins []fleetinventory.ToolPin) []fleetinventory.ToolPin {
	out := make([]fleetinventory.ToolPin, 0, len(pins))
	for _, pin := range pins {
		pin.Chain = fleet.Toolchain{}
		out = append(out, pin)
	}
	return out
}
