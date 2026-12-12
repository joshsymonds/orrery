package grants

import (
	"fmt"
	"testing"
)

// gib is one gibibyte in bytes.
const gib = 1 << 30

// The gate box of the fleet, the pool of its gate members on host a, and the grant of a run in running.
const (
	gateMachine = "orrery-gate"
	gatePool    = "gate"
	runGrant    = "run-1"
)

// gateBox is the gate box of the fleet: 64 CPUs and 128 GiB of memory, as fleet_machines keeps it.
func gateBox() MachineSize {
	return MachineSize{Machine: gateMachine, CPUs: 64, MemBytes: 128 * gib}
}

// admittedMembers returns n admitted members with no grant, named prefix1 to prefixn.
func admittedMembers(prefix string, n int) []MemberView {
	members := make([]MemberView, 0, n)
	for i := 1; i <= n; i++ {
		members = append(members, free(fmt.Sprintf("%s%d", prefix, i), Admitted))
	}
	return members
}

// gateRun is a measured expectation for a command on machine that peaks at peak bytes and keeps cores cores busy over
// one second of its own run time. An empty machine judges the request on its host.
func gateRun(machine string, peak int64, cores int64) Expectation {
	return Expectation{
		PeakBytes: peak, CPUUsec: cores * 1_000_000, WorkUsec: 1_000_000, Measured: true, Machine: machine,
	}
}

func TestPlanAdmitFitsCores(t *testing.T) {
	gates := []PoolView{hostPool("a", gatePool, 20, admittedMembers("g", 8)...)}
	runAdmitCases(t, []admitCase{
		{
			name:  "gates are granted until the next would pass the machine's cores, and that one waits for cores",
			pools: gates,
			waiting: []Waiting{
				kindRequest("r1", "p", KindStepGate, gateRun(gateMachine, 8*gib, 16), poolNeed("a", gatePool)),
				kindRequest("r2", "p", KindStepGate, gateRun(gateMachine, 8*gib, 16), poolNeed("a", gatePool)),
				kindRequest("r3", "p", KindStepGate, gateRun(gateMachine, 8*gib, 16), poolNeed("a", gatePool)),
				kindRequest("r4", "p", KindStepGate, gateRun(gateMachine, 8*gib, 16), poolNeed("a", gatePool)),
				kindRequest("r5", "p", KindStepGate, gateRun(gateMachine, 8*gib, 16), poolNeed("a", gatePool)),
			},
			machines: []MachineSize{gateBox()},
			want: Decision{
				Grants: []Assignment{
					{Request: "r1", Members: []Member{{Host: "a", Pool: gatePool, Name: "g1"}}},
					{Request: "r2", Members: []Member{{Host: "a", Pool: gatePool, Name: "g2"}}},
					{Request: "r3", Members: []Member{{Host: "a", Pool: gatePool, Name: "g3"}}},
					{Request: "r4", Members: []Member{{Host: "a", Pool: gatePool, Name: "g4"}}},
				},
				Waits: []Wait{{Request: "r5", Reason: WaitCores, Machine: "orrery-gate"}},
			},
		},
		{
			name:  "gates are granted until the next would pass the machine's memory, and that one waits for memory",
			pools: gates,
			waiting: []Waiting{
				kindRequest("r1", "p", KindStepGate, gateRun(gateMachine, 40*gib, 4), poolNeed("a", gatePool)),
				kindRequest("r2", "p", KindStepGate, gateRun(gateMachine, 40*gib, 4), poolNeed("a", gatePool)),
				kindRequest("r3", "p", KindStepGate, gateRun(gateMachine, 40*gib, 4), poolNeed("a", gatePool)),
				kindRequest("r4", "p", KindStepGate, gateRun(gateMachine, 40*gib, 4), poolNeed("a", gatePool)),
			},
			machines: []MachineSize{gateBox()},
			want: Decision{
				Grants: []Assignment{
					{Request: "r1", Members: []Member{{Host: "a", Pool: gatePool, Name: "g1"}}},
					{Request: "r2", Members: []Member{{Host: "a", Pool: gatePool, Name: "g2"}}},
					{Request: "r3", Members: []Member{{Host: "a", Pool: gatePool, Name: "g3"}}},
				},
				Waits: []Wait{{Request: "r4", Reason: WaitMemory, Machine: "orrery-gate"}},
			},
		},
		{
			name:  "a run already in running holds its cores and its memory against the machine",
			pools: gates,
			running: []Running{
				{Grant: runGrant, Machine: gateMachine, Expected: gateRun(gateMachine, 16*gib, 48)},
			},
			waiting: []Waiting{
				kindRequest("r1", "p", KindStepGate, gateRun(gateMachine, 8*gib, 16), poolNeed("a", gatePool)),
				kindRequest("r2", "p", KindStepGate, gateRun(gateMachine, 8*gib, 1), poolNeed("a", gatePool)),
			},
			machines: []MachineSize{gateBox()},
			want: Decision{
				Grants: []Assignment{{Request: "r1", Members: []Member{{Host: "a", Pool: gatePool, Name: "g1"}}}},
				Waits:  []Wait{{Request: "r2", Reason: WaitCores, Machine: "orrery-gate"}},
			},
		},
		{
			name:  "memory is checked before cores: a request short of both waits for memory",
			pools: gates,
			running: []Running{
				{Grant: runGrant, Machine: gateMachine, Expected: gateRun(gateMachine, 120*gib, 1)},
			},
			waiting: []Waiting{
				kindRequest("r1", "p", KindStepGate, gateRun(gateMachine, 16*gib, 64), poolNeed("a", gatePool)),
			},
			machines: []MachineSize{gateBox()},
			want:     Decision{Waits: []Wait{{Request: "r1", Reason: WaitMemory, Machine: "orrery-gate"}}},
		},
		{
			name:  "an agent machine's cores are read from its host view's CPUs",
			pools: []PoolView{hostPool("b", "x", 20, admittedMembers("b", 4)...)},
			hosts: []HostView{{Host: "b", Read: true, State: HostState{
				PressureRead: true, MemTotal: 64 * gib, MemAvailable: 64 * gib, CPUs: 8,
			}}},
			waiting: []Waiting{
				kindRequest("r1", "p", KindCapture, gateRun("", 1*gib, 4), poolNeed("b", "x")),
				kindRequest("r2", "p", KindCapture, gateRun("", 1*gib, 4), poolNeed("b", "x")),
				kindRequest("r3", "p", KindCapture, gateRun("", 1*gib, 1), poolNeed("b", "x")),
			},
			want: Decision{
				Grants: []Assignment{
					{Request: "r1", Members: []Member{{Host: "b", Pool: "x", Name: "b1"}}},
					{Request: "r2", Members: []Member{{Host: "b", Pool: "x", Name: "b2"}}},
				},
				Waits: []Wait{{Request: "r3", Reason: WaitCores, Machine: "b"}},
			},
		},
	})
}

