package grants

import "testing"

// freeCoresHost is a read host with cpus CPUs, busy of them in use, and 64 GiB available.
func freeCoresHost(host string, cpus int, busy float64) HostView {
	return HostView{Host: host, Read: true, State: HostState{
		PressureRead: true, MemAvailable: 64 * gib, CPUs: cpus, BusyCPUs: busy,
	}}
}

func TestFreeCoresBusyHostRefusesWhatGrantedCoresAdmit(t *testing.T) {
	pools := []PoolView{hostPool("h1", "x", 8, admittedMembers("m", 8)...)}
	running := []Running{{Grant: runGrant, Machine: "h1", Expected: gateRun("h1", 1*gib, 4)}}
	runAdmitCases(t, []admitCase{
		{
			name:    "a 6-core request waits for cores on a 32-CPU host with 27 CPUs busy and 4 cores granted",
			pools:   pools,
			hosts:   []HostView{freeCoresHost("h1", 32, 27)},
			running: running,
			waiting: []Waiting{kindRequest("r1", "p", KindCapture, gateRun("", 1*gib, 6), poolNeed("h1", "x"))},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitCores}}},
		},
		{
			name:    "the same 6-core request is admitted on granted cores alone when no CPU is busy",
			pools:   pools,
			hosts:   []HostView{freeCoresHost("h1", 32, 0)},
			running: running,
			waiting: []Waiting{kindRequest("r1", "p", KindCapture, gateRun("", 1*gib, 6), poolNeed("h1", "x"))},
			want: Decision{Grants: []Assignment{
				{Request: "r1", Members: []Member{{Host: "h1", Pool: "x", Name: "m1"}}},
			}},
		},
		{
			name:    "a 5-core request fits in the 5 cores free beside the 27 busy CPUs and the 4 granted",
			pools:   pools,
			hosts:   []HostView{freeCoresHost("h1", 32, 27)},
			running: running,
			waiting: []Waiting{kindRequest("r1", "p", KindCapture, gateRun("", 1*gib, 5), poolNeed("h1", "x"))},
			want: Decision{Grants: []Assignment{
				{Request: "r1", Members: []Member{{Host: "h1", Pool: "x", Name: "m1"}}},
			}},
		},
	})
}

func TestFreeCoresGrantedOverBusyJudgedByGranted(t *testing.T) {
	pools := []PoolView{hostPool("h1", "x", 8, admittedMembers("m", 8)...)}
	running := []Running{{Grant: runGrant, Machine: "h1", Expected: gateRun("h1", 1*gib, 20)}}
	runAdmitCases(t, []admitCase{
		{
			name:    "with 20 cores granted over 2 busy CPUs on 32, a 13-core request waits for cores",
			pools:   pools,
			hosts:   []HostView{freeCoresHost("h1", 32, 2)},
			running: running,
			waiting: []Waiting{kindRequest("r1", "p", KindCapture, gateRun("", 1*gib, 13), poolNeed("h1", "x"))},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitCores}}},
		},
		{
			name:    "with 20 cores granted over 2 busy CPUs on 32, a 12-core request is admitted",
			pools:   pools,
			hosts:   []HostView{freeCoresHost("h1", 32, 2)},
			running: running,
			waiting: []Waiting{kindRequest("r1", "p", KindCapture, gateRun("", 1*gib, 12), poolNeed("h1", "x"))},
			want: Decision{Grants: []Assignment{
				{Request: "r1", Members: []Member{{Host: "h1", Pool: "x", Name: "m1"}}},
			}},
		},
	})
}

func TestFreeCoresSizeOnlyMachineAsBefore(t *testing.T) {
	runAdmitCases(t, []admitCase{
		{
			name:  "a machine with a size and no view is judged on its CPUs less the cores granted, as before",
			pools: []PoolView{hostPool("m", "x", 8, admittedMembers("m", 8)...)},
			running: []Running{
				{Grant: runGrant, Machine: "m", Expected: gateRun("m", 1*gib, 4)},
			},
			machines: []MachineSize{{Machine: "m", CPUs: 32, MemBytes: 128 * gib}},
			waiting: []Waiting{
				kindRequest("r1", "p", KindCapture, gateRun("m", 1*gib, 6), poolNeed("m", "x")),
				kindRequest("r2", "p", KindCapture, gateRun("m", 1*gib, 23), poolNeed("m", "x")),
			},
			want: Decision{
				Grants: []Assignment{
					{Request: "r1", Members: []Member{{Host: "m", Pool: "x", Name: "m1"}}},
				},
				Waits: []Wait{{Request: "r2", Reason: WaitCores}},
			},
		},
	})
}

func TestFreeCoresGrantedThisSettleCounts(t *testing.T) {
	runAdmitCases(t, []admitCase{
		{
			name:  "a request granted this call counts its cores against busy CPUs for the next request",
			pools: []PoolView{hostPool("h1", "x", 8, admittedMembers("m", 3)...)},
			hosts: []HostView{freeCoresHost("h1", 32, 10)},
			waiting: []Waiting{
				kindRequest("r1", "p", KindCapture, gateRun("", 1*gib, 20), poolNeed("h1", "x")),
				kindRequest("r2", "p", KindCapture, gateRun("", 1*gib, 13), poolNeed("h1", "x")),
				kindRequest("r3", "p", KindCapture, gateRun("", 1*gib, 12), poolNeed("h1", "x")),
			},
			want: Decision{
				Grants: []Assignment{
					{Request: "r1", Members: []Member{{Host: "h1", Pool: "x", Name: "m1"}}},
					{Request: "r3", Members: []Member{{Host: "h1", Pool: "x", Name: "m2"}}},
				},
				Waits: []Wait{{Request: "r2", Reason: WaitCores}},
			},
		},
	})
}
