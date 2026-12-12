package grants

import (
	"reflect"
	"testing"
)

// admitCase is a Plan call with host views, settling runs, granted runs and machine sizes, and the Decision it returns.
type admitCase struct {
	name     string
	pools    []PoolView
	waiting  []Waiting
	hosts    []HostView
	settling []Settling
	running  []Running
	machines []MachineSize
	want     Decision
}

func runAdmitCases(t *testing.T, cases []admitCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Plan(tc.pools, tc.waiting, tc.hosts, tc.settling, tc.running, tc.machines)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Plan() =\n  %+v\nwant\n  %+v", got, tc.want)
			}
		})
	}
}

// hostPool is the pool named name on host, with its cap and members.
func hostPool(host, name string, limit int, members ...MemberView) PoolView {
	return PoolView{Host: host, Name: name, Cap: limit, Members: members}
}

// poolNeed is a need for one member of the pool named pool on host.
func poolNeed(host, pool string) Need {
	return Need{Host: host, Pool: pool, Count: 1}
}

// kindRequest is a request for kind from project, expected to cost expected, for the needs given.
func kindRequest(id, project string, kind Kind, expected Expectation, needs ...Need) Waiting {
	return Waiting{ID: id, Project: project, Needs: needs, Kind: kind, Expected: expected}
}

// measuredPeak is a measured expectation whose peak is peak bytes.
func measuredPeak(peak int64) Expectation {
	return Expectation{PeakBytes: peak, Measured: true}
}

// readHost is a host whose state was read, with memAvailable bytes available and no memory pressure.
func readHost(host string, memAvailable uint64) HostView {
	return HostView{Host: host, Read: true, State: HostState{
		PressureRead: true, MemTotal: admitTotal, MemAvailable: memAvailable,
	}}
}

// stalledHost is a host whose state was read, with memAvailable bytes available and its memory pressure above zero.
func stalledHost(host string, memAvailable uint64) HostView {
	return HostView{Host: host, Read: true, State: HostState{
		PressureRead: true, PressureSomeAvg10: 1.5, MemTotal: admitTotal, MemAvailable: memAvailable,
	}}
}

// settlingRun is a grant on host a that is still settling, with its expectation and its memory now.
func settlingRun(expected Expectation, current uint64, seen bool) Settling {
	return Settling{Host: "a", Grant: "grant-a", Expected: expected, Current: current, Seen: seen}
}

func TestPlanAdmitWhenItFitsGrantsARequestThatFits(t *testing.T) {
	runAdmitCases(t, []admitCase{
		{
			name:    "a measured request whose peak fits its host's memory is granted",
			pools:   []PoolView{hostPool("a", "x", 5, free("x1", Admitted))},
			waiting: []Waiting{kindRequest("r1", "p", KindCapture, measuredPeak(400), poolNeed("a", "x"))},
			hosts:   []HostView{readHost("a", 1000)},
			want: Decision{Grants: []Assignment{
				{Request: "r1", Members: []Member{{Host: "a", Pool: "x", Name: "x1"}}},
			}},
		},
		{
			name:    "an unmeasured request on a host with no settling run is granted",
			pools:   []PoolView{hostPool("a", "x", 5, free("x1", Admitted))},
			waiting: []Waiting{kindRequest("r1", "p", KindCapture, Expectation{}, poolNeed("a", "x"))},
			hosts:   []HostView{readHost("a", 1000)},
			want: Decision{Grants: []Assignment{
				{Request: "r1", Members: []Member{{Host: "a", Pool: "x", Name: "x1"}}},
			}},
		},
		{
			name:    "a request with a Kind that is not covered by admitted members waits for members",
			pools:   []PoolView{hostPool("a", "x", 5, free("x1", Asleep))},
			waiting: []Waiting{kindRequest("r1", "p", KindCapture, measuredPeak(100), poolNeed("a", "x"))},
			hosts:   []HostView{readHost("a", 1000)},
			want: Decision{
				Prepare: []Member{{Host: "a", Pool: "x", Name: "x1"}},
				Waits:   []Wait{{Request: "r1", Reason: WaitMembers}},
			},
		},
	})
}