func TestPlanAdmitFitsElsewhere(t *testing.T) {
	runAdmitCases(t, []admitCase{
		{
			name:  "an unsized gate on a machine known only by its size waits for a ruling, whatever runs there",
			pools: []PoolView{hostPool("a", gatePool, 5, free("g1", Admitted))},
			running: []Running{
				{Grant: runGrant, Machine: gateMachine, Expected: Expectation{}, Unseen: true},
			},
			waiting: []Waiting{
				kindRequest("r1", "p", KindStepGate, Expectation{Machine: gateMachine}, poolNeed("a", gatePool)),
			},
			machines: []MachineSize{gateBox()},
			want:     Decision{Waits: []Wait{{Request: "r1", Reason: WaitNoReading, Machine: "orrery-gate"}}},
		},
		{
			name: "an unsized gate on a machine with no reading and no size waits, and an unsized local one is granted",
			pools: []PoolView{hostPool("a", "x", 5,
				free("x1", Admitted), free("x2", Admitted))},
			hosts: []HostView{readHost("a", 1000)},
			waiting: []Waiting{
				kindRequest("r1", "p", KindStepGate, Expectation{Machine: gateMachine}, poolNeed("a", "x")),
				kindRequest("r2", "q", KindCapture, Expectation{}, poolNeed("a", "x")),
			},
			want: Decision{
				Grants: []Assignment{{Request: "r2", Members: []Member{{Host: "a", Pool: "x", Name: "x1"}}}},
				Waits:  []Wait{{Request: "r1", Reason: WaitNoReading, Machine: "orrery-gate"}},
			},
		},
		{
			name:  "a sized gate on a machine with neither a reading nor a size waits for the host",
			pools: []PoolView{hostPool("a", gatePool, 5, free("g1", Admitted))},
			waiting: []Waiting{
				kindRequest("r1", "p", KindStepGate, gateRun(gateMachine, 8*gib, 4), poolNeed("a", gatePool)),
			},
			want: Decision{Waits: []Wait{{Request: "r1", Reason: WaitHostUnread, Machine: "orrery-gate"}}},
		},
	})
}
