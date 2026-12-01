package interpret

import (
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

// lanternStep is a release step that names the command kind, of an invented lantern: its check exits 0 once the lantern
// is lit, its run lights it, and each takes the candidate where its commit goes. on and limit are its parameters, which
// are left unset when they are empty or 0.
func lanternStep(on string, limit int64) store.EpicReleaseStep {
	return store.EpicReleaseStep{
		Step: "light the lantern", Target: "the lantern", Undo: "put the lantern out",
		Kind: releasestep.KindCommand,
		Params: releasestep.Params{
			Check: []string{"lantern-check", releasestep.CandidateSlot},
			Run:   []string{"lantern-run", releasestep.CandidateSlot},
			On:    on, Limit: limit,
		},
	}
}

// TestCommandStepKindStartsAtCandidate: a command step starts as a check at the candidate, running the argv its
// parameters name, within 1800 seconds when it names no limit and within the limit it names when it does.
func TestCommandStepKindStartsAtCandidate(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		limit int64
		want  int64
	}{
		{name: "default limit", limit: 0, want: 1800},
		{name: "named limit", limit: 90, want: 90},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			step := lanternStep("", tc.limit)
			w := newKindWorld(t, &recordingEnding{}, step)
			w.pass()
			candidate := runAt(t, w.s, releaseNodePath).Revision
			want := store.NodeCheck{
				ID:       w.stepID(1),
				Epic:     runEpic,
				Path:     releaseNodePath,
				Revision: candidate,
				Argv: releasestep.Argv(
					testOrrery, releasestep.KindCommand, step.Params, candidate, "Release the epic",
				),
				Limit: tc.want,
			}
			if !reflect.DeepEqual(w.fakes.checks.calls, []store.NodeCheck{want}) {
				t.Errorf("check starts = %+v, want the one check %+v", w.fakes.checks.calls, want)
			}
		})
	}
}

// TestCommandStepKindOnController: a command step runs on the controller's own host when it names the controller, and on
// the epic's host when it names no host.
func TestCommandStepKindOnController(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		on   string
		want bool
	}{
		{name: "the epic's host", on: "", want: false},
		{name: "the controller", on: releasestep.OnControllerValue, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newKindWorld(t, &recordingEnding{}, lanternStep(tc.on, 0))
			w.pass()
			if len(w.fakes.checks.calls) != 1 {
				t.Fatalf("check starts = %+v, want the one check of the command step", w.fakes.checks.calls)
			}
			if got := w.fakes.checks.calls[0].OnController; got != tc.want {
				t.Errorf("the command step's check OnController = %t, want %t", got, tc.want)
			}
		})
	}
}

// TestCommandStepKindPassesOnExitZero: a command step's check that exits 0 records the step passed, with what the check
// wrote to its stdout as its evidence, its start as its head and no commits.
func TestCommandStepKindPassesOnExitZero(t *testing.T) {
	t.Parallel()
	w := newKindWorld(t, &recordingEnding{}, lanternStep("", 0))
	w.pass()
	candidate := runAt(t, w.s, releaseNodePath).Revision
	w.endCheck(w.stepID(1), 0, "the lantern is lit at "+candidate+"\n", "")
	w.pass()

	want := store.ReleaseRun{
		Part: store.ReleasePartStep, Position: 1, Attempt: runAt(t, w.s, releaseNodePath).Attempt,
		Step: lanternStep("", 0).Step, Start: candidate, Head: candidate, End: "done",
		Evidence: "the lantern is lit at " + candidate, Passed: true, At: runClock(),
	}
	if got := releaseRunsOf(w.flowOf(runEpic).Releases, store.ReleasePartStep); !reflect.DeepEqual(
		got, []store.ReleaseRun{want},
	) {
		t.Errorf("step runs = %+v, want the one passed run %+v", got, want)
	}
}

// TestCommandStepKindStopNamesExitAndOutput: a command step whose check exits nonzero stops the release, and its reason
// names the exit, then the newest lines the check wrote to its stdout and to its stderr.
func TestCommandStepKindStopNamesExitAndOutput(t *testing.T) {
	t.Parallel()
	w := newKindWorld(t, &recordingEnding{}, pushMainStep(), lanternStep("", 0))
	w.pass()
	candidate := runAt(t, w.s, releaseNodePath).Revision
	w.endCheck(w.stepID(1), 0, "origin's main contains "+candidate+"\n", "")
	w.pass()
	w.endCheck(w.stepID(2), 1, "the lantern is not lit\n", "run refused: no oil\n")
	w.pass()
	w.pass()

	want := "the step exited 1\nstdout:\nthe lantern is not lit\nstderr:\nrun refused: no oil"
	runs := releaseRunsOf(w.flowOf(runEpic).Releases, store.ReleasePartStep)
	if len(runs) != 2 || runs[1].Passed || runs[1].Reason != want || runs[1].End != "failed" {
		t.Errorf("step runs = %+v, want the second failed with reason %q", runs, want)
	}
	if phase := w.flowOf(runEpic).Epic.Phase; phase != store.PhaseStopped {
		t.Errorf("epic phase = %q, want stopped at the failed step", phase)
	}
}

// TestCommandStepKindStopNamesLimitAndCommand: a command step whose check runs past its named limit stops the release,
// and its reason names the limit, the command the check ran, which holds the step's check and its run, and the newest
// lines the check wrote to its stdout.
func TestCommandStepKindStopNamesLimitAndCommand(t *testing.T) {
	t.Parallel()
	step := lanternStep("", 90)
	w := newKindWorld(t, &recordingEnding{}, pushMainStep(), step)
	w.pass()
	candidate := runAt(t, w.s, releaseNodePath).Revision
	w.endCheck(w.stepID(1), 0, "origin's main contains "+candidate+"\n", "")
	w.pass()
	end := store.NodeCheckEnd{Exit: -1, TimedOut: true, Stdout: "the lantern is being lit\n"}
	if err := w.s.EndNodeCheck(w.t.Context(), w.stepID(2), end, runClock()); err != nil {
		w.t.Fatalf("end check %s: %v", w.stepID(2), err)
	}
	w.pass()
	w.pass()

	argv := releasestep.Argv(testOrrery, releasestep.KindCommand, step.Params, candidate, "Release the epic")
	want := "the step ran past its limit of 90s\ncommand: " + strings.Join(argv, " ") +
		"\nstdout:\nthe lantern is being lit"
	runs := releaseRunsOf(w.flowOf(runEpic).Releases, store.ReleasePartStep)
	if len(runs) != 2 || runs[1].Passed || runs[1].Reason != want || runs[1].End != "failed" {
		t.Errorf("step runs = %+v, want the second failed with reason %q", runs, want)
	}
	if phase := w.flowOf(runEpic).Epic.Phase; phase != store.PhaseStopped {
		t.Errorf("epic phase = %q, want stopped at the step that ran past its limit", phase)
	}
}
