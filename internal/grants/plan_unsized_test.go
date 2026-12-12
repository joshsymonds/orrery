package grants

import "testing"

// idleHost is host a read while idle: 60 GiB available of 64, and 2 of its 32 CPUs busy.
func idleHost() HostView {
	return HostView{Host: "a", Read: true, State: HostState{
		PressureRead: true, MemTotal: 64 * gib, MemAvailable: 60 * gib, CPUs: 32, BusyCPUs: 2,
	}}
}

// unsizedRun is an unsized run in running on machine. unseen is set while no reading of machine was taken since its
// grant.
func unsizedRun(machine string, unseen bool) Running {
	return Running{Grant: runGrant, Machine: machine, Expected: Expectation{}, Unseen: unseen}
}

// unsizedRequest is an unsized capture from project p for one member of pool x on host a.
func unsizedRequest(id string) Waiting {
	return kindRequest(id, "p", KindCapture, Expectation{}, poolNeed("a", "x"))
}

// TestPlanUnsizedRequestsArePacedByReadings checks how an unsized request is judged on a machine with a reading. It
// counts as nothing and is judged by the room the reading leaves, and it is paced by the readings, not by the runs:
// one is granted on a reading, and the next waits until a reading taken after that grant shows the run, whether or not
// the run has ended. A sized request is not paced.
func TestPlanUnsizedRequestsArePacedByReadings(t *testing.T) {
	pool := []PoolView{hostPool("a", "x", 20, admittedMembers("x", 4)...)}
	member := func(name string) []Member { return []Member{{Host: "a", Pool: "x", Name: name}} }
	runAdmitCases(t, []admitCase{
		{
			name:    "of several unsized requests on an idle machine, one is granted and the rest wait for a fresh reading",
			pools:   pool,
			hosts:   []HostView{idleHost()},
			waiting: []Waiting{unsizedRequest("r1"), unsizedRequest("r2"), unsizedRequest("r3")},
			want: Decision{
				Grants: []Assignment{{Request: "r1", Members: member("x1")}},
				Waits: []Wait{
					{Request: "r2", Reason: WaitFreshReading, Machine: "a"},
					{Request: "r3", Reason: WaitFreshReading, Machine: "a"},
				},
			},
		},
		{
			name:    "an unsized run that a reading has shown holds nothing: the next is granted while it still runs",
			pools:   pool,
			hosts:   []HostView{idleHost()},
			running: []Running{unsizedRun("a", false)},
			waiting: []Waiting{unsizedRequest("r2"), unsizedRequest("r3")},
			want: Decision{
				Grants: []Assignment{{Request: "r2", Members: member("x1")}},
				Waits:  []Wait{{Request: "r3", Reason: WaitFreshReading, Machine: "a"}},
			},
		},
		{
			name:    "an unsized run granted since the reading was taken holds the next unsized request",
			pools:   pool,
			hosts:   []HostView{idleHost()},
			running: []Running{unsizedRun("a", true)},
			waiting: []Waiting{unsizedRequest("r2")},
			want:    Decision{Waits: []Wait{{Request: "r2", Reason: WaitFreshReading, Machine: "a"}}},
		},
		{
			name:    "a sized request is not paced: it is granted by room beside an unsized run no reading has shown",
			pools:   pool,
			hosts:   []HostView{idleHost()},
			running: []Running{unsizedRun("a", true)},
			waiting: []Waiting{
				unsizedRequest("r2"),
				kindRequest("r3", "p", KindStepGate, gateRun("", 8*gib, 4), poolNeed("a", "x")),
				kindRequest("r4", "p", KindStepGate, gateRun("", 8*gib, 4), poolNeed("a", "x")),
			},
			want: Decision{
				Grants: []Assignment{
					{Request: "r3", Members: member("x1")}, {Request: "r4", Members: member("x2")},
				},
				Waits: []Wait{{Request: "r2", Reason: WaitFreshReading, Machine: "a"}},
			},
		},
		{
			name:     "an unsized request waits for memory when the settling runs have overdrawn what the reading has",
			pools:    pool,
			hosts:    []HostView{idleHost()},
			settling: []Settling{settlingRun(measuredPeak(70*gib), 0, false)},
			waiting:  []Waiting{unsizedRequest("r1")},
			want:     Decision{Waits: []Wait{{Request: "r1", Reason: WaitMemory, Machine: "a"}}},
		},
		{
			name:    "an unsized request waits for cores when the cores counted pass the machine's",
			pools:   pool,
			hosts:   []HostView{idleHost()},
			running: []Running{{Grant: runGrant, Machine: "a", Expected: gateRun("", 8*gib, 40)}},
			waiting: []Waiting{unsizedRequest("r1")},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitCores, Machine: "a"}}},
		},
	})
}

