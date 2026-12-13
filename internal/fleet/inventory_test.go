package fleet

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func privateCandidate() Candidate {
	now := time.Unix(1700000000, 0)
	fresh := Freshness{ObservedAt: now.Add(-time.Minute), ValidUntil: now.Add(time.Minute), Authenticated: true}
	pc := &fleetv1.FleetMachine{MachineId: "pc-id", Incarnation: "boot-1"}
	worker := &fleetv1.FleetMachine{MachineId: "worker-id", Incarnation: "boot-2"}
	route := Route{Class: "studio", Name: "build"}
	chain := Toolchain{Lock: "env.lock", LockSHA256: strings.Repeat("a", 64), Entry: "paper", Cache: CacheAttempt}
	outputs := Outputs{
		Paths:    []string{"out/text", "out/dump"},
		Return:   DeliveryReturn,
		Dump:     DeliveryLocal,
		MaxBytes: 32,
	}
	profile := Profile{
		Argv:      []string{"paper", "test"},
		Tree:      ".",
		Base:      BaseCommit,
		Toolchain: chain,
		Inputs: Inputs{
			Portable: []string{"fixture"},
		},
		Outputs:  outputs,
		Locality: LocalityPortable,
		Routes:   []Route{route},
		Capabilities: Capabilities{
			Platform: "linux",
			Tools:    []string{"paper4"},
			GPU:      "ink",
			ICD:      "ink7",
			Fork:     "r2",
			Heap:     HeapEither,
		},
		Exclusive: Exclusive{Device: true, Resources: []string{"kit"}},
		Minimum: Dimensions{
			CPUCores:  new(1.5),
			RAMBytes:  new(int64(600)),
			GPUCount:  new(int64(1)),
			VRAMBytes: new(int64(400)),
		},
	}
	sample := Observation{
		Host: "worker", Machine: worker, Freshness: fresh, Platform: "linux", Tools: []string{"paper4"},
		Toolchains: []Toolchain{chain}, Resources: []string{"kit"},
		Hardware: Dimensions{CPUCores: new(8.0), RAMBytes: new(int64(2000)), GPUCount: new(int64(2))},
		Devices: []Device{
			{ID: "gpu1", GPU: "ink", ICD: "ink7", Fork: "r2", Freshness: fresh, HeapIDs: []string{"left"}},
			{ID: "gpu2", GPU: "ink", ICD: "ink7", Fork: "r2", Freshness: fresh, HeapIDs: []string{"right"}},
		},
		Heaps: []Heap{
			{ID: "left", Kind: HeapDedicated, TotalBytes: new(int64(800))},
			{ID: "right", Kind: HeapDedicated, TotalBytes: new(int64(500))},
		},
	}
	inventory := Inventory{
		Facts: Facts{
			AsOf:     now,
			Origin:   Observation{Host: "desk", Machine: pc, Freshness: fresh},
			Machines: []Observation{sample},
		},
		Hosts: []Authority{
			{Name: "desk", Machine: pc, OriginPC: true},
			{
				Name:      "worker",
				Machine:   worker,
				Worker:    true,
				DeviceIDs: []string{"gpu1", "gpu2"},
				Resources: []string{"kit"},
			},
		},
		Classes: []Class{{Name: "studio", Hosts: []string{"worker"}, Reach: []string{"desk"}}},
		Routes:  []Reach{{Route: route, Origin: pc, Destination: worker}},
		Known: Catalog{
			Platforms: []string{"linux"},
			Tools:     []string{"paper4"},
			GPUs:      []string{"ink"},
			ICDs:      []string{"ink7"},
			Forks:     []string{"r2"},
			Entries:   []string{"paper"},
		},
		OutputCap: outputs,
	}
	return Candidate{Profile: profile, Inventory: inventory, Origin: pc, Destination: worker, Route: route,
		DeviceIDs: []string{"gpu1"}, Inputs: []string{"fixture"},
		Outputs: []Artifact{{Path: "out/text", Regular: true, Bytes: 24, Delivery: DeliveryReturn}},
	}
}

func eligible(t *testing.T, candidate Candidate) Check {
	t.Helper()
	check := Constraints{}.Check(candidate)
	if !check.Satisfied || len(check.Findings) != 0 {
		t.Fatalf("control failed: %+v", check.Findings)
	}
	return check
}

