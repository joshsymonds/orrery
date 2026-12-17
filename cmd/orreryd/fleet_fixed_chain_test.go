package main

import (
	"errors"
	"slices"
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

// TestFleetR9_ApprovedChainSet binds a scoped registered worker whose site approved more than one distinct chain for one
// measured tool. Each distinct approved chain reaches the bound tool, and no chain the site never approved is added. An
// approved pin with a blank name or an empty digest refuses, since it cannot identify the measured tool.
func TestFleetR9_ApprovedChainSet(t *testing.T) {
	t.Run("two distinct approved chains both reach the tool", func(t *testing.T) {
		h := newInstalledHome(t)
		site := slices.Clone(h.Installed.Endpoints[1].Tools)
		first := site[0]
		second := first
		second.Chain.Lock = "second.lock"
		second.Chain.LockSHA256 = policyHash("second")
		site = append(site, second)
		service, policy := h.relayWorkerTools(t, nil, unchainedTools(h.Installed.Endpoints[1].Tools), site)
		if err := service.bind(t.Context(), &policy); err != nil {
			t.Fatalf("bind refused two distinct approved chains: %v", err)
		}
		got := chainsOf(policy.Route.Endpoint.Tools, first.Name, first.SHA256)
		if want := []fleet.Toolchain{first.Chain, second.Chain}; !sameChains(got, want) {
			t.Fatalf("bound chains for %s = %+v, want exactly %+v", first.Name, got, want)
		}
	})
	t.Run("a repeated approved chain reaches the tool once", func(t *testing.T) {
		h := newInstalledHome(t)
		site := slices.Clone(h.Installed.Endpoints[1].Tools)
		first := site[0]
		site = append(site, first)
		service, policy := h.relayWorkerTools(t, nil, unchainedTools(h.Installed.Endpoints[1].Tools), site)
		if err := service.bind(t.Context(), &policy); err != nil {
			t.Fatalf("bind refused a repeated approved chain: %v", err)
		}
		got := chainsOf(policy.Route.Endpoint.Tools, first.Name, first.SHA256)
		if want := []fleet.Toolchain{first.Chain}; !sameChains(got, want) {
			t.Fatalf("bound chains for %s = %+v, want exactly %+v", first.Name, got, want)
		}
	})
	malformed := []struct {
		name string
		edit func(*fleetinventory.ToolPin)
	}{
		{name: "blank name", edit: func(pin *fleetinventory.ToolPin) { pin.Name = "" }},
		{name: "empty SHA", edit: func(pin *fleetinventory.ToolPin) { pin.SHA256 = "" }},
	}
	for _, tc := range malformed {
		t.Run("refuses approved pin with "+tc.name, func(t *testing.T) {
			h := newInstalledHome(t)
			site := slices.Clone(h.Installed.Endpoints[1].Tools)
			tc.edit(&site[0])
			service, policy := h.relayWorkerTools(t, nil, unchainedTools(site), site)
			if err := service.bind(t.Context(), &policy); !errors.Is(err, fleet.ErrStaleRuling) {
				t.Fatalf("bind %s: err=%v, want the stale refusal", tc.name, err)
			}
		})
	}
}

// chainsOf returns the chain of every bound pin with the given name and digest, in order.
func chainsOf(pins []fleetinventory.ToolPin, name, digest string) []fleet.Toolchain {
	var out []fleet.Toolchain
	for _, pin := range pins {
		if pin.Name == name && pin.SHA256 == digest {
			out = append(out, pin.Chain)
		}
	}
	return out
}

// sameChains reports whether got and want hold the same chains, each once.
func sameChains(got, want []fleet.Toolchain) bool {
	if len(got) != len(want) {
		return false
	}
	for _, chain := range want {
		n := 0
		for _, g := range got {
			if g == chain {
				n++
			}
		}
		if n != 1 {
			return false
		}
	}
	return true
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
