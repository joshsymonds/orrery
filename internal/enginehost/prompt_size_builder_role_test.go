package enginehost

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/grants"
)

// TestPromptSizeBuilderRoleGathererStartNamesEvidenceGatherer wakes an epic with a waiting brief over the gatherer's
// fake steps, and checks the gatherer step names the evidence-gatherer role.
func TestPromptSizeBuilderRoleGathererStartNamesEvidenceGatherer(t *testing.T) {
	t.Parallel()
	start := gathererTestStarted(t, gathererTestRoles)
	if start.Role != "evidence-gatherer" {
		t.Fatalf("gatherer step role = %q, want evidence-gatherer", start.Role)
	}
}

// TestPromptSizeBuilderRoleJudgeStartNamesEvidenceJudge builds the judge start of a run and checks the start names the
// evidence-judge role.
func TestPromptSizeBuilderRoleJudgeStartNamesEvidenceJudge(t *testing.T) {
	t.Parallel()
	start := judgeStart(judgeTestRun(), "/repo", "judge the run")
	if start.Role != "evidence-judge" {
		t.Fatalf("judge step role = %q, want evidence-judge", start.Role)
	}
}

// TestPromptSizeBuilderRoleWardenStartNamesWarden wakes a warden over its fake steps, and checks the step it starts
// names the warden role.
func TestPromptSizeBuilderRoleWardenStartNamesWarden(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	f.steps.queue(wardenDoneRow(`{"status":"done","choice":"wait","reason":"settling"}`))
	w.Wake(t.Context(), wardenTestWake(grants.WakeNothingRuns, "nothing runs on box: request req-1 waits"))
	w.drives.Wait()
	started := f.steps.stepStarts()
	if len(started) != 1 {
		t.Fatalf("warden started %d steps, want 1", len(started))
	}
	if started[0].Role != "warden" {
		t.Fatalf("warden step role = %q, want warden", started[0].Role)
	}
}
