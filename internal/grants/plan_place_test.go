package grants

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
)

// requestingCandidate is the requesting host a as a place: it is reached without a runner.
func requestingCandidate() Candidate {
	return Candidate{Machine: "a"}
}

// fixedCandidate is the fixed host vermissian as a place, reached through its runner.
func fixedCandidate() Candidate {
	return Candidate{Machine: "vermissian", Runner: "vermissian"}
}

// gnomonCandidate is the instance i-1 of the class gnomon's machine as a place.
func gnomonCandidate() Candidate {
	return Candidate{Machine: "gnomon", Class: "gnomon", Instance: "i-1"}
}

// placePool is pool x of host a, with three admitted members x1 to x3 that no grant holds.
func placePool() []PoolView {
	return []PoolView{hostPool("a", "x", 5, admittedMembers("x", 3)...)}
}

// placeHosts are the requesting host a and the fixed host vermissian, each read with 64 GiB available and no CPU busy:
// a with aCPUs CPUs, and vermissian with vCPUs CPUs of which vBusy are busy.
func placeHosts(aCPUs, vCPUs int, vBusy float64) []HostView {
	return []HostView{
		{Host: "a", Read: true, State: HostState{
			PressureRead: true, MemTotal: 64 * gib, MemAvailable: 64 * gib, CPUs: aCPUs,
		}},
		{Host: "vermissian", Read: true, State: HostState{
			PressureRead: true, MemTotal: 64 * gib, MemAvailable: 64 * gib, CPUs: vCPUs, BusyCPUs: vBusy,
		}},
	}
}

// placeGnomon is the instance gnomon's machine, sized with 16 CPUs and 64 GiB of memory, and with no reading.
func placeGnomon() []MachineSize {
	return []MachineSize{{Machine: "gnomon", CPUs: 16, MemBytes: 64 * gib}}
}

// placeRequest is a capture from project p, expected to cost expected, for member x of pool x on host a, that may run
// on the candidates given.
func placeRequest(id string, expected Expectation, candidates ...Candidate) Waiting {
	request := kindRequest(id, "p", KindCapture, expected, poolNeed("a", "x"))
	request.Candidates = candidates
	return request
}

// The old winners and their reversals must both be possible on the same facts.
func checkPlacementChoices(t *testing.T, hosts []HostView, cores int64, choices ...Candidate) {
	t.Helper()
	machines := placeGnomon()
	expected := gateRun("", gib, cores)
	request := placeRequest("r1", expected, requestingCandidate(), fixedCandidate(), gnomonCandidate())
	runAdmitCases(t, []admitCase{{
		name: "no automatic grant", pools: placePool(), hosts: hosts, machines: machines, waiting: []Waiting{request},
		want: Decision{Waits: []Wait{{Request: request.ID, Reason: WaitPlacement}}},
	}})
	for _, choice := range choices {
		t.Run("Warden selects "+choice.Machine, func(t *testing.T) {
			rig := placementRig(t, hosts, machines)
			c := rig.queue(t, placementRequest(rig, request.ID, expected))
			grant := selectedGrant(t, rig, c, request.ID, choice.Machine)
			if choice.Instance != "" && grant.Fleet.Use.Placement.Destination.Incarnation != choice.Instance {
				t.Fatal(grant.Fleet.Use.Placement)
			}
		})
	}
}

func TestPlanPlaceMostFreeCoresWins(t *testing.T) {
	t.Run("fixed has 28 free", func(t *testing.T) {
		checkPlacementChoices(t, placeHosts(8, 32, 4), 4, fixedCandidate(), requestingCandidate())
	})
	t.Run("origin has 64 free", func(t *testing.T) {
		checkPlacementChoices(t, placeHosts(64, 32, 4), 4, requestingCandidate(), gnomonCandidate())
	})
	t.Run("instance has 16 free", func(t *testing.T) {
		checkPlacementChoices(t, placeHosts(8, 32, 30), 4, gnomonCandidate(), fixedCandidate())
	})
}

func TestPlanPlaceTiesGoToTheFirstCandidate(t *testing.T) {
	t.Run("three way tie", func(t *testing.T) {
		checkPlacementChoices(t, placeHosts(16, 16, 0), 4, requestingCandidate(), fixedCandidate(), gnomonCandidate())
	})
	t.Run("tie past undersized origin", func(t *testing.T) {
		checkPlacementChoices(t, placeHosts(4, 16, 0), 8, fixedCandidate(), gnomonCandidate())
	})
}

