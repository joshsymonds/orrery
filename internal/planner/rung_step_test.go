package planner

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestRungLineNamesTheStepItsFailureCameFrom: a rung that names the step its failure came from shows it after its
// moved_by, so the planner can read that step's checks whole, and a rung that names none shows no step.
func TestRungLineNamesTheStepItsFailureCameFrom(t *testing.T) {
	t.Parallel()
	stepped := store.TaskRung{
		Rung: 2, Kind: store.RungAttempt, MovedBy: store.MovedByUnit, Step: "s-implement-1",
		Cause: "checks_failed: gate: gate exited 1; stdout tail: ok\n[812 bytes cut]\nFAIL\texample.test/thing",
	}
	want := "  rung 2 attempt moved by unit from step s-implement-1: checks_failed: gate: gate exited 1; stdout tail: ok\n" +
		"[812 bytes cut]\nFAIL\texample.test/thing"
	if got := rungLine(stepped); got != want {
		t.Errorf("rungLine of a rung with a step =\n%q\nwant\n%q", got, want)
	}
	plain := store.TaskRung{Rung: 2, Kind: store.RungAttempt, MovedBy: store.MovedByFailTask, Cause: "the planner said"}
	if got := rungLine(plain); got != "  rung 2 attempt moved by fail_task: the planner said" {
		t.Errorf("rungLine of a rung with no step = %q, want no step named", got)
	}
}

// TestSummaryNamesTheStepCheckReads: the reading section says a long failure keeps its leading lines and the end of the
// output it quotes, and names the commands that list a rung's step's checks and read one whole.
func TestSummaryNamesTheStepCheckReads(t *testing.T) {
	t.Parallel()
	section := readingSectionOf(t, summaryPartsPrompt(t))
	for _, want := range []string{
		"keeps its leading lines, up to the output it quotes, and the end of that output around a",
		"A rung names the step its failure came from",
		`step_status with {"id":"<step>"} lists them`,
		`step_check with {"id":"<step>","check":"<check>"} reads one`,
		"its before argument pages back",
		"its match argument keeps only the lines that hold its text",
		"`orrery tool step_status` or `orrery tool step_check` with that JSON on stdin",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("reading section does not say %q:\n%s", want, section)
		}
	}
}
