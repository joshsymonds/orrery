package node

import (
	"strings"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// TestAgentWakePaneWithoutWakerRefused answers a wake-pane Work with an agent that has no WakePane. The agent fails the op,
// so the Result fails with the agent's message and reports no wake.
func TestAgentWakePaneWithoutWakerRefused(t *testing.T) {
	rig := newAnswerRig(t, AgentConfig{})
	work := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_WakePane{WakePane: &fleetv1.WakePane{
		Server: "work", Pane: "%4", Text: "continue",
	}}}

	got := rig.answer(t, work)
	wantCode(t, got, fleetv1.ResultCode_RESULT_CODE_FAILED)
	if !strings.Contains(got.GetDetail(), "agent wakes no panes") {
		t.Fatalf("wake-pane with no waker: detail = %q, want the agent's message", got.GetDetail())
	}
	if got.GetWakePane().GetWoke() {
		t.Fatal("wake-pane with no waker reports that it typed the text")
	}
}
