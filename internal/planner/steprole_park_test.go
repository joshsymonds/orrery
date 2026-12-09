package planner

import (
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/roles"
)

// TestStepRoleUnknownFreesTurnAndParksEpicWithErrorText: a planner step whose start fails with a role the role file
// does not define frees its turn and parks the epic with the start's error text, as a start that fails with an agent
// that does not resolve does. The error text names the defined roles. No step starts.
func TestStepRoleUnknownFreesTurnAndParksEpicWithErrorText(t *testing.T) {
	t.Parallel()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	steps := newFakeSteps()
	steps.watchStore(s)
	steps.startErr = fmt.Errorf(
		"role %q: %w; the role file defines: %s", "planner", roles.ErrNoRole, "implementer, planner",
	)
	var reads atomic.Int64
	runRunner(t, runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))

	want := "start planner step: " + steps.startErr.Error()
	waitFor(
		t,
		&steps.changeNotice,
		"the epic to be parked with the unknown role",
		func() bool { return epicOf(t, s).Parked == want },
	)
	epic := epicOf(t, s)
	if len(epic.Turns) != 1 || epic.Turns[0].State != "free" || epic.Turns[0].Reason != want {
		t.Errorf("turns = %+v, want one free turn with reason %q", epic.Turns, want)
	}
	if n := len(steps.started()); n != 0 {
		t.Errorf("steps started = %d, want 0", n)
	}
}
