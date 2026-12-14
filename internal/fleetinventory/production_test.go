package fleetinventory_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleetinventory/inventorytest"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestFleetR9_PrivateInventory(t *testing.T) {
	h := inventorytest.New(t)
	ctx := t.Context()
	p := fleetinventory.Production{
		Now:        h.Now,
		Controller: "control",
		Getenv:     h.Getenv,
		Store:      store.NewReader(filepath.Join(h.State, "orrery.db")),
		Resolve:    h.Lookup,
		Facts: func(context.Context, string) (fleet.Facts, map[string]float64, error) {
			return fleet.Facts{
				PoolHolds: []fleet.PoolHold{{Host: "desk", Member: "part1"}},
				Providers: []fleet.Provider{{Class: "extra", Uncertain: true}},
			}, nil, nil
		},
	}
	s, err := p.Read(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	inv := s.Inventory
	if len(s.Routes) != 1 || len(inv.Pools) != 1 || inv.Pools[0].Cap != 1 || len(inv.Facts.PoolHolds) != 1 ||
		!inv.Facts.Providers[0].Uncertain ||
		inv.StoreUnavailable {
		t.Fatalf("incomplete private snapshot: %+v", s.InventoryVersion)
	}
	var candidate fleet.Candidate
	for _, candidate = range s.Routes {
		if _, _, err = p.Ready(ctx, candidate); err != nil {
			t.Fatal(err)
		}
	}
	t.Log(
		"read-only service topology, machine pool, current provider and hold facts; authenticated agentless SSH owner ready without heartbeat",
	)
	for _, tc := range []struct {
		name   string
		change func(*inventorytest.Home)
	}{
		{"unauthorized-connection", func(h *inventorytest.Home) { h.Worker.Revoked = true }},
		{"controller", func(h *inventorytest.Home) { h.Installed.Endpoints[1].Host.Name = "control" }},
		{"changed-boot", func(h *inventorytest.Home) { h.Worker.Binding.BootID = "restarted" }},
		{"changed-incarnation", func(h *inventorytest.Home) { h.Worker.Binding.Machine.Incarnation = "new" }},
		{"changed-device", func(h *inventorytest.Home) { h.Worker.Binding.DeviceIDs = []string{"new"} }},
		{"changed-mapping", func(h *inventorytest.Home) { h.Worker.Binding.Mapping = "new" }},
		{"missing-private-route", func(h *inventorytest.Home) { h.Installed.Paths = nil }},
		{"unauthorized-ssh-target", func(h *inventorytest.Home) { h.Installed.Endpoints[1].SSHHost = "unrelated.invalid" }},
		{"missing-transport", func(h *inventorytest.Home) { h.Installed.Endpoints[1].SSHHost = "" }},
		{"revoked-policy", func(h *inventorytest.Home) { h.Installed.Pins.Policy = nil }},
		{"changed-output-cap", func(h *inventorytest.Home) { h.Installed.Endpoints[1].Policy.Outputs.MaxBytes++ }},
		{"changed-toolchain", func(h *inventorytest.Home) { h.Installed.Endpoints[1].Policy.Tool.Entry = "other" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := inventorytest.New(t)
			tc.change(other)
			private := p
			private.Resolve = other.Lookup
			fresh, readErr := private.Read(t.Context(), "one")
			if readErr == nil {
				for _, c := range fresh.Routes {
					if _, _, readyErr := private.Ready(t.Context(), c); readyErr == nil {
						t.Fatal("unauthorized route accepted")
					}
				}
			}
			if other.Worker.Owners != 0 || other.Worker.Reads != 0 {
				t.Fatal("contact before private authorization")
			}
		})
	}
	for name, text := range h.Files {
		data, readErr := os.ReadFile(filepath.Join(h.Config, name))
		if readErr != nil || string(data) != text {
			t.Fatalf("service file changed: %s: %v", name, readErr)
		}
	}
	changed := strings.ReplaceAll(h.Files["hosts.toml"], "lab.invalid", "different.invalid")
	if err = os.WriteFile(filepath.Join(h.Config, "hosts.toml"), []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	fresh, err := p.Read(ctx, "one")
	if err != nil || len(fresh.Routes) != 0 || len(fresh.Findings) == 0 {
		t.Fatalf("changed address trusted: %v %v", fresh.Findings, err)
	}
	if _, _, err = p.Ready(ctx, candidate); err == nil || h.Worker.Owners != 1 {
		t.Fatal("old selector reached replacement")
	}
	t.Log("changed private address revoked the old route before contact; no service settings writes")
}
