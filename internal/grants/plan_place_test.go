package grants

import "testing"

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

// placedGrant grants member x<name> of pool x on host a to request, placed on placed.
func placedGrant(request, name string, placed Candidate) Assignment {
	return Assignment{Request: request, Members: []Member{{Host: "a", Pool: "x", Name: name}}, Placed: placed}
}

func TestPlanPlaceMostFreeCoresWins(t *testing.T) {
	candidates := []Candidate{requestingCandidate(), fixedCandidate(), gnomonCandidate()}
	runAdmitCases(t, []admitCase{
		{
			name:     "the fixed host with the most free cores is placed on, past the requesting host and the instance",
			pools:    placePool(),
			hosts:    placeHosts(8, 32, 4),
			machines: placeGnomon(),
			waiting:  []Waiting{placeRequest("r1", gateRun("", 1*gib, 4), candidates...)},
			want:     Decision{Grants: []Assignment{placedGrant("r1", "x1", fixedCandidate())}},
		},
		{
			name:     "the requesting host is placed on when it has the most free cores",
			pools:    placePool(),
			hosts:    placeHosts(64, 32, 4),
			machines: placeGnomon(),
			waiting:  []Waiting{placeRequest("r1", gateRun("", 1*gib, 4), candidates...)},
			want:     Decision{Grants: []Assignment{placedGrant("r1", "x1", requestingCandidate())}},
		},
		{
			name:     "the instance is placed on when it has the most free cores",
			pools:    placePool(),
			hosts:    placeHosts(8, 32, 30),
			machines: placeGnomon(),
			waiting:  []Waiting{placeRequest("r1", gateRun("", 1*gib, 4), candidates...)},
			want:     Decision{Grants: []Assignment{placedGrant("r1", "x1", gnomonCandidate())}},
		},
	})
}

func TestPlanPlaceTiesGoToTheFirstCandidate(t *testing.T) {
	candidates := []Candidate{requestingCandidate(), fixedCandidate(), gnomonCandidate()}
	runAdmitCases(t, []admitCase{
		{
			name:     "candidates with equal free cores are placed on the first",
			pools:    placePool(),
			hosts:    placeHosts(16, 16, 0),
			machines: placeGnomon(),
			waiting:  []Waiting{placeRequest("r1", gateRun("", 1*gib, 4), candidates...)},
			want:     Decision{Grants: []Assignment{placedGrant("r1", "x1", requestingCandidate())}},
		},
		{
			name:     "a tie between candidates that fit goes to the earlier one, past a candidate with too few cores",
			pools:    placePool(),
			hosts:    placeHosts(4, 16, 0),
			machines: placeGnomon(),
			waiting:  []Waiting{placeRequest("r1", gateRun("", 1*gib, 8), candidates...)},
			want:     Decision{Grants: []Assignment{placedGrant("r1", "x1", fixedCandidate())}},
		},
	})
}

func TestPlanPlaceUnsizedInstanceTakesOneRun(t *testing.T) {
	runAdmitCases(t, []admitCase{
		{
			name:  "an unsized request takes an instance with neither a reading nor a size, the next one waits",
			pools: placePool(),
			waiting: []Waiting{
				placeRequest("r1", Expectation{}, gnomonCandidate()),
				placeRequest("r2", Expectation{}, gnomonCandidate()),
			},
			want: Decision{
				Grants: []Assignment{placedGrant("r1", "x1", gnomonCandidate())},
				Waits:  []Wait{{Request: "r2", Reason: WaitSettling, Machine: "gnomon"}},
			},
		},
		{
			name:    "a sized request takes an instance with neither a reading nor a size, so its first run sizes it",
			pools:   placePool(),
			waiting: []Waiting{placeRequest("r1", gateRun("", 1*gib, 4), gnomonCandidate())},
			want:    Decision{Grants: []Assignment{placedGrant("r1", "x1", gnomonCandidate())}},
		},
		{
			name:    "an instance with neither a reading nor a size takes no request while an unsized run is on it",
			pools:   placePool(),
			running: []Running{{Grant: runGrant, Machine: "gnomon", Expected: Expectation{}}},
			waiting: []Waiting{placeRequest("r1", gateRun("", 1*gib, 4), gnomonCandidate())},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitSettling, Machine: "gnomon"}}},
		},
	})
}

func TestPlanPlaceUnmeasuredCommandsOnePerReading(t *testing.T) {
	candidates := []Candidate{requestingCandidate(), fixedCandidate()}
	runAdmitCases(t, []admitCase{
		{
			name:  "unmeasured commands go one per reading per machine, each to the roomiest machine without one",
			pools: placePool(),
			hosts: placeHosts(8, 32, 4),
			waiting: []Waiting{
				placeRequest("r1", Expectation{}, candidates...),
				placeRequest("r2", Expectation{}, candidates...),
				placeRequest("r3", Expectation{}, candidates...),
			},
			want: Decision{
				Grants: []Assignment{
					placedGrant("r1", "x1", fixedCandidate()),
					placedGrant("r2", "x2", requestingCandidate()),
				},
				Waits: []Wait{{Request: "r3", Reason: WaitFreshReading, Machine: "vermissian"}},
			},
		},
	})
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
