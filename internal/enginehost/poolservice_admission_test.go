package enginehost

import (
	"math"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/grants"
)

// TestAdmissionQueueShownStatusCarriesTheWaitersAndHosts checks that the Pools answer carries a waiter's reason and
// expected cost, and each host's last sample: when it was taken, whether it was read, and why and since when not, its
// memory and pressure, and the gate slice's share of the CPU.
func TestAdmissionQueueShownStatusCarriesTheWaitersAndHosts(t *testing.T) {
	t.Parallel()
	fake := newFakePools(nil)
	fake.status = grants.Status{
		Pools: []grants.PoolStatus{{
			Host: "box", Name: "gpu", Cap: 2,
			Waiters: []grants.WaiterStatus{{
				Position: 1, Project: "/other", Command: []string{"sleep", "9"}, Count: 1,
				Since:  time.Unix(1700000300, 0),
				Reason: grants.WaitMemory,
				Expected: grants.Expectation{
					PeakBytes: 3 << 30, CPUUsec: 2500000, Measured: true,
				},
			}},
		}},
		Hosts: []grants.HostSample{
			{
				Host: "box", At: time.Unix(1700000500, 0), Read: true,
				State: grants.HostState{
					PressureSomeAvg10: 0.25, PressureRead: true, MemTotal: 8 << 30, MemAvailable: 4 << 30,
					CPUs: 4, GateSliceMemory: 512 << 20,
				},
				GateSliceCPUPercent: 12.5,
			},
			{
				Host: "desk", At: time.Unix(1700000500, 0), Unread: "host desk has no state",
				UnreadSince: time.Unix(1700000400, 0),
			},
		},
	}
	client := newPoolsClient(t, startPoolsServer(t, fake))

	resp, err := client.Status(t.Context(), connect.NewRequest(&v1.PoolsStatusRequest{}))
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	want := &v1.PoolsStatusResponse{
		Pools: []*v1.PoolStatus{{
			Host: "box", Name: "gpu", Cap: 2,
			Waiters: []*v1.PoolWaiter{{
				Position: 1, Project: "/other", Command: []string{"sleep", "9"}, Count: 1, Since: 1700000300,
				Reason: "memory", ExpectedPeakBytes: 3 << 30, ExpectedCpuUsec: 2500000, ExpectedMeasured: true,
			}},
		}},
		Hosts: []*v1.HostSample{
			{
				Host: "box", SampledAt: 1700000500, Read: true, PressureSomeAvg10: 0.25,
				MemAvailableBytes: 4 << 30, MemTotalBytes: 8 << 30, Cpus: 4, GateSliceCpuPercent: 12.5,
				GateSliceMemoryBytes: 512 << 20,
			},
			{Host: "desk", SampledAt: 1700000500, Unread: "host desk has no state", UnreadSince: 1700000400},
		},
	}
	if !proto.Equal(resp.Msg, want) {
		t.Fatalf("Status = %v, want %v", resp.Msg, want)
	}
}

// TestAdmissionQueueShownStatusRefusesAHostMemoryAboveInt64AsInternal checks that a host sample whose memory does not
// fit the response's int64 fails the Status call as internal, rather than sending a wrapped count.
func TestAdmissionQueueShownStatusRefusesAHostMemoryAboveInt64AsInternal(t *testing.T) {
	t.Parallel()
	fake := newFakePools(nil)
	fake.status = grants.Status{Hosts: []grants.HostSample{{
		Host: "box", Read: true, State: grants.HostState{MemAvailable: math.MaxInt64 + 1},
	}}}
	client := newPoolsClient(t, startPoolsServer(t, fake))

	resp, err := client.Status(t.Context(), connect.NewRequest(&v1.PoolsStatusRequest{}))
	if connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("Status code = %v (err %v), want internal", connect.CodeOf(err), err)
	}
	if resp != nil {
		t.Fatalf("Status response = %v, want none", resp.Msg)
	}
}