// TestPlanUnsizedRequestsNeedAReading checks an unsized request on a machine with no reading. Nothing shows an unsized
// run there and nothing counts one, so the engine does not judge it: on a machine known only by its size, or not known
// at all, it waits for a ruling, and on a host whose state was not read, or whose first sample is not in yet, it waits
// for the host as a sized request does.
func TestPlanUnsizedRequestsNeedAReading(t *testing.T) {
	pool := []PoolView{hostPool("a", "x", 20, admittedMembers("x", 2)...)}
	onBox := kindRequest("r1", "p", KindStepGate, Expectation{Machine: gateMachine}, poolNeed("a", "x"))
	awaited := unsizedRequest("r1")
	awaited.Unsampled = []string{"a"}
	runAdmitCases(t, []admitCase{
		{
			name:     "on an idle machine known only by its size, it waits for a ruling",
			pools:    pool,
			machines: []MachineSize{gateBox()},
			waiting:  []Waiting{onBox},
			want:     Decision{Waits: []Wait{{Request: "r1", Reason: WaitNoReading, Machine: "orrery-gate"}}},
		},
		{
			name:    "on a machine with neither a reading nor a size, it waits for a ruling",
			pools:   pool,
			waiting: []Waiting{onBox},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitNoReading, Machine: "orrery-gate"}}},
		},
		{
			name:    "on a host whose state was not read, it waits for the host",
			pools:   pool,
			hosts:   []HostView{{Host: "a", Unread: "agent does not answer"}},
			waiting: []Waiting{unsizedRequest("r1")},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitHostUnread, Machine: "a"}}},
		},
		{
			name:    "on a host whose first sample is not in yet, it waits for the host",
			pools:   pool,
			waiting: []Waiting{awaited},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitHostUnread, Machine: "a"}}},
		},
	})
}

// admitted returns request with a ruling that admits it.
func admitted(request Waiting) Waiting {
	request.Admitted = true
	return request
}

// TestPlanAdmitRulingWaivesEveryAdmissionWait checks that a request a ruling admits is granted whatever its machines
// hold: the ruling waives a wait for memory, for cores, for a fresh reading, for a reading at all, for a host that is
// not read and for an instance that is settling. It waives no pool rule, so an admitted request still waits for its
// pool's cap and for its members.
func TestPlanAdmitRulingWaivesEveryAdmissionWait(t *testing.T) {
	pool := []PoolView{hostPool("a", "x", 20, admittedMembers("x", 2)...)}
	granted := Decision{Grants: []Assignment{{Request: "r1", Members: []Member{{Host: "a", Pool: "x", Name: "x1"}}}}}
	sized := func(peak, cores int64) Waiting {
		return kindRequest("r1", "p", KindStepGate, gateRun("", peak, cores), poolNeed("a", "x"))
	}
	onBox := kindRequest("r1", "p", KindStepGate, Expectation{Machine: gateMachine}, poolNeed("a", "x"))
	onInstance := placeRequest("r1", gateRun("", 1*gib, 4), gnomonCandidate())
	runAdmitCases(t, []admitCase{
		{
			name:    "a request that waits for memory, with no ruling",
			pools:   pool,
			hosts:   []HostView{idleHost()},
			waiting: []Waiting{sized(61*gib, 4)},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitMemory, Machine: "a"}}},
		},
		{
			name:    "a ruling waives the wait for memory",
			pools:   pool,
			hosts:   []HostView{idleHost()},
			waiting: []Waiting{admitted(sized(61*gib, 4))},
			want:    granted,
		},
		{
			name:    "a ruling waives the wait for cores",
			pools:   pool,
			hosts:   []HostView{idleHost()},
			running: []Running{{Grant: runGrant, Machine: "a", Expected: gateRun("", 8*gib, 30)}},
			waiting: []Waiting{admitted(sized(8*gib, 4))},
			want:    granted,
		},
		{
			name:    "a ruling waives the wait for a fresh reading",
			pools:   pool,
			hosts:   []HostView{idleHost()},
			running: []Running{unsizedRun("a", true)},
			waiting: []Waiting{admitted(unsizedRequest("r1"))},
			want:    granted,
		},
		{
			name:     "a ruling admits an unsized request on a machine with no reading",
			pools:    pool,
			machines: []MachineSize{gateBox()},
			waiting:  []Waiting{admitted(onBox)},
			want:     granted,
		},
		{
			name:    "a ruling waives the wait for a host that is not read",
			pools:   pool,
			hosts:   []HostView{{Host: "a", Unread: "agent does not answer"}},
			waiting: []Waiting{admitted(sized(8*gib, 4))},
			want:    granted,
		},
		{
			name:    "a ruling waives the settling of an instance with neither a reading nor a size",
			pools:   pool,
			running: []Running{unsizedRun("gnomon", true)},
			waiting: []Waiting{admitted(onInstance)},
			want: Decision{Grants: []Assignment{{
				Request: "r1", Members: []Member{{Host: "a", Pool: "x", Name: "x1"}}, Placed: gnomonCandidate(),
			}}},
		},
		{
			name: "a ruling waives no cap: an admitted request of a project at its pool's cap waits for the cap",
			pools: []PoolView{hostPool("a", "x", 1,
				MemberView{Name: "x1", State: Admitted, Grant: "held", Project: "p"}, free("x2", Admitted))},
			hosts:   []HostView{idleHost()},
			waiting: []Waiting{admitted(sized(8*gib, 4))},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitCap}}},
		},
		{
			name:    "a ruling waives no members: an admitted request waits until its members are admitted",
			pools:   []PoolView{hostPool("a", "x", 20, free("x1", Awake))},
			hosts:   []HostView{idleHost()},
			waiting: []Waiting{admitted(sized(8*gib, 4))},
			want: Decision{
				Prepare: []Member{{Host: "a", Pool: "x", Name: "x1"}},
				Waits:   []Wait{{Request: "r1", Reason: WaitMembers}},
			},
		},
	})
}
