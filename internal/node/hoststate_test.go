package node

import (
	"context"
	"strings"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
)

// hostStateWork returns the host-state Work that the host-state tests answer.
func hostStateWork() *fleetv1.Work {
	return &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_HostState{HostState: &fleetv1.HostState{}}}
}

// TestHostStateServedReadsAgentState answers a host-state Work from an agent whose HostState samples the host. The Result
// carries the state that the agent sampled, field for field.
func TestHostStateServedReadsAgentState(t *testing.T) {
	rig := newAnswerRig(t, AgentConfig{
		HostState: func(context.Context) (grants.HostState, error) {
			return grants.HostState{
				PressureSomeAvg10: 1.5,
				PressureRead:      true,
				MemTotal:          8 << 30,
				MemAvailable:      3 << 30,
				CPUs:              4,
				GateSliceCPUUsec:  900,
				GateSliceMemory:   1 << 20,
				Scopes:            map[string]uint64{"gate-a.scope": 4096},
			}, nil
		},
	})

	wantResult(t, rig.answer(t, hostStateWork()), &fleetv1.Result{
		Id: answerID,
		Ok: true,
		Answer: &fleetv1.Result_HostState{HostState: &fleetv1.HostStateAnswer{
			PressureSomeAvg10: 1.5,
			PressureRead:      true,
			MemTotal:          8 << 30,
			MemAvailable:      3 << 30,
			Cpus:              4,
			GateSliceCpuUsec:  900,
			GateSliceMemory:   1 << 20,
			Scopes:            map[string]uint64{"gate-a.scope": 4096},
		}},
	})
}

// TestHostStateServedWithoutSamplerRefused answers a host-state Work with an agent that has no HostState. The agent fails
// the op, so the Result fails with the agent's message and carries no state.
func TestHostStateServedWithoutSamplerRefused(t *testing.T) {
	rig := newAnswerRig(t, AgentConfig{})

	got := rig.answer(t, hostStateWork())
	wantCode(t, got, fleetv1.ResultCode_RESULT_CODE_FAILED)
	if !strings.Contains(got.GetDetail(), "agent serves no host state") {
		t.Fatalf("host state with no HostState: detail = %q, want the agent's message", got.GetDetail())
	}
	if got.GetHostState() != nil {
		t.Fatalf("host state with no HostState = %v, want no state", got.GetHostState())
	}
}