func TestPlanPlaceUnsizedInstanceTakesOneRun(t *testing.T) {
	runAdmitCases(t, []admitCase{
		{
			name:  "neither sized nor unsized work takes an unknown instance automatically",
			pools: placePool(),
			waiting: []Waiting{placeRequest("r1", Expectation{}, gnomonCandidate()),
				placeRequest("r2", gateRun("", gib, 4), gnomonCandidate())},
			want: Decision{
				Waits: []Wait{{Request: "r1", Reason: WaitPlacement}, {Request: "r2", Reason: WaitPlacement}},
			},
		},
		{
			name: "occupancy remains visible without a size", pools: placePool(),
			running: []Running{{Grant: runGrant, Machine: "gnomon", Expected: Expectation{}}},
			waiting: []Waiting{placeRequest("r1", gateRun("", gib, 4), gnomonCandidate())},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitSettling, Machine: "gnomon"}}},
		},
	})
	checkOccupancyHold(t, placementRig(t, placeHosts(8, 32, 4), []MachineSize{{Machine: "gnomon"}}), "gnomon")
}

func TestPlanPlaceUnmeasuredCommandsOnePerReading(t *testing.T) {
	hosts := placeHosts(8, 32, 4)
	requests := make([]Waiting, 0, 3)
	for _, id := range []string{"r1", "r2", "r3"} {
		requests = append(requests, placeRequest(id, Expectation{}, requestingCandidate(), fixedCandidate()))
	}
	runAdmitCases(t, []admitCase{{
		name: "no automatic slot per reading", pools: placePool(), hosts: hosts, waiting: requests,
		want: Decision{Waits: []Wait{{Request: "r1", Reason: WaitPlacement}, {Request: "r2", Reason: WaitPlacement},
			{Request: "r3", Reason: WaitPlacement}}},
	}})
	checkOccupancyHold(t, placementRig(t, hosts, nil), placeFixed)
}

// A second run is held by a decision, not a one-run rule. At the next look
// Warden can pack it alongside the first even on the same observation.
func checkOccupancyHold(t *testing.T, rig *rulingRig, machine string) {
	t.Helper()
	first := rig.queue(t, placementRequest(rig, "first", Expectation{}))
	selectedGrant(t, rig, first, "first", machine)
	second := rig.queue(t, placementRequest(rig, "second", Expectation{}))
	page := rig.board(t)
	if len(page.Running) != 1 || page.Running[0].Use.Placement.RouteID != machine {
		t.Fatalf("missing occupancy on %s: %+v", machine, page.Running)
	}
	look := page.AsOf.Add(time.Minute)
	rig.apply(t, page, fleet.Action{Kind: fleet.Hold, HoldID: "observe", Scope: &fleet.HoldScope{RequestID: "second"},
		Reason: "check occupancy", NextLook: &look})
	page = rig.board(t)
	rig.stale(t, page, choose(t, page, "second", machine))
	rig.clock.advance(time.Minute)
	page = rig.board(t)
	if len(page.Holds) != 1 || len(page.Waiting) != 1 || len(page.Leases) != 1 || len(second.events) != 0 {
		t.Fatalf("hold lost before Warden recheck: %+v", page)
	}
	rig.apply(t, page, fleet.Action{Kind: fleet.Lift, HoldID: "observe", Reason: "room alongside first"})
	selectedGrant(t, rig, second, "second", machine)
	if got := rig.board(t).Leases; len(got) != 2 {
		t.Fatalf("expected both leases, got %+v", got)
	}
}

func TestPlanPlaceNoFitWaitsWithItsReason(t *testing.T) {
	runAdmitCases(t, []admitCase{
		{
			name:  "a request that fits nowhere waits with the reason of the candidate with the most free cores",
			pools: placePool(),
			hosts: []HostView{
				{Host: "a", Read: true, State: HostState{
					PressureRead: true, MemTotal: 64 * gib, MemAvailable: 64 * gib, CPUs: 8,
				}},
				{Host: "vermissian", Read: true, State: HostState{
					PressureRead: true, MemTotal: 64 * gib, MemAvailable: 1 * gib, CPUs: 32,
				}},
			},
			waiting: []Waiting{placeRequest("r1", gateRun("", 4*gib, 16),
				requestingCandidate(), fixedCandidate())},
			want: Decision{Waits: []Wait{{Request: "r1", Reason: WaitMemory, Machine: "vermissian"}}},
		},
		{
			name:  "the reason is the most free candidate's even when it is not the first candidate",
			pools: placePool(),
			hosts: []HostView{
				{Host: "a", Read: true, State: HostState{
					PressureRead: true, MemTotal: 64 * gib, MemAvailable: 1 * gib, CPUs: 64,
				}},
				{Host: "vermissian", Read: true, State: HostState{
					PressureRead: true, MemTotal: 64 * gib, MemAvailable: 64 * gib, CPUs: 8,
				}},
			},
			waiting: []Waiting{placeRequest("r1", gateRun("", 4*gib, 16), fixedCandidate(), requestingCandidate())},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitMemory, Machine: "a"}}},
		},
	})
}