func TestPlanAdmitWhenItFitsWaitsForMemory(t *testing.T) {
	runAdmitCases(t, []admitCase{
		{
			name: "a request that does not fit waits for memory, and holds no later one: a smaller one behind it is granted",
			pools: []PoolView{hostPool("a", "x", 5,
				free("x1", Admitted), free("x2", Admitted))},
			waiting: []Waiting{
				kindRequest("r1", "p", KindCapture, measuredPeak(600), poolNeed("a", "x")),
				kindRequest("r2", "q", KindCapture, measuredPeak(100), poolNeed("a", "x")),
			},
			hosts: []HostView{readHost("a", 500)},
			want: Decision{
				Grants: []Assignment{{Request: "r2", Members: []Member{{Host: "a", Pool: "x", Name: "x1"}}}},
				Waits:  []Wait{{Request: "r1", Reason: WaitMemory, Machine: "a"}},
			},
		},
		{
			name: "a request that does not fit reserves nothing, so a request with no Kind takes its members",
			pools: []PoolView{hostPool("a", "x", 5,
				free("x1", Admitted))},
			waiting: []Waiting{
				kindRequest("r1", "p", KindCapture, measuredPeak(600), poolNeed("a", "x")),
				kindRequest("r2", "q", "", Expectation{}, poolNeed("a", "x")),
			},
			hosts: []HostView{readHost("a", 500)},
			want: Decision{
				Grants: []Assignment{{Request: "r2", Members: []Member{{Host: "a", Pool: "x", Name: "x1"}}}},
				Waits:  []Wait{{Request: "r1", Reason: WaitMemory, Machine: "a"}},
			},
		},
		{
			name: "a request that does not fit on one host holds only the requests on that host",
			pools: []PoolView{
				hostPool("a", "x", 5, free("x1", Admitted)),
				hostPool("b", "y", 5, free("y1", Admitted)),
			},
			waiting: []Waiting{
				kindRequest("r1", "p", KindCapture, measuredPeak(400),
					poolNeed("a", "x"), poolNeed("b", "y")),
				kindRequest("r2", "q", KindCapture, measuredPeak(100), poolNeed("a", "x")),
			},
			hosts: []HostView{readHost("a", 1000), readHost("b", 300)},
			want: Decision{
				Grants: []Assignment{{Request: "r2", Members: []Member{{Host: "a", Pool: "x", Name: "x1"}}}},
				Waits:  []Wait{{Request: "r1", Reason: WaitMemory, Machine: "b"}},
			},
		},
	})
}

func TestPlanAdmitWhenItFitsHoldsEveryRequestOnAHostThatCannotAdmit(t *testing.T) {
	members := []MemberView{free("x1", Admitted), free("x2", Admitted)}
	runAdmitCases(t, []admitCase{
		{
			name:  "memory pressure holds no request: requests that fit the available memory are granted",
			pools: []PoolView{hostPool("a", "x", 5, members...)},
			waiting: []Waiting{
				kindRequest("r1", "p", KindCapture, measuredPeak(100), poolNeed("a", "x")),
				kindRequest("r2", "q", KindNodeCheck, Expectation{}, poolNeed("a", "x")),
			},
			hosts: []HostView{stalledHost("a", 1000)},
			want: Decision{Grants: []Assignment{
				{Request: "r1", Members: []Member{{Host: "a", Pool: "x", Name: "x1"}}},
				{Request: "r2", Members: []Member{{Host: "a", Pool: "x", Name: "x2"}}},
			}},
		},
		{
			name:    "memory pressure still leaves a request that does not fit the available memory waiting for memory",
			pools:   []PoolView{hostPool("a", "x", 5, members...)},
			waiting: []Waiting{kindRequest("r1", "p", KindCapture, measuredPeak(2000), poolNeed("a", "x"))},
			hosts:   []HostView{stalledHost("a", 1000)},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitMemory, Machine: "a"}}},
		},
		{
			name:  "a host whose state was not read holds each request with a Kind, sized or not",
			pools: []PoolView{hostPool("a", "x", 5, members...)},
			waiting: []Waiting{
				kindRequest("r1", "p", KindCapture, measuredPeak(100), poolNeed("a", "x")),
				kindRequest("r2", "q", KindNodeCheck, Expectation{}, poolNeed("a", "x")),
			},
			hosts: []HostView{{Host: "a", Unread: "no sample yet"}},
			want: Decision{Waits: []Wait{
				{Request: "r1", Reason: WaitHostUnread, Machine: "a"},
				{Request: "r2", Reason: WaitHostUnread, Machine: "a"},
			}},
		},
		{
			name:    "a request with no Kind is planned as before on a stalled host",
			pools:   []PoolView{hostPool("a", "x", 5, members...)},
			waiting: []Waiting{kindRequest("r1", "p", "", Expectation{}, poolNeed("a", "x"))},
			hosts:   []HostView{stalledHost("a", 1000)},
			want: Decision{Grants: []Assignment{
				{Request: "r1", Members: []Member{{Host: "a", Pool: "x", Name: "x1"}}},
			}},
		},
		{
			name:    "a request with a Kind and no needs names no host, so it waits for a host that is not read",
			pools:   []PoolView{hostPool("a", "x", 5, members...)},
			waiting: []Waiting{kindRequest("r1", "p", KindCapture, measuredPeak(100))},
			hosts:   []HostView{readHost("a", 1000)},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitHostUnread}}},
		},
	})
}

