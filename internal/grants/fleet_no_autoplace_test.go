package grants

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// placementRig presents the placement cases' readings and instance to the
// released ruling queue. The private inventory, not candidate order or a
// project runner, supplies reach and the exact live incarnation.
func placementRig(t *testing.T, hosts []HostView, machines []MachineSize) *rulingRig {
	t.Helper()
	rig := newRulingRig(t)
	inv := &rig.inventory.Inventory
	base := inv.Facts.Origin
	profile := rig.inventory.Routes[testHost].Profile
	origin := &fleetv1.FleetMachine{MachineId: hosts[0].Host, Incarnation: "boot"}
	inv.Hosts, inv.Routes, inv.Classes, inv.Facts.Machines = nil, nil, nil, nil
	rig.inventory.Routes = make(map[string]fleet.Candidate)
	ledgers := newAdmission(hosts, machines, nil, nil)
	add := func(name, class, boot string, launched bool) {
		machine := &fleetv1.FleetMachine{MachineId: name, Incarnation: boot}
		authority := fleet.Authority{Name: name, Machine: machine, Worker: true, OriginPC: name == origin.MachineId}
		group := fleet.Class{Name: class, Hosts: []string{name}, Reach: []string{origin.MachineId}}
		if launched {
			authority.LaunchedClass = class
			group.Hosts, group.Launcher, group.SpotOnly = nil, origin.MachineId, true
			group.Most, group.BudgetUSD = new(1), new(1.0)
			inv.Facts.Providers = append(inv.Facts.Providers, fleet.Provider{
				Class: class, Launcher: group.Launcher, Freshness: base.Freshness, BudgetRemaining: new(1.0),
				Instances: []fleet.Instance{{ID: name, Machine: machine, Spot: true}},
			})
		}
		inv.Classes = append(inv.Classes, group)
		inv.Hosts = append(inv.Hosts, authority)
		sample := base
		sample.Host, sample.Machine = name, machine
		sample.Hardware, sample.Free = fleet.Dimensions{}, fleet.Dimensions{}
		if total, ok := ledgers.of(name).total(); ok && total.cores != 0 {
			sample.Hardware = fleet.Dimensions{
				CPUCores: &total.cores,
				RAMBytes: &total.mem,
				GPUCount: new(int64(total.gpu)),
			}
		}
		if free, ok := ledgers.of(name).free(); ok && sample.Hardware.CPUCores != nil {
			sample.Free = fleet.Dimensions{CPUCores: &free.cores, RAMBytes: &free.mem, GPUCount: new(int64(free.gpu))}
		}
		inv.Facts.Machines = append(inv.Facts.Machines, sample)
		route := fleet.Route{Name: "ssh-runner", Class: class}
		inv.Routes = append(inv.Routes, fleet.Reach{Origin: origin, Destination: machine, Route: route})
		profile.Routes = []fleet.Route{route}
		rig.inventory.Routes[name] = fleet.Candidate{
			Origin:      origin,
			Destination: machine,
			Route:       route,
			Profile:     profile,
		}
	}
	add(origin.MachineId, "origin", "boot", false)
	for _, host := range hosts[1:] {
		add(host.Host, "fixed", "boot", false)
	}
	for _, machine := range machines {
		add(machine.Machine, machine.Machine, "i-1", true)
	}
	inv.Facts.Origin = inv.Facts.Machines[0]
	return rig
}

func placementRequest(rig *rulingRig, id string, expected Expectation) Request {
	req := rig.request(id, expected.PeakBytes)
	req.Kind = KindCapture
	req.Routes = []Route{
		{Runner: "ssh-runner", Classes: []string{"origin", "fixed", "gnomon"}, Argv: []string{"private-run"}},
	}
	if expected.Measured {
		req.Fleet.Binding.Minimum.CPUCores = new(expected.Cores())
	}
	return req
}

