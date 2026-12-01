package node

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/grants"
)

// TestHostStateServedReadsAgentState serves a host state from an agent whose HostState samples it. A Client of the agent
// reads back the state that the agent sampled, field for field.
func TestHostStateServedReadsAgentState(t *testing.T) {
	want := grants.HostState{
		PressureSomeAvg10: 1.5,
		PressureRead:      true,
		MemTotal:          8 << 30,
		MemAvailable:      3 << 30,
		CPUs:              4,
		GateSliceCPUUsec:  900,
		GateSliceMemory:   1 << 20,
		Scopes:            map[string]uint64{"gate-a.scope": 4096},
	}
	addr := startConfiguredAgent(t, AgentConfig{
		HostState: func(context.Context) (grants.HostState, error) { return want, nil },
	})

	got, err := newTestClient(addr).HostState(t.Context())
	if err != nil {
		t.Fatalf("host state: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("host state = %+v, want %+v", got, want)
	}
}

// TestHostStateServedWithoutSamplerRefused asks, through a Client, an agent with no HostState for its host state. The agent
// refuses the op, so the Client's HostState returns an error that holds the agent's message, and the zero state.
func TestHostStateServedWithoutSamplerRefused(t *testing.T) {
	addr := startConfiguredAgent(t, AgentConfig{})

	got, err := newTestClient(addr).HostState(t.Context())
	if err == nil {
		t.Fatal("host state with no HostState: err = nil, want the agent's refusal")
	}
	if !strings.Contains(err.Error(), "agent serves no host state") {
		t.Fatalf("host state with no HostState: err = %v, want the agent's message", err)
	}
	if !reflect.DeepEqual(got, grants.HostState{}) {
		t.Fatalf("host state with no HostState = %+v, want the zero state", got)
	}
}