func denied(t *testing.T, candidate Candidate, label, code, field string) Check {
	t.Helper()
	check := Constraints{}.Check(candidate)
	index := slices.IndexFunc(
		check.Findings,
		func(item Diagnostic) bool { return item.Code == code && item.Field == field },
	)
	if check.Satisfied || index < 0 || strings.Contains(fmt.Sprint(check.Findings), "SECRET") {
		t.Fatalf("%s: want redacted %s/%s denial, got %+v", label, code, field, check.Findings)
	}
	got := check.Findings[index]
	t.Logf("%s denied: %s %s: %s", label, got.Code, got.Field, got.Summary)
	return check
}

func TestFleetR1_Authority(t *testing.T) {
	t.Parallel()
	eligible(t, privateCandidate())
	changed := &fleetv1.FleetMachine{MachineId: "worker-id", Incarnation: "SECRET"}
	for _, trial := range []struct {
		label, code, field string
		alter              func(*Candidate)
	}{
		{"missing class", "class", "routes.class", func(c *Candidate) { c.Inventory.Classes = nil }},
		{"forged authority", "unreachable", "routes.name", func(c *Candidate) {
			c.Route.Name = "SECRET"
			c.Profile.Routes = []Route{c.Route}
		}},
		{"unreachable despite endpoint", "unreachable", "routes.name", func(c *Candidate) { c.Inventory.Classes[0].Reach = []string{"worker"} }},
		{"wrong membership", "membership", "routes.class", func(c *Candidate) { c.Inventory.Classes[0].Hosts = []string{"desk"} }},
		{"controller", "worker", "destination", func(c *Candidate) { c.Inventory.Hosts[1].Controller = true }},
		{"forged originating PC", "origin", "origin", func(c *Candidate) { c.Inventory.Hosts[0].OriginPC = false }},
		{"alias", "identity", "origin", func(c *Candidate) { c.Inventory.Facts.Origin.Host = "SECRET" }},
		{"unverified origin", "unauthenticated", "origin", func(c *Candidate) { c.Inventory.Facts.Origin.Freshness.Authenticated = false }},
		{"stale origin", "stale", "origin", func(c *Candidate) { c.Inventory.Facts.Origin.Freshness.ValidUntil = c.Inventory.Facts.AsOf }},
		{"changed-identity", "identity", "destination", func(c *Candidate) { c.Inventory.Facts.Machines[0].Machine = changed }},
		{"substituted route", "unreachable", "routes.name", func(c *Candidate) { c.Inventory.Routes[0].Destination = changed }},
		{"absent", "observation", "destination", func(c *Candidate) { c.Inventory.Facts.Machines = nil }},
		{"stale worker", "stale", "destination", func(c *Candidate) { c.Inventory.Facts.Machines[0].Freshness.ValidUntil = c.Inventory.Facts.AsOf }},
		{"changed device", "observation", "devices", func(c *Candidate) { c.Inventory.Facts.Machines[0].Devices[0].ID = "SECRET" }},
		{"discovered device", "identity", "devices", func(c *Candidate) { c.Inventory.Hosts[1].DeviceIDs = nil }},
		{"future device", "stale", "devices", func(c *Candidate) {
			c.Inventory.Facts.Machines[0].Devices[0].Freshness.ObservedAt = c.Inventory.Facts.AsOf.Add(time.Second)
		}},
		{"unknown capability", "unknown", "capabilities.gpu", func(c *Candidate) { c.Inventory.Known.GPUs = nil }},
		{"platform", "platform", "capabilities.platform", func(c *Candidate) { c.Inventory.Facts.Machines[0].Platform = "other" }},
		{"missing tool", "tool", "capabilities.tools", func(c *Candidate) { c.Inventory.Facts.Machines[0].Tools = nil }},
		{"toolchain", "toolchain", "toolchain", func(c *Candidate) { c.Inventory.Facts.Machines[0].Toolchains[0].LockSHA256 = "SECRET" }},
		{"different GPU", "gpu", "capabilities.gpu", func(c *Candidate) { c.Inventory.Facts.Machines[0].Devices[0].GPU = "other" }},
		{"missing ICD", "icd", "capabilities.icd", func(c *Candidate) { c.Inventory.Facts.Machines[0].Devices[0].ICD = "" }},
		{"missing fork", "fork", "capabilities.fork", func(c *Candidate) { c.Inventory.Facts.Machines[0].Devices[0].Fork = "" }},
	} {
		candidate := privateCandidate()
		trial.alter(&candidate)
		denied(t, candidate, trial.label, trial.code, trial.field)
	}
	checkLaunched(t)
	checkLocalPool(t)
	checkRestrictions(t)
}