func selectedGrant(t *testing.T, rig *rulingRig, c *call, id, machine string) *Grant {
	t.Helper()
	page := rig.board(t)
	action := choose(t, page, id, machine)
	result := rig.apply(t, page, action)
	grant := c.next(t).Grant
	if grant == nil || grant.Fleet == nil || grant.Placed.Machine != machine || len(result.Uses) != 1 ||
		grant.ID != result.Uses[0].Attempt.GrantID || grant.Fleet.Use.DecisionID != result.DecisionID ||
		!samePlace(grant.Fleet.Use.Placement, *action.Placement) {
		t.Fatalf("Warden chose %+v, grant=%+v effects=%+v", action, grant, result)
	}
	return grant
}

func TestFleetR9_NoAutoPlacement(t *testing.T) {
	for _, tc := range []struct {
		name    string
		free    *float64
		unsized bool
	}{
		{"idle", new(8.0), false}, {"tie", new(6.0), false}, {"unknown", nil, false},
		{"low-free", new(0.25), false}, {"unsized", new(8.0), true},
	} {
		t.Run(tc.name+" waits", func(t *testing.T) {
			rig := newRulingRig(t)
			facts := &rig.inventory.Inventory.Facts
			for i := range facts.Machines {
				facts.Machines[i].Free = fleet.Dimensions{CPUCores: tc.free}
			}
			facts.Origin = facts.Machines[0]
			req := rig.request(tc.name, 0)
			req.Kind = KindCapture
			if !tc.unsized {
				req.Fleet.Binding.Minimum.CPUCores = new(4.0)
			}
			c := rig.queue(t, req)
			rig.clock.advance(time.Minute)
			page := rig.board(t)
			if len(page.Waiting) != 1 || len(page.Waiting[0].Eligible) != 2 || len(page.Leases) != 0 ||
				len(c.events) != 0 || rig.starts.Load() != 0 {
				t.Fatalf("expected two offers and no grant: %+v", page)
			}
			for _, offer := range page.Waiting[0].Eligible {
				free := offer.Free.CPUCores
				if (free == nil) != (tc.free == nil) || (free != nil && *free != *tc.free) {
					t.Fatalf("changed free CPU evidence on %s: %+v", offer.Placement.RouteID, offer.Free)
				}
			}
		})
	}
	t.Run("decline idle and select less-free", func(t *testing.T) {
		rig := newRulingRig(t)
		facts := &rig.inventory.Inventory.Facts
		facts.Machines[0].Free = fleet.Dimensions{CPUCores: new(8.0), RAMBytes: new(int64(100))}
		facts.Machines[1].Free = fleet.Dimensions{CPUCores: new(1.0), RAMBytes: new(int64(100))}
		facts.Origin = facts.Machines[0]
		declined := rig.queue(t, rig.request("idle", 0))
		placed := rig.queue(t, rig.request("pack", 0))
		page := rig.board(t)
		idle := choose(t, page, "idle", testHost)
		rig.apply(
			t,
			page,
			fleet.Action{Kind: fleet.Decline, Target: idle.Target, Reason: "not needed", Remedy: "withdraw"},
		)
		if err := declined.finish(t); !errors.Is(err, ErrRefused) || len(rig.board(t).Leases) != 0 {
			t.Fatalf("decline: %v", err)
		}
		grant := selectedGrant(t, rig, placed, "pack", "other")
		if err := grant.Fleet.BeforeStart(t.Context()); err != nil || rig.starts.Load() != 1 {
			t.Fatalf("less-free start: %v", err)
		}
	})
	t.Run("stale reach before reservation and before start", func(t *testing.T) {
		rig := newRulingRig(t)
		c := rig.queue(t, rig.request("moving", 1))
		page := rig.board(t)
		action := choose(t, page, "moving", "other")
		inv := &rig.inventory.Inventory
		reach := inv.Routes
		inv.Routes = reach[:1]
		rig.stale(t, page, action)
		if len(rig.board(t).Leases) != 0 || len(c.events) != 0 {
			t.Fatal("stale placement fell back to origin")
		}
		inv.Routes = reach
		grant := selectedGrant(t, rig, c, "moving", "other")
		inv.Routes = reach[:1]
		if err := grant.Fleet.BeforeStart(
			t.Context(),
		); !errors.Is(err, fleet.ErrStaleRuling) ||
			rig.starts.Load() != 0 {
			t.Fatalf("lost reach before use: %v", err)
		}
	})
	t.Run("legacy planner never selects even with waiver or without sampler", checkLegacyPlacement)
	t.Run("restored owner is not a new placement", checkRoutedReclaim)
}

