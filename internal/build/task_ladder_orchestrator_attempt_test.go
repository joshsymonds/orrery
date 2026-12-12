package build

import (
	"context"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// The roles the rung 3 tests define, each the name of the agent its steps run under.
const (
	orchAttemptImplementer  = "implementer"
	orchAttemptAttempt      = "attempt"
	orchAttemptOrchestrator = "orchestrator"
	orchAttemptPlanner      = "planner"
)

// orchAttemptSetup returns newStartSetup's setup with its role file rewritten to the implementer and verifier of
// newStartSetup and the roles named, as the orchestrator pass tests write their role files.
func orchAttemptSetup(t *testing.T, names ...string) startSetup {
	t.Helper()
	setup := newStartSetup(t, readoptCommandGate("check"))
	writeTestRoles(t, setup.getenv("XDG_CONFIG_HOME"), names...)
	return setup
}

// orchAttemptStart starts the implement step of startTask on try attempt, stored under kind, and returns the one start it
// recorded.
func orchAttemptStart(t *testing.T, setup startSetup, attempt int64, kind, profile string) enginehost.StepStart {
	t.Helper()
	task := startTask(setup.base)
	task.Writer = profile
	task.Build.Attempt = attempt
	task.Rungs = []store.TaskRung{{Rung: attempt, Kind: kind}}
	id := StepID(setup.epic.ID, task.Seq, StageImplement, attempt, task.Build.Rerun, 0, 0)
	steps := &startSteps{}
	if _, err := startRunner(setup, steps, &startEvidence{}).startStep(
		context.Background(), setup.epic, View{Task: task},
		Action{Kind: ActStartStep, Unit: StageImplement, ID: id},
	); err != nil {
		t.Fatalf("startStep(implement) at attempt %d = %v, want nil", attempt, err)
	}
	return onlyStart(t, steps)
}

func TestRungThreeWritesRunsSelectedWriter(t *testing.T) {
	t.Parallel()
	setup := orchAttemptSetup(t, recoveryProfile, orchAttemptAttempt, orchAttemptOrchestrator, orchAttemptPlanner)
	for _, attempt := range []int64{1, 2, 4, 5} {
		if got := orchAttemptStart(t, setup, attempt, store.RungAttempt, "").Agent; got != orchAttemptImplementer {
			t.Errorf("attempt %d start Agent = %q, want the implementer's agent %q",
				attempt, got, orchAttemptImplementer)
		}
	}
	if got := orchAttemptStart(t, setup, 3, store.RungAttempt, "").Agent; got != orchAttemptImplementer {
		t.Errorf(
			"attempt 3 stored as an attempt start Agent = %q, want the implementer's agent %q: the stored writer decides",
			got,
			orchAttemptImplementer,
		)
	}
	start := orchAttemptStart(t, setup, 3, store.RungOrchestrator, recoveryProfile)
	if start.Agent != recoveryProfile {
		t.Errorf("attempt 3 start Agent = %q, want the selected writer %q", start.Agent, recoveryProfile)
	}
	task := startTask(setup.base)
	if !slices.Equal(start.Owned, task.Files) {
		t.Errorf("attempt 3 start Owned = %v, want the task's files %v", start.Owned, task.Files)
	}
	if start.CommandGate == nil || start.CommandGate.Name != task.Gate {
		t.Errorf("attempt 3 start CommandGate = %+v, want the task's gate %s", start.CommandGate, task.Gate)
	}
	if want := ImplementWorktree(
		setup.stateDir,
		setup.epic.ID,
		store.ChangeTask{Seq: task.Seq},
	); start.Workspace != want {
		t.Errorf("attempt 3 start Workspace = %s, want the task's implement worktree %s", start.Workspace, want)
	}
}

func TestRungThreeWritesFallsBackToImplementer(t *testing.T) {
	t.Parallel()
	setup := orchAttemptSetup(t, orchAttemptOrchestrator, orchAttemptPlanner)
	if got := orchAttemptStart(t, setup, 3, store.RungOrchestrator, "").Agent; got != orchAttemptImplementer {
		t.Errorf("attempt 3 start Agent = %q, want the implementer's agent %q when the role file has no attempt key",
			got, orchAttemptImplementer)
	}
}

func TestRungThreeWritesNeverResolvesOrchestratorOrPlanner(t *testing.T) {
	t.Parallel()
	setup := orchAttemptSetup(t, orchAttemptOrchestrator, orchAttemptPlanner)
	if got := orchAttemptStart(t, setup, 3, store.RungOrchestrator, "").Agent; got != orchAttemptImplementer {
		t.Errorf("attempt 3 start Agent = %q, want the implementer's agent %q, never the orchestrator's or planner's",
			got, orchAttemptImplementer)
	}
}
