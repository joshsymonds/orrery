package enginehost

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/releasestep"
)

// TestRulingStopWardenNodeCheckEndsRunStopped checks that a stop ruling on a marked node check with no task ends the
// check as stopped by a ruling: the broker is given an End stop with the reason and no rerun, nothing is looked at again,
// and the outcome is what the next step is told.
func TestRulingStopWardenNodeCheckEndsRunStopped(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	check := choiceRun("g-check", []string{"make", "lint"})
	check.Kind = grants.KindNodeCheck
	f.broker.running = []grants.BoardRun{check}
	const reason = "the check hung on a lock nothing releases"
	stop := `{"status":"done","choice":"stop","run":"g-check","reason":"` + reason + `"}`
	f.steps.queue(wardenDoneRow(stop))
	wakeExceptionalRun(t, w, "g-check")

	started := f.steps.stepStarts()
	if len(started) != 1 {
		t.Fatalf("%d steps started, want 1", len(started))
	}
	checkWardenStart(t, started[0], stop)
	if !strings.Contains(started[0].Prompt, "Choices it may take: let_run, rerun, move, stop.\n") {
		t.Errorf("prompt does not offer a node check its stop:\n%s", started[0].Prompt)
	}
	want := []grants.RunStop{{Grant: "g-check", End: true, Reason: reason}}
	if got := f.broker.stopped(); !reflect.DeepEqual(got, want) {
		t.Errorf("runs stopped = %+v, want %+v", got, want)
	}
	if got := f.broker.looked(); len(got) != 0 {
		t.Errorf("looks = %+v, want none", got)
	}
	expectLastOutcome(t, w, f, "stop: g-check ended as stopped by a ruling")
}

// TestRulingStopWardenRefusesCaptureStepGateAndReleaseStep checks that the return check refuses a stop of a marked
// capture, of a step gate and of a release step, each with its reason, and that nothing is stopped by a refused stop.
func TestRulingStopWardenRefusesCaptureStepGateAndReleaseStep(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	capture := choiceRun("g-cap", []string{"gradle", "test"})
	capture.Kind = grants.KindCapture
	gate := choiceRun("g-gate", []string{"go", "test", "./..."})
	release := choiceRun("g-release",
		releasestep.Argv(releasestep.KindTag, releasestep.Params{}, "candidate-1", "title"))
	f.broker.running = []grants.BoardRun{capture, gate, release}
	f.steps.queue(wardenDoneRow(exceptionalWaitReturn))
	wakeExceptionalRun(t, w, "g-cap", "g-gate", "g-release")

	started := f.steps.stepStarts()
	if len(started) != 1 {
		t.Fatalf("%d steps started, want 1", len(started))
	}
	check := started[0].ReturnCheck
	for _, refused := range []struct{ name, grant, want string }{
		{
			name: "capture", grant: "g-cap",
			want: "stop is for a command run or a node check, and run g-cap is a capture run",
		},
		{
			name: "step gate", grant: "g-gate",
			want: "stop is for a command run or a node check, and run g-gate is a step gate run",
		},
		{
			name: "release step", grant: "g-release",
			want: "stop is refused for run g-release, a release step, which may let_run or rerun",
		},
	} {
		result := `{"status":"done","choice":"stop","run":"` + refused.grant + `","reason":"r"}`
		if failures := check(t.Context(), json.RawMessage(result)); !slices.Equal(failures, []string{refused.want}) {
			t.Errorf("return check of a stop of a %s = %v, want [%q]", refused.name, failures, refused.want)
		}
	}
	if stopped := f.broker.stopped(); len(stopped) != 0 {
		t.Errorf("runs stopped = %+v, want none", stopped)
	}
}

// TestRulingStopWardenPromptDescribesStop checks that the warden's prompt says stop is for a run that is broken, whoever
// broke it, and not one only slow: it ends the run now and keeps its output, a node check ends as stopped by a ruling
// that its triage reads, an integrate's reproduction ends unjudged and its integrate goes on, and a command run ends
// stopped. Its stop choice names node checks too.
func TestRulingStopWardenPromptDescribesStop(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	f.broker.running = []grants.BoardRun{choiceRun("g-warden", []string{"go", "test", "./..."})}
	f.steps.queue(wardenDoneRow(exceptionalWaitReturn))
	wakeExceptionalRun(t, w, "g-warden")

	started := f.steps.stepStarts()
	if len(started) != 1 {
		t.Fatalf("%d steps started, want 1", len(started))
	}
	prompt := started[0].Prompt
	for _, want := range []string{
		"Stop is for a run that is broken, whoever broke it, and not for one that is only slow. A stop ends the run now and keeps\n" +
			"its output.",
		"A node check ends as stopped by a ruling, with the reason and its output, which its triage reads. An\n" +
			"integrate's reproduction ends unjudged, and its integrate goes on. A command run ends stopped.",
		"- stop: run, the grant of an exceptional command run or node check listed above, and reason.",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
}
