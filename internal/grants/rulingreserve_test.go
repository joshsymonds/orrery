package grants

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/store"
)

func requireFinding(t *testing.T, findings []fleet.Diagnostic, code, field string) {
	t.Helper()
	if !slices.ContainsFunc(
		findings,
		func(item fleet.Diagnostic) bool { return item.Code == code && item.Field == field },
	) {
		t.Fatalf("want %s %s got %v", code, field, findings)
	}
}

func TestFleetR2_HardTotals(t *testing.T) {
	for _, free := range []*int64{new(int64(0)), nil} {
		name := "unknown"
		if free != nil {
			name = "zero"
		}
		t.Run(name+" free", func(t *testing.T) {
			rig := newRulingRig(t)
			sample := &rig.inventory.Inventory.Facts.Machines[0]
			sample.Free.RAMBytes = free
			stream := rig.queue(t, rig.request("job", 60))
			page := rig.board(t)
			choice := choose(t, page, "job", testHost)
			sample.Hardware.RAMBytes = new(int64(59))
			low := rig.stale(t, page, choice)
			requireFinding(t, low, "insufficient", "minimum.ram_bytes")
			sample.Hardware.RAMBytes = nil
			missing := rig.stale(t, page, choice)
			requireFinding(t, missing, "missing", "minimum.ram_bytes")
			if len(storedGrants(t, rig.db)) > 0 || len(stream.events) > 0 {
				t.Fatal("partial grant")
			}
			sample.Hardware.RAMBytes = new(int64(100))
			effects := rig.apply(t, page, choice)
			grant := stream.next(t).Grant
			sample.Hardware.RAMBytes = nil
			if err := grant.Fleet.BeforeStart(
				t.Context(),
			); !errors.Is(err, fleet.ErrStaleRuling) ||
				rig.starts.Load() != 0 {
				t.Fatal("unchecked start", err)
			}
			t.Logf(
				"free=%s hard=%d advisory estimate=%d totals sufficient=%d admitted=%d insufficient=59 refused=%v missing total probe=%v; missing again before use starts=%d",
				name,
				*page.Waiting[0].Minimum.RAMBytes,
				*page.Waiting[0].Estimate.RAMBytes,
				*page.Waiting[0].Eligible[0].Usable.RAMBytes,
				len(effects.Uses),
				low,
				missing,
				rig.starts.Load(),
			)
		})
	}
	t.Run("active and same batch", checkPackedTotals)
	t.Run("host member and device leases", checkConflicts)
	t.Run("device domains", checkDeviceTotals)
}

