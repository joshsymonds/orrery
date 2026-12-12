package enginehost

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
)

// stallInRulingWarden returns the exceptional run of a warden step on host box, read at a fixed time: a run that has no
// mark and no task, woken by woken, with its failure and disaster points set.
func stallInRulingWarden(woken ...grants.WokenRun) ExceptionalRun {
	at := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	return ExceptionalRun{
		Host: "box",
		Run: grants.BoardRun{
			Grant: "g-stall", Epic: "epic-a", Ref: "step-3", Kind: grants.KindStepGate,
			Command: []string{"go", "test", "./..."}, Since: at.Add(-50 * time.Minute),
			Point: 4 * time.Minute, Disaster: 25 * time.Minute, Normal: 2 * time.Minute, NormalRuns: 10,
		},
		Purpose: "kind step gate, epic epic-a, task none, ref step-3",
		Choices: []ExceptionalChoice{ExceptionalLetRun, ExceptionalRerun, ExceptionalMove},
		Woken:   woken,
	}
}

// stallInRulingText returns the exceptional text of a warden step that rules on runs, read at a fixed time.
func stallInRulingText(runs ...ExceptionalRun) string {
	return wardenExceptionalText(time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC), runs)
}

// TestStallInRulingWardenTextNamesTheStall: a run woken by a stall has its line name the stall, the stall point and how
// many passing runs the point is read from.
func TestStallInRulingWardenTextNamesTheStall(t *testing.T) {
	t.Parallel()
	text := stallInRulingText(stallInRulingWarden(grants.WokenRun{
		Grant: "g-stall", For: grants.WakeForStall,
		Stall: 40 * time.Minute, StallPoint: 12 * time.Minute, StallPointRuns: 10,
	}))
	for _, want := range []string{
		"- Grant g-stall, mark none: kind step gate, epic epic-a, task none, ref step-3.",
		"  Woken by: the stall of 40m0s, past the stall point of 12m0s, which is read from 10 passing runs.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("warden text does not hold %q:\n%s", want, text)
		}
	}
}

// TestStallInRulingWardenTextNamesThePointItWokeAt: a run woken at its failure point or its disaster point names that
// point and its offset from the run's start.
func TestStallInRulingWardenTextNamesThePointItWokeAt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		wake grants.WakeFor
		want string
	}{
		{name: "failure point", wake: grants.WakeForFailure, want: "  Woken by: the failure point, 4m0s after its start."},
		{name: "disaster point", wake: grants.WakeForDisaster, want: "  Woken by: the disaster point, 25m0s after its start."},
	} {
		run := stallInRulingWarden(grants.WokenRun{Grant: "g-stall", For: tc.wake})
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if text := stallInRulingText(run); !strings.Contains(text, tc.want) {
				t.Errorf("warden text does not hold %q:\n%s", tc.want, text)
			}
		})
	}
}

// TestStallInRulingWardenTextNamesTheDueLook: a run woken by a look an earlier ruling asked for names that look and when
// it fell due.
func TestStallInRulingWardenTextNamesTheDueLook(t *testing.T) {
	t.Parallel()
	text := stallInRulingText(stallInRulingWarden(grants.WokenRun{
		Grant: "g-stall", For: grants.WakeForLook, LookAt: time.Date(2026, 12, 11, 11, 55, 0, 0, time.UTC),
	}))
	want := "  Woken by: the look an earlier ruling asked for, which fell due at 2026-12-11T11:55:00Z."
	if !strings.Contains(text, want) {
		t.Errorf("warden text does not hold %q:\n%s", want, text)
	}
}

// TestStallInRulingWardenTextHeaderSaysWhyEachRunWoke: the header says each run was woken by a stall, a point or a due
// look, not that each passed an exceptional point, and a run no wake named says None.
func TestStallInRulingWardenTextHeaderSaysWhyEachRunWoke(t *testing.T) {
	t.Parallel()
	text := stallInRulingText(stallInRulingWarden())
	if !strings.Contains(text, "Exceptional runs you rule on (1): each was woken by a stall, a point or a due look") {
		t.Errorf("warden text header does not say why each run woke:\n%s", text)
	}
	if strings.Contains(text, "passed an exceptional point") {
		t.Errorf("warden text header says each run passed an exceptional point:\n%s", text)
	}
	if !strings.Contains(text, "  Woken by: None.") {
		t.Errorf("warden text does not say None for a run no wake named:\n%s", text)
	}
}

// stallInRulingRoleBanned are the words no role text holds: the owner's words the owner did not give the role, and the
// names of the fleet's machines the tests use.
var stallInRulingRoleBanned = []string{
	"it should have woken immediately", "it shouldn't have let it continue", "vermissian", "gnomon", "orrery-gate",
}

// TestStallInRulingRoleTextWeighsPrioritiesAndDescribesAStall: the warden's role text tells the step to weigh the owner's
// priorities first, says the code wakes and informs while the ruling decides, says what a stall is and when a run let go
// on is asked about again, and holds none of the banned words.
func TestStallInRulingRoleTextWeighsPrioritiesAndDescribesAStall(t *testing.T) {
	t.Parallel()
	role := fmt.Sprintf(wardenRole, "box")
	for _, want := range []string{
		`Weigh the section "Your owner's priorities" first when this prompt has one`,
		"The code wakes and informs; the ruling decides.",
		"A stall is how long a run has gone with no progress.",
		"A stalled run whose processes sit idle is the usual sign of a hang",
		"A run let go on is asked about again at the look it names, at its next point, or at a longer stall.",
	} {
		if !strings.Contains(role, want) {
			t.Errorf("warden role text does not hold %q", want)
		}
	}
	for _, banned := range stallInRulingRoleBanned {
		if strings.Contains(role, banned) {
			t.Errorf("warden role text holds %q, which no role text holds", banned)
		}
	}
}
