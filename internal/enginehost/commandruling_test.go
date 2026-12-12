package enginehost

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// commandRulingRun returns a run of the command ruling tests: a marked command run granted as grant, whose ref is
// ref, that runs argv, with no task.
func commandRulingRun(grant, ref string, argv []string) grants.BoardRun {
	run := choiceRun(grant, argv)
	run.Kind = grants.KindCommand
	run.Ref = ref
	return run
}

// TestCommandRunAdmissionRulingOffersLetRunAndStop checks that a ruling on a marked command run offers exactly let_run
// and stop: the prompt names those two, the return check refuses a rerun or a move of the run, and accepts a let_run
// and a stop.
func TestCommandRunAdmissionRulingOffersLetRunAndStop(t *testing.T) {
	t.Parallel()
	run := commandRulingRun("g-cmd", "c1", []string{"make", "check"})
	want := []ExceptionalChoice{ExceptionalLetRun, ExceptionalStop}
	if got := exceptionalChoices(run); !slices.Equal(got, want) {
		t.Errorf("choices of a command run = %v, want %v", got, want)
	}
	w, f := newWardenTest(t)
	f.broker.running = []grants.BoardRun{run}
	f.steps.queue(wardenDoneRow(exceptionalWaitReturn))
	wakeExceptionalRun(t, w, "g-cmd")

	started := f.steps.stepStarts()
	if len(started) != 1 {
		t.Fatalf("%d steps started, want 1", len(started))
	}
	if !strings.Contains(started[0].Prompt, "Choices it may take: let_run, stop.\n") {
		t.Errorf("prompt does not offer let_run and stop alone:\n%s", started[0].Prompt)
	}
	check := started[0].ReturnCheck
	for _, refused := range []struct{ choice, result string }{
		{choice: "rerun", result: `{"status":"done","choice":"rerun","run":"g-cmd","reason":"r"}`},
		{choice: "move", result: `{"status":"done","choice":"move","run":"g-cmd","host":"other","reason":"r"}`},
	} {
		want := refused.choice + " is not offered for command run g-cmd, which may let_run or stop"
		if failures := check(t.Context(), json.RawMessage(refused.result)); !slices.Equal(failures, []string{want}) {
			t.Errorf("return check of a %s of a command run = %v, want [%q]", refused.choice, failures, want)
		}
	}
	for _, sound := range []string{
		`{"status":"done","choice":"let_run","run":"g-cmd","nextCheckSeconds":60,"reason":"r"}`,
		`{"status":"done","choice":"stop","run":"g-cmd","reason":"the run hung"}`,
	} {
		if failures := check(t.Context(), json.RawMessage(sound)); len(failures) != 0 {
			t.Errorf("return check refuses %s: %v", sound, failures)
		}
	}
}

// TestCommandRunAdmissionRulingStopEndsRunStopped checks that a stop ruling on a running command run calls its command
// runs with the run's ref and the ruling's reason, so the run ends stopped with that reason, and the step is told the
// outcome.
func TestCommandRunAdmissionRulingStopEndsRunStopped(t *testing.T) {
	t.Parallel()
	fixture := newCommandFixture(t, &placePools{}, "")
	// The child reads a FIFO nothing writes to, so it runs until the warden's stop ends it.
	argv := []string{"/bin/sh", "-c", `read line < "$0"`, lostFifo(t)}
	run := fixture.add(argv, argv, t.TempDir(), "")
	done := fixture.launchAsync(run)
	if running := fixture.next(); running.ev.Running == nil {
		t.Fatalf("first event = %+v, want running", running.ev)
	}

	const reason = "the run hung on a FIFO nothing writes"
	w, f := newWardenTest(t)
	w.cfg.Commands = fixture.runs
	f.broker.running = []grants.BoardRun{commandRulingRun("g-cmd", commandRunID(run.ID), argv)}
	stop := `{"status":"done","choice":"stop","run":"g-cmd","reason":"` + reason + `"}`
	f.steps.queue(wardenDoneRow(stop))
	wakeExceptionalRun(t, w, "g-cmd")
	if err := <-done; err != nil {
		t.Fatalf("launch: %v", err)
	}

	got := fixture.stored(run)
	if got.State != store.CommandEnded || got.End.State != commandStopped || got.End.Reason != reason {
		t.Errorf("stored run = state %s end %+v, want ended stopped with %q", got.State, got.End, reason)
	}
	started := f.steps.stepStarts()
	if len(started) != 1 {
		t.Fatalf("%d steps started, want 1", len(started))
	}
	checkWardenStart(t, started[0], stop)
	expectLastOutcome(t, w, f, "stop: run g-cmd ended as stopped, command run "+commandRunID(run.ID))
}

// TestCommandRunAdmissionRulingStopWithoutCommandsRefused checks that a warden with no command runs to stop refuses a
// stop ruling and says so to its next step, and that it ends nothing.
func TestCommandRunAdmissionRulingStopWithoutCommandsRefused(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	f.broker.running = []grants.BoardRun{commandRulingRun("g-cmd", "c1", []string{"make", "check"})}
	stop := `{"status":"done","choice":"stop","run":"g-cmd","reason":"the run hung"}`
	f.steps.queue(wardenDoneRow(stop))
	wakeExceptionalRun(t, w, "g-cmd")
	expectLastOutcome(t, w, f, "stop refused: no command runs to stop g-cmd with")
}

// TestCommandRunAdmissionRulingCaptureChoicesUnchanged checks that a marked capture still offers let_run, rerun and
// move, the return check refuses a stop of it, which is for a command run or a node check, and accepts a sound rerun.
func TestCommandRunAdmissionRulingCaptureChoicesUnchanged(t *testing.T) {
	t.Parallel()
	capture := choiceRun("g-cap", []string{"gradle", "test"})
	capture.Kind = grants.KindCapture
	capture.Ref = "cap-1"
	want := []ExceptionalChoice{ExceptionalLetRun, ExceptionalRerun, ExceptionalMove}
	if got := exceptionalChoices(capture); !slices.Equal(got, want) {
		t.Errorf("choices of a capture = %v, want %v", got, want)
	}
	w, f := newWardenTest(t)
	f.broker.running = []grants.BoardRun{capture}
	f.steps.queue(wardenDoneRow(exceptionalWaitReturn))
	wakeExceptionalRun(t, w, "g-cap")

	started := f.steps.stepStarts()
	if len(started) != 1 {
		t.Fatalf("%d steps started, want 1", len(started))
	}
	if !strings.Contains(started[0].Prompt, "Choices it may take: let_run, rerun, move.\n") {
		t.Errorf("prompt does not offer a capture its let_run, rerun and move:\n%s", started[0].Prompt)
	}
	check := started[0].ReturnCheck
	stop := `{"status":"done","choice":"stop","run":"g-cap","reason":"r"}`
	wantFailure := "stop is for a command run or a node check, and run g-cap is a capture run"
	if failures := check(t.Context(), json.RawMessage(stop)); !slices.Equal(failures, []string{wantFailure}) {
		t.Errorf("return check of a stop of a capture = %v, want [%q]", failures, wantFailure)
	}
	rerun := `{"status":"done","choice":"rerun","run":"g-cap","reason":"r"}`
	if failures := check(t.Context(), json.RawMessage(rerun)); len(failures) != 0 {
		t.Errorf("return check refuses a rerun of a capture: %v", failures)
	}
}
