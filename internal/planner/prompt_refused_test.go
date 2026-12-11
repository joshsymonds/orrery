package planner

import (
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestPromptRefusedPlannerTurnFailsWithTheRefusal ends a planner turn's step failed naming store.StepFaultPrompt, with
// an invented refusal as its reason: the turn fails, and its reason holds the step's refusal.
func TestPromptRefusedPlannerTurnFailsWithTheRefusal(t *testing.T) {
	t.Parallel()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	steps := newFakeSteps()
	steps.watchStore(s)
	var reads atomic.Int64
	runRunner(t, runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))
	waitForStarts(t, steps, 1)
	waitFor(t, &steps.changeNotice, "step-1 recorded on turn 1", func() bool { return stepOneOnTurnOne(t, s) })

	const refusal = "prompt is 300412 bytes; largest sections: known failures 120411, history 98002"
	steps.end("step-1", store.StepRow{End: "failed", Fault: store.StepFaultPrompt, Reason: refusal})
	waitFor(t, &steps.changeNotice, "turn 1 to fail", func() bool { return epicOf(t, s).Turns[0].State == "failed" })

	turn := epicOf(t, s).Turns[0]
	if !strings.Contains(turn.Reason, refusal) {
		t.Errorf("turn 1 reason = %q, want it to hold the step's refusal %q", turn.Reason, refusal)
	}
}
