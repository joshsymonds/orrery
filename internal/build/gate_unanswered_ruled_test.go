package build

import (
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// TestGateUnansweredRuledPlannerPrompt checks that the planner of a task's run is told, in the Run section of its prompt,
// when the run's holder holds its lock and has not answered its re-attach, and since when. A run whose holder is attached
// names no such wait.
func TestGateUnansweredRuledPlannerPrompt(t *testing.T) {
	t.Parallel()
	since := excNow().Add(-6 * time.Minute)
	want := "Holder: holds its lock and has not answered its re-attach, since " + since.UTC().Format(time.RFC3339)

	fx := newExcFixture(t)
	run := excRun(excAllChoices()...)
	run.AttachWait = hostexec.AttachWait{Waiting: true, Since: since}
	start, err := fx.excRule(run, excDone(
		`{"choice":"let_run","reason":"its holder is still waiting","nextCheckSeconds":300}`,
	))
	if err != nil {
		t.Fatalf("Exceptional = %v, want nil", err)
	}
	runSection := planSection(t, start.Prompt, "Run", "History")
	if !strings.Contains(runSection, want) {
		t.Errorf("Run section lacks %q:\n%s", want, runSection)
	}

	attached := newExcFixture(t)
	start, err = attached.excRule(excRun(excAllChoices()...), excDone(
		`{"choice":"let_run","reason":"its output still moves on","nextCheckSeconds":300}`,
	))
	if err != nil {
		t.Fatalf("Exceptional = %v, want nil", err)
	}
	if runSection = planSection(t, start.Prompt, "Run", "History"); strings.Contains(runSection, "re-attach") {
		t.Errorf("Run section of an attached run names a re-attach:\n%s", runSection)
	}
}

// planSection returns the text of the prompt's section heading, up to the section heading next, which the planner writes
// as "## heading" lines (planner.WriteSection). It fails the test when either heading is missing.
func planSection(t *testing.T, prompt, heading, next string) string {
	t.Helper()
	start := strings.Index(prompt, "\n## "+heading+"\n")
	if start < 0 {
		t.Fatalf("prompt has no %s section:\n%s", heading, prompt)
	}
	rest := prompt[start+1:]
	end := strings.Index(rest, "\n## "+next+"\n")
	if end < 0 {
		t.Fatalf("prompt has no %s section after %s:\n%s", next, heading, prompt)
	}
	return rest[:end]
}
