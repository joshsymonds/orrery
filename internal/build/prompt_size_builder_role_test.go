package build

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// assertPromptSizeRole fails the test unless start carries role want, the name of the builder that wrote its prompt. It
// logs the role start carries, so a passing run shows it.
func assertPromptSizeRole(t *testing.T, start enginehost.StepStart, want string) {
	t.Helper()
	t.Logf("start carries role %q", start.Role)
	if start.Role != want {
		t.Errorf("start Role = %q, want %q", start.Role, want)
	}
}

// TestPromptSizeBuilderRoleImplementer: the implementer start carries the role implementer.
func TestPromptSizeBuilderRoleImplementer(t *testing.T) {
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
	assertPromptSizeRole(t, onlyStart(t, steps), "implementer")
}

// TestPromptSizeBuilderRoleReviewGate: the task reviewer start carries the role review-gate.
func TestPromptSizeBuilderRoleReviewGate(t *testing.T) {
	t.Parallel()
	setup := newStartSetup(t)
	setup.epic.ReviewGates = []string{"review"}
	setup.epic.Reviewers = []reviewers.Reviewer{agentReviewer("review")}
	revision := buildCommit(t, setup.epic.Repository)
	task := reviewTask(setup.base, revision, 0)
	id := StepID(setup.epic.ID, task.Seq, StageReview, task.Build.Attempt, task.Build.Rerun, 0, 0)
	steps := &startSteps{}
	if _, err := startRunner(setup, steps, &startEvidence{}).startStep(
		context.Background(), setup.epic, View{Task: task},
		Action{Kind: ActStartStep, Unit: StageReview, ID: id},
	); err != nil {
		t.Fatalf("startStep(review) = %v, want nil", err)
	}
	assertPromptSizeRole(t, onlyStart(t, steps), "review-gate")
}

// TestPromptSizeBuilderRoleDesignJudge: the design judge start carries the role design-judge.
func TestPromptSizeBuilderRoleDesignJudge(t *testing.T) {
	t.Parallel()
	setup := newStartSetup(t)
	view := designView(nil)
	id := StepID(setup.epic.ID, view.Task.Seq, StageDesign, view.Task.Build.Attempt, view.Task.Build.Rerun, 0, 0)
	steps := &startSteps{}
	if _, err := startRunner(setup, steps, &startEvidence{}).startStep(
		context.Background(), setup.epic, view,
		Action{Kind: ActStartStep, Unit: StageDesign, ID: id},
	); err != nil {
		t.Fatalf("startStep(design) = %v, want nil", err)
	}
	assertPromptSizeRole(t, onlyStart(t, steps), "design-judge")
}

// TestPromptSizeBuilderRoleOrchestrator: the orchestrator start carries the role orchestrator. The request fixture's
// last start is that orchestrator step.
func TestPromptSizeBuilderRoleOrchestrator(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	assertPromptSizeRole(t, f.lastStart(), "orchestrator")
}

// TestPromptSizeBuilderRoleReproJudge: the reproduction judge start carries the role task-repro-judge.
func TestPromptSizeBuilderRoleReproJudge(t *testing.T) {
	t.Parallel()
	setup := newStartSetup(t)
	revision := buildCommit(t, setup.epic.Repository)
	task := startTask(setup.base)
	task.Build = store.TaskBuild{Stage: StageGreen, Base: setup.base, Revision: revision, Attempt: 1}
	task.Evidence.Judge = "the judge"
	task.Evidence.Conclusion = "the thing holds"
	id := reproJudgeID(setup.epic.ID, task.Seq, task.Build, 0)
	steps := &startSteps{}
	if _, err := startRunner(setup, steps, &startEvidence{}).startStep(
		context.Background(), setup.epic, View{Task: task, Repro: &store.NodeCheck{}},
		Action{Kind: ActStartStep, Unit: unitReproJudge, ID: id},
	); err != nil {
		t.Fatalf("startStep(reproduction judge) = %v, want nil", err)
	}
	assertPromptSizeRole(t, onlyStart(t, steps), "task-repro-judge")
}

// TestPromptSizeBuilderRoleExceptionalRuling: the ruling start on an exceptional run carries the role
// exceptional-ruling.
func TestPromptSizeBuilderRoleExceptionalRuling(t *testing.T) {
	t.Parallel()
	fx := newExcFixture(t)
	epic := excEpic()
	task := epic.Tasks[0]
	if _, err := fx.runner.startRuling(
		context.Background(), epic, &task, excRun(excAllChoices()...), excAllChoices(),
	); err != nil {
		t.Fatalf("startRuling = %v, want nil", err)
	}
	select {
	case start := <-fx.steps.starts:
		assertPromptSizeRole(t, start, "exceptional-ruling")
	default:
		t.Fatal("startRuling started no step")
	}
}

// TestPromptSizeBuilderRoleTaskVerifier: the finding verifier start carries the role task-verifier.
func TestPromptSizeBuilderRoleTaskVerifier(t *testing.T) {
	t.Parallel()
	setup := newStartSetup(t)
	revision := buildCommit(t, setup.epic.Repository)
	task := startFindingTask(setup.base, revision)
	id := StepID(setup.epic.ID, task.Seq, StageVerify, 1, 0, 0, 1)
	steps := &startSteps{}
	if _, err := startRunner(setup, steps, &startEvidence{}).startStep(
		context.Background(), setup.epic, View{Task: task},
		Action{Kind: ActStartStep, Unit: StageVerify, ID: id},
	); err != nil {
		t.Fatalf("startStep(verify) = %v, want nil", err)
	}
	assertPromptSizeRole(t, onlyStart(t, steps), "task-verifier")
}
