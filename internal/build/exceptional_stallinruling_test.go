package build

import (
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/grants"
)

// stallInRulingPrompt returns the prompt of the ruling on run for the test's epic and its task 3, offering every choice.
func stallInRulingPrompt(t *testing.T, run enginehost.ExceptionalRun) string {
	t.Helper()
	epic := excEpic()
	task := epic.Tasks[0]
	prompt, err := exceptionalPrompt(epic, &task, run, excAllChoices(), excNow())
	if err != nil {
		t.Fatalf("exceptionalPrompt = %v, want nil", err)
	}
	return prompt
}

// stallInRulingWoken returns excRun, a run for task 3 that its mark did not wake, woken by woken.
func stallInRulingWoken(woken ...grants.WokenRun) enginehost.ExceptionalRun {
	run := excRun(excAllChoices()...)
	run.Run.Mark = ""
	run.Woken = woken
	return run
}

// TestStallInRulingPromptNamesTheStall: a run woken by a stall has its Run section name the stall, the stall point and
// how many passing runs the point is read from.
func TestStallInRulingPromptNamesTheStall(t *testing.T) {
	t.Parallel()
	prompt := stallInRulingPrompt(t, stallInRulingWoken(grants.WokenRun{
		Grant: excGrant, For: grants.WakeForStall,
		Stall: 40 * time.Minute, StallPoint: 12 * time.Minute, StallPointRuns: 10,
	}))
	want := "Woken by: the stall of 40m0s, past the stall point of 12m0s, which is read from 10 passing runs"
	if !strings.Contains(prompt, want) {
		t.Errorf("prompt does not hold %q", want)
	}
}

// TestStallInRulingPromptNamesThePointItWokeAt: a run woken at its failure point or its disaster point names that point
// and its offset from the run's start.
func TestStallInRulingPromptNamesThePointItWokeAt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		wake grants.WakeFor
		want string
	}{
		{name: "failure point", wake: grants.WakeForFailure, want: "Woken by: the failure point, 4m0s after its start"},
		{name: "disaster point", wake: grants.WakeForDisaster, want: "Woken by: the disaster point, 25m0s after its start"},
	} {
		run := excRun(excAllChoices()...)
		run.Woken = []grants.WokenRun{{Grant: excGrant, For: tc.wake}}
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if prompt := stallInRulingPrompt(t, run); !strings.Contains(prompt, tc.want) {
				t.Errorf("prompt does not hold %q", tc.want)
			}
		})
	}
}

// TestStallInRulingPromptNamesTheDueLook: a run woken by a look an earlier ruling asked for names that look and when it
// fell due.
func TestStallInRulingPromptNamesTheDueLook(t *testing.T) {
	t.Parallel()
	prompt := stallInRulingPrompt(t, stallInRulingWoken(grants.WokenRun{
		Grant: excGrant, For: grants.WakeForLook, LookAt: time.Date(2026, 12, 6, 14, 58, 0, 0, time.UTC),
	}))
	want := "Woken by: the look an earlier ruling asked for, which fell due at 2026-12-06T14:58:00Z"
	if !strings.Contains(prompt, want) {
		t.Errorf("prompt does not hold %q", want)
	}
}

// TestStallInRulingPromptSaysNoneWhenNothingWokeIt: a run no wake named says None in its Woken by line.
func TestStallInRulingPromptSaysNoneWhenNothingWokeIt(t *testing.T) {
	t.Parallel()
	prompt := stallInRulingPrompt(t, stallInRulingWoken())
	if !strings.Contains(prompt, "Woken by: None.") {
		t.Errorf("prompt does not say the run was woken by None")
	}
}

// stallInRulingRoleBanned are the words no role text holds: the owner's words the owner did not give the role, and the
// names of the fleet's machines the tests use.
var stallInRulingRoleBanned = []string{
	"it should have woken immediately", "it shouldn't have let it continue", "vermissian", "gnomon", "orrery-gate",
}

// TestStallInRulingRoleTextWeighsPrioritiesAndDescribesAStall: the ruling's role text tells the ruling to weigh the owner's
// priorities first, says the code wakes and informs while the ruling decides, says what a stall is and when a run let go
// on is asked about again, and holds none of the banned words.
func TestStallInRulingRoleTextWeighsPrioritiesAndDescribesAStall(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		`Weigh the section "Your owner's priorities" first when the prompt has one`,
		"The code wakes and informs; the ruling decides.",
		"A stall is how long the run has gone with no progress.",
		"A stalled run whose processes sit idle is the usual sign of a hang",
		"A run let go on is asked about again at the look it names, at its next point, or at a longer stall.",
	} {
		if !strings.Contains(exceptionalRole, want) {
			t.Errorf("role text does not hold %q", want)
		}
	}
	for _, banned := range stallInRulingRoleBanned {
		if strings.Contains(exceptionalRole, banned) {
			t.Errorf("role text holds %q, which no role text holds", banned)
		}
	}
}
