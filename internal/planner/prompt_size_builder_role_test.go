package planner

import (
	"sync/atomic"
	"testing"
)

// TestPromptSizeBuilderRolePlannerStartNamesPlanner runs a pass over a claimed trigger, so the planner starts its turn's
// step, and checks the start the builder made names the planner role.
func TestPromptSizeBuilderRolePlannerStartNamesPlanner(t *testing.T) {
	t.Parallel()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	steps := newFakeSteps()
	steps.watchStore(s)
	var reads atomic.Int64
	runRunner(t, runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))
	waitForStarts(t, steps, 1)

	if got := steps.started()[0].Role; got != "planner" {
		t.Fatalf("planner step role = %q, want planner", got)
	}
}
