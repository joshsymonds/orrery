package interpret

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestPromptSizeBuilderRoleReleaseIntegrator: the round of the release integrator carries the role release-integrator.
func TestPromptSizeBuilderRoleReleaseIntegrator(t *testing.T) {
	t.Parallel()
	w := newConflictWorld(t)
	w.runner.getenv = integratorRoles(t)
	w.pass()

	if got := w.started(w.integratorID()).Role; got != "release-integrator" {
		t.Errorf("integrator role = %q, want release-integrator", got)
	}
}

// TestPromptSizeBuilderRoleReleaseStep: a release step that runs as a writing step carries the role release-step.
func TestPromptSizeBuilderRoleReleaseStep(t *testing.T) {
	t.Parallel()
	w := newReleaseWorld(t, &recordingEnding{})
	mergeRemote(t, w.repo)
	nodeEpicBranch(t, w.repo, "epic.txt")
	w.createEpic(runEpic, store.PhaseClean, tagStep())
	w.pass()

	if got := w.started(w.stepID(1)).Role; got != "release-step" {
		t.Errorf("release step role = %q, want release-step", got)
	}
}

// TestPromptSizeBuilderRoleReleaseJudge: the release judge, started once the release's steps have passed, carries the
// role release-judge.
func TestPromptSizeBuilderRoleReleaseJudge(t *testing.T) {
	t.Parallel()
	w := newReleaseWorld(t, &recordingEnding{})
	mergeRemote(t, w.repo)
	nodeEpicBranch(t, w.repo, "epic.txt")
	w.createEpic(runEpic, store.PhaseClean, tagStep())
	w.pass()
	w.finishStep(1, "tagged main")
	w.pass()

	if got := w.started(w.judgeID()).Role; got != "release-judge" {
		t.Errorf("judge role = %q, want release-judge", got)
	}
}

// TestPromptSizeBuilderRoleEpicReproJudge: the judge of a reproduction that exits 0 carries the role epic-repro-judge.
func TestPromptSizeBuilderRoleEpicReproJudge(t *testing.T) {
	t.Parallel()
	w, _ := toBuiltJudge(t)
	if len(w.fakes.steps.calls) != 1 {
		t.Fatalf("steps started = %d, want the one judge", len(w.fakes.steps.calls))
	}
	if got := w.fakes.steps.calls[0].Role; got != "epic-repro-judge" {
		t.Errorf("judge role = %q, want epic-repro-judge", got)
	}
}