func TestPlanAdmitWhenItFitsPacesUnmeasuredRequestsByReadings(t *testing.T) {
	runAdmitCases(t, []admitCase{
		{
			name: "an unmeasured run settling on the host does not hold an unmeasured request",
			pools: []PoolView{hostPool("a", "x", 5,
				free("x1", Admitted), free("x2", Admitted))},
			waiting: []Waiting{kindRequest("r1", "p", KindCapture, Expectation{}, poolNeed("a", "x"))},
			hosts:   []HostView{readHost("a", 1000)},
			settling: []Settling{
				settlingRun(Expectation{}, 0, true),
			},
			want: Decision{Grants: []Assignment{
				{Request: "r1", Members: []Member{{Host: "a", Pool: "x", Name: "x1"}}},
			}},
		},
		{
			name: "a second unmeasured request waits for a fresh reading once the first is granted in the call",
			pools: []PoolView{hostPool("a", "x", 5,
				free("x1", Admitted), free("x2", Admitted))},
			waiting: []Waiting{
				kindRequest("r1", "p", KindCapture, Expectation{}, poolNeed("a", "x")),
				kindRequest("r2", "q", KindNodeCheck, Expectation{}, poolNeed("a", "x")),
			},
			hosts: []HostView{readHost("a", 1000)},
			want: Decision{
				Grants: []Assignment{{Request: "r1", Members: []Member{{Host: "a", Pool: "x", Name: "x1"}}}},
				Waits:  []Wait{{Request: "r2", Reason: WaitFreshReading, Machine: "a"}},
			},
		},
		{
			name: "an unmeasured request is not held by a measured run settling on the host",
			pools: []PoolView{hostPool("a", "x", 5,
				free("x1", Admitted))},
			waiting: []Waiting{kindRequest("r1", "p", KindCapture, Expectation{}, poolNeed("a", "x"))},
			hosts:   []HostView{readHost("a", 1000)},
			settling: []Settling{
				settlingRun(measuredPeak(700), 200, true),
			},
			want: Decision{Grants: []Assignment{
				{Request: "r1", Members: []Member{{Host: "a", Pool: "x", Name: "x1"}}},
			}},
		},
	})
}

