package node

import (
	"context"
	"strings"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// TestAgentWakePaneCallsWakePane asks an agent to wake a pane. Its WakePane is called with the request's server, pane and
// text, and the Response reports that the text was typed.
func TestAgentWakePaneCallsWakePane(t *testing.T) {
	type wakeCall struct{ server, pane, text string }
	calls := make(chan wakeCall, 1)
	addr := startConfiguredAgent(t, AgentConfig{
		WakePane: func(_ context.Context, server, pane, text string) (bool, error) {
			calls <- wakeCall{server: server, pane: pane, text: text}
			return true, nil
		},
	})

	resp := ask(
		t,
		addr,
		Request{Version: Version, Secret: testSecret, Op: OpWakePane, Server: "work", Pane: "%4", Text: "continue"},
	)
	if resp.Code != "" {
		t.Fatalf("wake-pane: %+v", resp)
	}
	if !resp.Woke {
		t.Fatal("wake-pane reports that it did not type the text, want it to")
	}
	select {
	case got := <-calls:
		if want := (wakeCall{server: "work", pane: "%4", text: "continue"}); got != want {
			t.Fatalf("WakePane got %+v, want %+v", got, want)
		}
	default:
		t.Fatal("wake-pane did not call WakePane")
	}
}

// TestAgentWakePaneWithoutWakerRefused answers a wake-pane Work with an agent that has no WakePane. The agent refuses the op,
// so the Result fails with the agent's message and reports no wake.
func TestAgentWakePaneWithoutWakerRefused(t *testing.T) {
	rig := newAnswerRig(t, AgentConfig{})
	work := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_WakePane{WakePane: &fleetv1.WakePane{
		Server: "work", Pane: "%4", Text: "continue",
	}}}

	got := rig.answer(t, work)
	wantCode(t, got, CodeFailed)
	if !strings.Contains(got.GetDetail(), "agent wakes no panes") {
		t.Fatalf("wake-pane with no waker: detail = %q, want the agent's message", got.GetDetail())
	}
	if got.GetWakePane().GetWoke() {
		t.Fatal("wake-pane with no waker reports that it typed the text")
	}
}