func checkLaunched(t *testing.T) {
	t.Helper()
	candidate := privateCandidate()
	inv := &candidate.Inventory
	inv.Classes[0] = Class{
		Name:      "studio",
		Reach:     []string{"desk"},
		Launcher:  "desk",
		Most:      new(1),
		SpotOnly:  true,
		BudgetUSD: new(10.0),
	}
	inv.Hosts[1].LaunchedClass = "studio"
	inv.Facts.Providers = []Provider{
		{
			Class:           "studio",
			Launcher:        "desk",
			Freshness:       inv.Facts.Origin.Freshness,
			BudgetRemaining: new(3.0),
			Instances: []Instance{
				{ID: "worker", Machine: candidate.Destination, Spot: true, Billable: new(time.Minute)},
			},
		},
	}
	eligible(t, candidate)
	provider := &inv.Facts.Providers[0]
	if provider.Instances[0].HourlyUSD != nil || *provider.Instances[0].Billable != time.Minute {
		t.Fatal("check invented pricing or changed billing")
	}
	t.Logf(
		"existing spot at cap: billable elapsed=%s unknown price=%t",
		*provider.Instances[0].Billable,
		provider.Instances[0].HourlyUSD == nil,
	)
	provider.Instances = append(provider.Instances, Instance{ID: "new", Pending: true})
	denied(t, candidate, "forged cap with pending", "cap", "provider.most")
	provider.Instances[1] = Instance{ID: "unknown", Uncertain: true}
	denied(t, candidate, "uncertain occupancy", "cap", "provider.most")
	provider.Instances = provider.Instances[:1]
	provider.ListFailed = true
	denied(t, candidate, "failed list", "list", "provider")
	provider.ListFailed = false
	provider.Launcher = "SECRET"
	denied(t, candidate, "other launcher", "launcher", "provider")
	provider.Launcher = "desk"
	provider.Instances[0].Spot = false
	denied(t, candidate, "on-demand", "instance", "provider")
	provider.Instances[0].Spot = true
	provider.BudgetRemaining = new(11.0)
	denied(t, candidate, "forged budget", "budget", "provider.budget")
	provider.BudgetRemaining = nil
	denied(t, candidate, "unknown price is not budget", "budget", "provider.budget")
}

func checkLocalPool(t *testing.T) {
	t.Helper()
	candidate := privateCandidate()
	candidate.Profile.Locality = LocalityOrigin
	denied(t, candidate, "locality", "locality", "locality")
	candidate.Profile.Inputs.SiteBound = []string{"private"}
	denied(t, candidate, "local-only input", "site", "inputs.site_bound")
	candidate.Origin = candidate.Destination
	inv := &candidate.Inventory
	inv.Hosts[1].OriginPC = true
	inv.Facts.Origin = inv.Facts.Machines[0]
	inv.Classes[0].Reach = []string{"worker"}
	inv.Routes[0].Origin = candidate.Origin
	candidate.Inputs = []string{"private"}
	denied(t, candidate, "site-bound output", "return", "outputs.return")
	candidate.Profile.Outputs.Return, candidate.Outputs[0].Delivery = DeliveryLocal, DeliveryLocal
	inv.Hosts[1].Resources = nil
	denied(t, candidate, "discovery without membership", "membership", "exclusive.resources")
	inv.Pools = []Pool{{Name: "lab", Host: "worker", Members: []string{"kit", "other"}, Cap: 1}}
	inv.Facts.Leases = []*fleetv1.FleetRecord{{Body: &fleetv1.FleetRecord_Lease{Lease: &fleetv1.FleetLease{
		Machine: candidate.Destination, Resources: []string{"other"},
	}}}}
	denied(t, candidate, "unattributed pool lease", "cap", "pools.cap")
	inv.Facts.PoolHolds = []PoolHold{{Host: "worker", Member: "other", OtherProject: true}}
	eligible(t, candidate)
	inv.Facts.Leases = nil
	inv.Facts.PoolHolds[0].OtherProject = false
	denied(t, candidate, "machine pool cap", "cap", "pools.cap")
	inv.Facts.PoolHolds[0] = PoolHold{Host: "worker", Member: "kit", OtherProject: true}
	denied(t, candidate, "pool conflict", "busy", "pools.members")
	inv.Pools[0].Host = "desk"
	denied(t, candidate, "wrong pool host", "membership", "pools.host")
}
