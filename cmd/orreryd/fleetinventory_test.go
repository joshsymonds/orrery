package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleetinventory/inventorytest"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestFleetR9_ServicePolicy(t *testing.T) {
	h := inventorytest.New(t)
	ctx := t.Context()
	h.Installed.Endpoints[1].Node = true
	keeper := fleetctl.New(fleetctl.Config{Store: h.Store, Now: h.Now})
	in := enginehost.FleetInstallation{
		Controller: "control",
		StateDir:   h.State,
		Getenv:     h.Getenv,
		Store:      h.Store,
		Clock:      heldClock{at: h.At},
	}
	site, err := serviceInventory(keeper, h.Lookup)(ctx, in, enginehost.FleetProvider{})
	if err != nil {
		t.Fatal(err)
	}
	check := func(label string, want bool) fleet.InventoryVersion {
		t.Helper()
		got, readErr := site.Inventory(ctx, h.Binding, h.At)
		if readErr != nil || (len(got.Routes) == 1) != want || !want && len(got.Findings) == 0 {
			t.Fatalf("%s: %v %v", label, readErr, got.Findings)
		}
		t.Logf("%s: eligible=%t findings=%v", label, want, got.Findings)
		return got
	}
	report := func(features *fleetv1.FleetFeatures) {
		t.Helper()
		beat := &fleetv1.Heartbeat{Protocol: fleetctl.ProtocolVersion, FleetFeatures: features}
		if _, reportErr := keeper.Report(
			ctx,
			"lab",
			&fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Heartbeat{Heartbeat: beat}},
		); reportErr != nil {
			t.Fatal(reportErr)
		}
	}
	check("missing advertisement", false)
	report(fleet.ReadOnly{}.Advertise())
	check("read-only node incompatible", false)
	if h.Worker.Owners != 0 || h.Worker.Reads != 0 {
		t.Fatal("old node contacted")
	}
	report(fleet.Active{}.Advertise())
	h.Worker.Status.Recovered = false
	check("heartbeat without recovered owner", false)
	h.Worker.Status.Recovered = true
	h.Worker.Status.Installed.Capabilities = nil
	check("revoked capability", false)
	h.Worker.Status.Installed = h.Installed.Pins
	h.Worker.Status.Peer.Freshness.ValidUntil = h.At
	check("stale authenticated owner", false)
	h.Worker.Status.Peer.Freshness.ValidUntil = h.At.Add(time.Minute)
	if err = h.Store.AddHold(ctx, store.HoldRow{Host: "desk", Member: "part1", Since: h.At}); err != nil {
		t.Fatal(err)
	}
	version := check("later installed owner", true)
	inv := version.Inventory
	if len(inv.Facts.PoolHolds) != 1 || len(inv.Recorded) != 1 || inv.Recorded[0].Name != "lab" ||
		inv.Policy.GetVersion() != "policy" {
		t.Fatalf("service facts: %+v", inv)
	}
	h.Binding.RequestID = "two"
	if _, err = site.Inventory(ctx, h.Binding, h.At); err == nil {
		t.Fatal("prior project silently reused")
	}
	h.Installed.Request.RequestId = "two"
	h.Installed.Request.Provenance = &fleetv1.FleetProvenance{Project: "later"}
	h.Installed.Request.Keys = []*fleetv1.FleetWorkKey{{Repository: "later", WorkId: "new"}}
	if _, err = site.Inventory(ctx, h.Binding, h.At); err == nil {
		t.Fatal("mismatched project binding accepted")
	}
	h.Binding.Keys = h.Installed.Request.Keys
	check("later-project independent eligibility on same daemon", true)
	for name, want := range h.Files {
		data, readErr := os.ReadFile(filepath.Join(h.Config, name))
		if readErr != nil || string(data) != want {
			t.Fatalf("service settings modified: %s %v", name, readErr)
		}
	}
	t.Log(
		"service config and local policy read without settings writes; real keeper receipt, store and pool hold joined",
	)
}