func checkPackedTotals(t *testing.T) {
	rig := newRulingRig(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := start(ctx, rig.broker, rig.request("one", 60))
	first.next(t)
	rig.queue(t, rig.request("two", 50))
	page := rig.board(t)
	one, two := choose(t, page, "one", testHost), choose(t, page, "two", testHost)
	failed := rig.stale(t, page, one, two)
	requireFinding(t, failed, "insufficient", "minimum.ram_bytes")
	if len(storedGrants(t, rig.db)) != 0 {
		t.Fatal("partial batch")
	}
	rig.apply(t, page, one)
	grant := first.next(t).Grant
	active := rig.board(t)
	requireFinding(t, active.Waiting[0].Findings, "insufficient", "minimum.ram_bytes")
	if err := grant.Fleet.BeforeStart(ctx); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := first.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	released := rig.board(t)
	choose(t, released, "two", testHost)
	state, err := rig.db.RestoreFleet(t.Context())
	if err != nil || len(state.Grants) != 0 || len(state.Claims) != 1 || len(state.Finishes) != 1 ||
		len(state.Reoffers) != 0 ||
		state.Queue[0].State != store.FleetFinished {
		t.Fatal(state, err)
	}
	if err = grant.Fleet.BeforeStart(t.Context()); !errors.Is(err, fleet.ErrStaleRuling) {
		t.Fatal(err)
	}
	t.Logf(
		"same-batch 60+50 >100 rollback=%v active reservations=%d other placement blocked; released=%d fenced claims=%d ambiguous reoffers=%d",
		failed,
		len(active.Leases),
		len(state.Finishes),
		len(state.Claims),
		len(state.Reoffers),
	)
}

func checkConflicts(t *testing.T) {
	for _, resource := range []string{"host", "member", "device"} {
		t.Run(resource, func(t *testing.T) {
			rig := newRulingRig(t)
			req := rig.request("first", 5)
			other := rig.request("second", 5)
			route := rig.inventory.Routes[testHost]
			switch resource {
			case "host":
				route.Profile.Exclusive.Host = true
			case "device":
				route.DeviceIDs = []string{"a"}
				sample := &rig.inventory.Inventory.Facts.Machines[0]
				sample.Devices = []fleet.Device{{ID: "a", Freshness: sample.Freshness}}
			case "member":
				req = seatRequest(rig, "first")
				other = seatRequest(rig, "second")
			}
			rig.inventory.Routes[testHost] = route
			rig.queue(t, req)
			rig.queue(t, other)
			page := rig.board(t)
			first := choose(t, page, "first", testHost)
			second := choose(t, page, "second", testHost)
			findings := rig.stale(t, page, first, second)
			rig.apply(t, page, first)
			active := rig.board(t)
			if len(active.Leases) != 1 || len(active.Waiting) != 1 ||
				!slices.ContainsFunc(
					active.Waiting[0].Findings,
					func(item fleet.Diagnostic) bool { return item.Code == "busy" },
				) {
				t.Fatal(active)
			}
			t.Logf(
				"%s lease collision same-batch=%v active=%v reservations=%d",
				resource,
				findings,
				active.Waiting[0].Findings,
				len(active.Leases),
			)
		})
	}
}

func checkDeviceTotals(t *testing.T) {
	rig := newRulingRig(t)
	sample := &rig.inventory.Inventory.Facts.Machines[0]
	route := rig.inventory.Routes[testHost]
	route.DeviceIDs = []string{"a", "b"}
	rig.inventory.Routes[testHost] = route
	sample.Devices = []fleet.Device{
		{ID: "a", HeapIDs: []string{"x"}, Freshness: sample.Freshness},
		{ID: "b", HeapIDs: []string{"y"}, Freshness: sample.Freshness},
	}
	sample.Heaps = []fleet.Heap{
		{ID: "x", Kind: fleet.HeapDedicated, TotalBytes: new(int64(80))},
		{ID: "y", Kind: fleet.HeapDedicated, TotalBytes: new(int64(20))},
	}
	req := rig.request("gpu", 60)
	req.Fleet.Binding.Minimum.VRAMBytes = new(int64(40))
	req.Fleet.Binding.Minimum.GPUCount = new(int64(2))
	rig.queue(t, req)
	weak := rig.board(t)
	requireFinding(t, weak.Waiting[0].Findings, "insufficient", "minimum.vram_bytes")
	sample.Heaps[1].TotalBytes = new(int64(40))
	dedicated := rig.board(t)
	choose(t, dedicated, "gpu", testHost)
	sample.Heaps[0].Kind = fleet.HeapShared
	sample.Heaps[1].Kind = fleet.HeapShared
	separate := rig.board(t)
	requireFinding(t, separate.Waiting[0].Findings, "shared", "minimum.ram_bytes")
	sample.Devices[1].HeapIDs = []string{"x"}
	shared := rig.board(t)
	action := choose(t, shared, "gpu", testHost)
	sample.Hardware.RAMBytes = new(int64(99))
	failed := rig.stale(t, shared, action)
	requireFinding(t, failed, "shared", "minimum.ram_bytes")
	sample.Hardware.RAMBytes = new(int64(100))
	effects := rig.apply(t, shared, action)
	state, err := rig.db.RestoreFleet(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	charge := state.Decisions[0].Allocations[effects.Uses[0].Attempt.LeaseID]
	if charge.RAM != 100 || len(charge.Heaps) != 1 || charge.Devices != 2 {
		t.Fatal(charge)
	}
	t.Logf(
		"per-device VRAM need=40 each: 80+20 refused=%v 80+40 dedicated eligible; shared RAM 60+40+40 distinct refused=%v same domain total=99 refused=%v total=100 admitted charge=%+v",
		weak.Waiting[0].Findings,
		separate.Waiting[0].Findings,
		failed,
		charge,
	)
}
