package build

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// stepRoleRunner returns a Runner over the feature read store whose role file, written as rolestest writes it, defines
// the implementer and verifier of every role file and each role named.
func stepRoleRunner(t *testing.T, names ...string) *Runner {
	t.Helper()
	config := t.TempDir()
	writeTestRoles(t, config, names...)
	getenv := func(name string) string {
		if name == "XDG_CONFIG_HOME" {
			return config
		}
		return ""
	}
	return New(Config{Store: featureReadStore{}, Getenv: getenv, StateDir: buildWorktreeRoot(t)})
}

// TestStepRoleImplementerStartsUnderItsRole: an implementer step starts under the name of the implementer role the role
// file defines.
func TestStepRoleImplementerStartsUnderItsRole(t *testing.T) {
	t.Parallel()
	setup := newStartSetup(t, readoptCommandGate("check"))
	task := startTask(setup.base)
	id := StepID(setup.epic.ID, task.Seq, StageImplement, task.Build.Attempt, task.Build.Rerun, 0, 0)
	steps := &startSteps{}
	if _, err := startRunner(setup, steps, &startEvidence{}).startStep(
		context.Background(), setup.epic, View{Task: task},
		Action{Kind: ActStartStep, Unit: StageImplement, ID: id},
	); err != nil {
		t.Fatalf("startStep(implement) = %v, want nil", err)
	}
	if got := onlyStart(t, steps).Agent; got != roleImplementer {
		t.Errorf("implementer step Agent = %q, want the implementer role %q", got, roleImplementer)
	}
}

// TestStepRoleAttemptStartsUnderAttemptRole: an orchestrator's own try starts under the attempt role when the role file
// defines one.
func TestStepRoleAttemptStartsUnderAttemptRole(t *testing.T) {
	t.Parallel()
	setup := orchAttemptSetup(t, roleAttempt)
	if got := orchAttemptStart(t, setup, 3, store.RungOrchestrator).Agent; got != roleAttempt {
		t.Errorf("orchestrator's try Agent = %q, want the attempt role %q", got, roleAttempt)
	}
}

// TestStepRoleAttemptFallsBackToImplementerWhenNoAttemptRole: an orchestrator's own try starts under the implementer
// role only when the role file has no attempt table.
func TestStepRoleAttemptFallsBackToImplementerWhenNoAttemptRole(t *testing.T) {
	t.Parallel()
	setup := orchAttemptSetup(t)
	if got := orchAttemptStart(t, setup, 3, store.RungOrchestrator).Agent; got != roleImplementer {
		t.Errorf("orchestrator's try Agent = %q, want the implementer role %q when there is no attempt table",
			got, roleImplementer)
	}
}

// TestStepRoleVerifierStartsUnderVerifierRole: a verifier step starts under the name of the verifier role the role file
// defines.
func TestStepRoleVerifierStartsUnderVerifierRole(t *testing.T) {
	t.Parallel()
	fx := newFeatureReadFixture(t)
	epic := fx.epic(fx.candidate)
	task := featureReadTask(epic, StageVerify, fx.taskOnCandidate)
	task.Reviews = []store.TaskReview{{Attempt: 1, Position: 0, Findings: []store.TaskFinding{featureReadFinding()}}}
	start, err := featureReadRunner(t).verifierStart(t.Context(), epic, View{Epic: epic.ID, Task: task}, "verify-3")
	if err != nil {
		t.Fatalf("verifierStart = %v, want nil", err)
	}
	if start.Agent != roleVerifier {
		t.Errorf("verifier step Agent = %q, want the verifier role %q", start.Agent, roleVerifier)
	}
}

// TestStepRoleOrchestratorStartsUnderOrchestratorRole: an orchestrator step starts under the name of the orchestrator
// role when the role file defines one.
func TestStepRoleOrchestratorStartsUnderOrchestratorRole(t *testing.T) {
	t.Parallel()
	fx := newFeatureReadFixture(t)
	epic := fx.epic(fx.candidate)
	view := View{Epic: epic.ID, Task: featureReadTask(epic, StageOrchestrate, fx.taskOnCandidate)}
	start, err := featureReadRunner(t).orchestratorStart(context.Background(), epic, view, "orchestrate-3")
	if err != nil {
		t.Fatalf("orchestratorStart = %v, want nil", err)
	}
	if start.Agent != roleOrchestrator {
		t.Errorf("orchestrator step Agent = %q, want the orchestrator role %q", start.Agent, roleOrchestrator)
	}
}

// TestStepRoleOrchestratorFallsBackToPlannerWhenNoOrchestratorRole: an orchestrator step starts under the planner role
// only when the role file has no orchestrator table.
func TestStepRoleOrchestratorFallsBackToPlannerWhenNoOrchestratorRole(t *testing.T) {
	t.Parallel()
	fx := newFeatureReadFixture(t)
	epic := fx.epic(fx.candidate)
	view := View{Epic: epic.ID, Task: featureReadTask(epic, StageOrchestrate, fx.taskOnCandidate)}
	start, err := stepRoleRunner(t, rolePlanner).orchestratorStart(context.Background(), epic, view, "orchestrate-3")
	if err != nil {
		t.Fatalf("orchestratorStart = %v, want nil", err)
	}
	if start.Agent != rolePlanner {
		t.Errorf("orchestrator step Agent = %q, want the planner role %q when there is no orchestrator table",
			start.Agent, rolePlanner)
	}
}

// TestStepRoleExceptionalRulingStartsUnderOrchestratorRole: the ruling on an exceptional run starts under the name of
// the orchestrator role when the role file defines one.
func TestStepRoleExceptionalRulingStartsUnderOrchestratorRole(t *testing.T) {
	t.Parallel()
	fx := newExcFixture(t)
	start, err := fx.excRule(excRun(excAllChoices()...), excDone(
		`{"choice":"let_run","reason":"its output still moves on","nextCheckSeconds":300}`,
	))
	if err != nil {
		t.Fatalf("Exceptional = %v, want nil", err)
	}
	if start.Agent != roleOrchestrator {
		t.Errorf("ruling step Agent = %q, want the orchestrator role %q", start.Agent, roleOrchestrator)
	}
}

// TestStepRoleExceptionalRulingFallsBackToPlannerWhenNoOrchestratorRole: the ruling on an exceptional run starts under
// the planner role only when the role file has no orchestrator table.
func TestStepRoleExceptionalRulingFallsBackToPlannerWhenNoOrchestratorRole(t *testing.T) {
	t.Parallel()
	fx := newExcFixtureRoles(t, rolePlanner)
	start, err := fx.excRule(excRun(excAllChoices()...), excDone(
		`{"choice":"let_run","reason":"its output still moves on","nextCheckSeconds":300}`,
	))
	if err != nil {
		t.Fatalf("Exceptional = %v, want nil", err)
	}
	if start.Agent != rolePlanner {
		t.Errorf("ruling step Agent = %q, want the planner role %q when there is no orchestrator table",
			start.Agent, rolePlanner)
	}
}