func TestPlanAdmitWhenItFitsCountsTheSettlingRuns(t *testing.T) {
	members := []MemberView{free("x1", Admitted), free("x2", Admitted), free("x3", Admitted)}
	runAdmitCases(t, []admitCase{
		{
			name:     "a settling run holds back its peak less its current memory, so a request that fits is granted",
			pools:    []PoolView{hostPool("a", "x", 5, members...)},
			waiting:  []Waiting{kindRequest("r1", "p", KindCapture, measuredPeak(500), poolNeed("a", "x"))},
			hosts:    []HostView{readHost("a", 1000)},
			settling: []Settling{settlingRun(measuredPeak(700), 200, true)},
			want: Decision{Grants: []Assignment{
				{Request: "r1", Members: []Member{{Host: "a", Pool: "x", Name: "x1"}}},
			}},
		},
		{
			name:     "a request one byte past the settling run's rest waits for memory",
			pools:    []PoolView{hostPool("a", "x", 5, members...)},
			waiting:  []Waiting{kindRequest("r1", "p", KindCapture, measuredPeak(501), poolNeed("a", "x"))},
			hosts:    []HostView{readHost("a", 1000)},
			settling: []Settling{settlingRun(measuredPeak(700), 200, true)},
			want:     Decision{Waits: []Wait{{Request: "r1", Reason: WaitMemory, Machine: "a"}}},
		},
		{
			name:     "a measured run whose memory is not seen yet holds its whole peak",
			pools:    []PoolView{hostPool("a", "x", 5, members...)},
			waiting:  []Waiting{kindRequest("r1", "p", KindCapture, measuredPeak(301), poolNeed("a", "x"))},
			hosts:    []HostView{readHost("a", 1000)},
			settling: []Settling{settlingRun(measuredPeak(700), 900, false)},
			want:     Decision{Waits: []Wait{{Request: "r1", Reason: WaitMemory, Machine: "a"}}},
		},
		{
			name:     "a run past its peak holds back nothing, rather than a negative amount",
			pools:    []PoolView{hostPool("a", "x", 5, members...)},
			waiting:  []Waiting{kindRequest("r1", "p", KindCapture, measuredPeak(1100), poolNeed("a", "x"))},
			hosts:    []HostView{readHost("a", 1000)},
			settling: []Settling{settlingRun(measuredPeak(700), 900, true)},
			want:     Decision{Waits: []Wait{{Request: "r1", Reason: WaitMemory, Machine: "a"}}},
		},
		{
			name:  "the peak of a request granted earlier in the call is held back from a later one",
			pools: []PoolView{hostPool("a", "x", 5, members...)},
			waiting: []Waiting{
				kindRequest("r1", "p", KindCapture, measuredPeak(400), poolNeed("a", "x")),
				kindRequest("r2", "q", KindCapture, measuredPeak(700), poolNeed("a", "x")),
			},
			hosts: []HostView{readHost("a", 1000)},
			want: Decision{
				Grants: []Assignment{{Request: "r1", Members: []Member{{Host: "a", Pool: "x", Name: "x1"}}}},
				Waits:  []Wait{{Request: "r2", Reason: WaitMemory, Machine: "a"}},
			},
		},
		{
			name:  "a later request that fits beside the peak granted earlier in the call is granted",
			pools: []PoolView{hostPool("a", "x", 5, members...)},
			waiting: []Waiting{
				kindRequest("r1", "p", KindCapture, measuredPeak(400), poolNeed("a", "x")),
				kindRequest("r2", "q", KindCapture, measuredPeak(600), poolNeed("a", "x")),
			},
			hosts: []HostView{readHost("a", 1000)},
			want: Decision{Grants: []Assignment{
				{Request: "r1", Members: []Member{{Host: "a", Pool: "x", Name: "x1"}}},
				{Request: "r2", Members: []Member{{Host: "a", Pool: "x", Name: "x2"}}},
			}},
		},
	})
}

func TestPlanAdmitWhenItFitsJudgesARequestByItsOwnHost(t *testing.T) {
	runAdmitCases(t, []admitCase{
		{
			name: "each request is judged by the view of the host its needs name",
			pools: []PoolView{
				hostPool("a", "x", 5, free("x1", Admitted)),
				hostPool("b", "y", 5, free("y1", Admitted)),
				hostPool("c", "z", 5, free("z1", Admitted)),
			},
			waiting: []Waiting{
				kindRequest("r1", "p", KindCapture, measuredPeak(100), poolNeed("a", "x")),
				kindRequest("r2", "p", KindCapture, measuredPeak(100), poolNeed("b", "y")),
				kindRequest("r3", "p", KindCapture, measuredPeak(100), poolNeed("c", "z")),
			},
			hosts: []HostView{readHost("a", 50), readHost("b", 1000)},
			want: Decision{
				Grants: []Assignment{{Request: "r2", Members: []Member{{Host: "b", Pool: "y", Name: "y1"}}}},
				Waits: []Wait{
					{Request: "r1", Reason: WaitMemory, Machine: "a"},
					{Request: "r3", Reason: WaitHostUnread, Machine: "c"},
				},
			},
		},
	})
}

func TestPlanAdmitWhenItFitsKeepsTheCap(t *testing.T) {
	runAdmitCases(t, []admitCase{
		{
			name: "a request over its project's cap waits for cap, and does not hold a request from another project",
			pools: []PoolView{hostPool("a", "x", 1,
				heldAdmitted("p"), free("x2", Admitted))},
			waiting: []Waiting{
				kindRequest("r1", "p", KindCapture, measuredPeak(100), poolNeed("a", "x")),
				kindRequest("r2", "q", KindCapture, measuredPeak(100), poolNeed("a", "x")),
			},
			hosts: []HostView{readHost("a", 1000)},
			want: Decision{
				Grants: []Assignment{{Request: "r2", Members: []Member{{Host: "a", Pool: "x", Name: "x2"}}}},
				Waits:  []Wait{{Request: "r1", Reason: WaitCap}},
			},
		},
	})
}
