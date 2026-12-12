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

// TestRulingStopChoicesOffersStop checks which exceptional runs a ruling offers stop: a run with a task and a node
// check with no task are offered let_run, rerun, move and stop; a release step is offered let_run and rerun alone; and
// a capture or a step gate with no task is offered let_run, rerun and move, with no stop.
func TestRulingStopChoicesOffersStop(t *testing.T) {
	t.Parallel()
	task := choiceRun("g-task", []string{"gradle", "test"})
	task.Task = "T2"
	nodeCheck := choiceRun("g-check", []string{"make", "test"})
	nodeCheck.Kind = grants.KindNodeCheck
	release := choiceRun("g-release",
		releasestep.Argv(releasestep.KindTag, releasestep.Params{}, "candidate-1", "title"))
	capture := choiceRun("g-cap", []string{"gradle", "test"})
	capture.Kind = grants.KindCapture
	stepGate := choiceRun("g-gate", []string{"go", "test", "./..."})

	withStop := []ExceptionalChoice{ExceptionalLetRun, ExceptionalRerun, ExceptionalMove, ExceptionalStop}
	noStop := []ExceptionalChoice{ExceptionalLetRun, ExceptionalRerun, ExceptionalMove}
	for _, tc := range []struct {
		name string
		run  grants.BoardRun
		want []ExceptionalChoice
	}{
		{name: "a run with a task", run: task, want: withStop},
		{name: "a node check with no task", run: nodeCheck, want: withStop},
		{name: "a release step", run: release, want: []ExceptionalChoice{ExceptionalLetRun, ExceptionalRerun}},
		{name: "a capture with no task", run: capture, want: noStop},
		{name: "a step gate with no task", run: stepGate, want: noStop},
	} {
		if got := exceptionalChoices(tc.run); !slices.Equal(got, tc.want) {
			t.Errorf("choices of %s = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestRulingStopChoicesWardenStopEndsNodeCheck checks that the warden offers a node check with no task stop, accepts a
// stop of it, and ends its grant as stopped by a ruling with the reason: the broker ends the grant with no rerun, and
// the warden's next step is told the outcome.
func TestRulingStopChoicesWardenStopEndsNodeCheck(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	check := choiceRun("g-check", []string{"make", "test"})
	check.Kind = grants.KindNodeCheck
	check.Ref = "check-1"
	f.broker.running = []grants.BoardRun{check}
	const reason = "the check hangs on a lock nothing releases"
	stop := `{"status":"done","choice":"stop","run":"g-check","reason":"` + reason + `"}`
	f.steps.queue(wardenDoneRow(stop))
	wakeExceptionalRun(t, w, "g-check")

	started := f.steps.stepStarts()
	if len(started) != 1 {
		t.Fatalf("%d steps started, want 1", len(started))
	}
	if !strings.Contains(started[0].Prompt, "Choices it may take: let_run, rerun, move, stop.\n") {
		t.Errorf("prompt does not offer a node check let_run, rerun, move and stop:\n%s", started[0].Prompt)
	}
	want := []grants.RunStop{{Grant: "g-check", End: true, Reason: reason}}
	if got := f.broker.stopped(); !reflect.DeepEqual(got, want) {
		t.Errorf("runs stopped = %+v, want %+v: a stop ends the node check's grant with no rerun", got, want)
	}
	if failures := started[0].ReturnCheck(t.Context(), json.RawMessage(stop)); len(failures) != 0 {
		t.Errorf("return check refuses a stop of a node check: %v", failures)
	}
	expectLastOutcome(t, w, f, "stop: node check run g-check ended as stopped by a ruling")
}