func checkLegacyPlacement(t *testing.T) {
	request := placeRequest("routed", placeCores(1), requestingCandidate(), fixedCandidate())
	request.Admitted = true
	for _, kind := range []Kind{KindCapture, ""} {
		request.Kind = kind
		decision := Plan(placePool(), []Waiting{request}, placeHosts(8, 32, 0), nil, nil, nil)
		if len(decision.Grants) != 0 ||
			!slices.Equal(decision.Waits, []Wait{{Request: request.ID, Reason: WaitPlacement}}) {
			t.Fatalf("kind=%q legacy decision=%+v", kind, decision)
		}
	}
	b, _ := newBroker(t)
	req := placeRun(awakePool(t, "fleet", 1, "member"), testHost, "legacy", "work", Route{Runner: "run"})
	c := fitQueue(t.Context(), t, b, endSignals(b), req)
	wait := soleBoardWait(t, b)
	if err := b.Admit([]AdmitRuling{{Request: wait.Request}}); !errors.Is(err, fleet.ErrRulingsUnavailable) {
		t.Fatalf("legacy Admit: %v", err)
	}
	if len(c.events) != 0 || len(b.GrantedRuns()) != 0 {
		t.Fatal("unsampled broker granted a route")
	}
}

func checkRoutedReclaim(t *testing.T) {
	db := openStore(t)
	before := brokerOn(t, db, nil)
	grant, owner := grantTo(t, before, awakePool(t, "fleet", 1, "seat"), "p", livePID)
	closeWithBlockedCalls(t, before, owner)
	clock := newWardenClock()
	b := NewBroker(Config{Host: testHost, Store: db, Environ: commandEnv(), Now: clock.Now, AfterFunc: clock.AfterFunc,
		Alive:       func(int, int64) bool { return true },
		WatchClient: func(int, int64) (<-chan struct{}, func()) { return nil, func() {} }})
	t.Cleanup(b.Close)
	if err := b.Restore(t.Context()); err != nil {
		t.Fatal(err)
	}
	req := Request{Project: "p", ClientPID: livePID, GrantID: grant.ID, Routes: []Route{{Runner: "run"}}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reattached := start(ctx, b, req)
	if kept := reattached.next(
		t,
	).Grant; kept == nil || kept.ID != grant.ID ||
		!slices.Equal(kept.Members, grant.Members) {
		t.Fatalf("lost restored ownership: %+v", kept)
	}
	if err := b.Hold(t.Context(), testHost, "seat"); err != nil {
		t.Fatal(err)
	}
	assertStop(t, reattached.next(t), grant.Members[0])
	endGrant(t, cancel, reattached)
	ends := endSignals(b)
	again := fitQueue(t.Context(), t, b, ends, req)
	if err := b.Free(t.Context(), testHost, "seat"); err != nil {
		t.Fatal(err)
	}
	awaitQuiet(b, ends)
	if rows, err := db.Grants(t.Context()); err != nil || len(rows) != 0 || len(again.events) != 0 ||
		soleWaiter(t, b).Reason != WaitPlacement {
		t.Fatalf("free replayed a routed grant: %+v %v", rows, err)
	}
}

// TestFleetR9_RemoteOnlyPlacement checks a remote-only request in the ruled queue. The requesting host is never offered,
// the work is withheld until a remote offer is chosen, a choice of the requesting host is refused, and a request whose
// routes reach no remote machine waits with no grant.
func TestFleetR9_RemoteOnlyPlacement(t *testing.T) {
	hosts := []HostView{
		{Host: testHost, Read: true, State: placeState(32, 0)},
		{Host: placeFixed, Read: true, State: placeState(8, 0)},
	}
	t.Run("remote offer is granted after a choice", func(t *testing.T) {
		rig := placementRig(t, hosts, nil)
		req := placementRequest(rig, "check", placeCores(1))
		req.RemoteOnly = true
		c := rig.queue(t, req)
		page := rig.board(t)
		if len(page.Waiting) != 1 || len(c.events) != 0 || rig.starts.Load() != 0 {
			t.Fatalf("expected withheld work before a choice: %+v", page)
		}
		offered := false
		for _, offer := range page.Waiting[0].Eligible {
			if offer.Placement.Destination.GetMachineId() == testHost {
				t.Fatalf("requesting host offered to a remote-only request: %+v", offer)
			}
			offered = offered || offer.Placement.Destination.GetMachineId() == placeFixed
		}
		if !offered {
			t.Fatalf("no remote offer on %s: %+v", placeFixed, page.Waiting[0].Eligible)
		}
		local := fleet.Placement{
			RouteID:     testHost,
			Destination: &fleetv1.FleetMachine{MachineId: testHost, Incarnation: "boot"},
		}
		_, err := rig.broker.Apply(t.Context(), fleet.Batch{
			Snapshot: page.Snapshot,
			Actions: []fleet.Action{{
				Kind: fleet.Admit, Target: &page.Waiting[0].Version, Placement: &local, Reason: "pack here",
			}},
		})
		if err == nil || len(c.events) != 0 || rig.starts.Load() != 0 {
			t.Fatalf("local choice on the requesting host was not refused: err=%v events=%d", err, len(c.events))
		}
		selectedGrant(t, rig, c, "check", placeFixed)
	})

	t.Run("no remote machine waits", func(t *testing.T) {
		rig := placementRig(t, hosts[:1], nil)
		req := placementRequest(rig, "check", placeCores(1))
		req.RemoteOnly = true
		c := rig.queue(t, req)
		page := rig.board(t)
		if len(page.Waiting) != 1 || len(page.Waiting[0].Eligible) != 0 ||
			len(c.events) != 0 || rig.starts.Load() != 0 {
			t.Fatalf("expected no grant without a remote machine: %+v", page)
		}
	})
}

// TestRemoteFromDistinguishesManagedAuthority checks which remote candidates a remote-only request may use. A managed
// request launches through its route's private adapter, named by runner alone, so its remote candidate needs no public
// address. A legacy runner route needs the candidate's address and its machine environment with a launch prefix. The
// origin is never remote.
func TestRemoteFromDistinguishesManagedAuthority(t *testing.T) {
	managed := Request{Fleet: &Occurrence{}}
	legacy := Request{}
	adapter := Route{Runner: "owner"}
	prefixed := Route{Runner: "chosen", Argv: []string{"/exact/adapter"}, MachineEnv: "FLEET_DEST"}
	bare := Candidate{Machine: "worker"}
	addressed := Candidate{Machine: "worker", Address: "worker.example"}
	cases := []struct {
		name  string
		c     Candidate
		req   Request
		route Route
		want  bool
	}{
		{"managed adapter without an address", bare, managed, adapter, true},
		{"managed origin", Candidate{Machine: "origin"}, managed, adapter, false},
		{"managed route with a launch prefix", bare, managed, prefixed, false},
		{"managed route without a runner", bare, managed, Route{}, false},
		{"legacy prefixed route with an address", addressed, legacy, prefixed, true},
		{"legacy route without an address", bare, legacy, prefixed, false},
		{"legacy adapter route without a prefix", addressed, legacy, adapter, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.c.remoteFrom("origin", tc.req, tc.route); got != tc.want {
				t.Fatalf("remoteFrom = %t, want %t", got, tc.want)
			}
		})
	}
}
