package enginehost

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/releasestep"
)

// choiceRun returns a run of the choice tests that is marked past its failure point, on epic-a's repository, running
// command, with no task.
func choiceRun(grant string, command []string) grants.BoardRun {
	return grants.BoardRun{
		Grant: grant, Epic: "epic-a", Ref: "step-9", Project: "/repos/epic-a", Repository: "/repos/epic-a",
		Workspace: "/repos/epic-a", Kind: grants.KindStepGate, Command: command,
		Since: wardenTestTime().Add(-9 * time.Minute), Normal: 4 * time.Minute, NormalRuns: 12,
		Point: 8 * time.Minute, Disaster: 24 * time.Minute, Machine: "m1", Mark: grants.MarkFailure,
	}
}

// wakeExceptionalRun wakes box for the exceptional runs named, each of which has passed its failure point, and waits
// for the warden's steps to end.
func wakeExceptionalRun(t *testing.T, w *Warden, named ...string) {
	t.Helper()
	runs := make([]grants.WokenRun, 0, len(named))
	for _, grant := range named {
		runs = append(runs, grants.WokenRun{Grant: grant, For: grants.WakeForFailure})
	}
	w.Wake(t.Context(), exceptionalWakeOf(
		"exceptional run on box: "+strings.Join(named, ", ")+" passed its failure point", runs...))
	w.drives.Wait()
}

// wakeCheck wakes box for a check, waits for the step it starts to end, and returns the steps started so far.
func wakeCheck(t *testing.T, w *Warden, f *wardenTestFakes) []StepStart {
	t.Helper()
	w.Wake(t.Context(), wardenTestWake(grants.WakeCheck, "check on box: asked for after 2m0s"))
	w.drives.Wait()
	return f.steps.stepStarts()
}

// expectLastOutcome wakes box for a check whose step waits, and checks that the step's prompt holds outcome as the last
// step's decision.
func expectLastOutcome(t *testing.T, w *Warden, f *wardenTestFakes, outcome string) {
	t.Helper()
	f.steps.queue(wardenDoneRow(exceptionalWaitReturn))
	started := wakeCheck(t, w, f)
	if len(started) != 2 {
		t.Fatalf("%d steps started, want 2", len(started))
	}
	if want := "Your last step decided: " + outcome + "\n"; !strings.Contains(started[1].Prompt, want) {
		t.Errorf("next step's prompt lacks %q:\n%s", want, started[1].Prompt)
	}
}

// TestExceptionalRunChoicesWardenLetRun checks a let_run of a marked run with no task: the broker is asked to look at
// the run again after the delay the choice names, nothing is stopped, and the outcome is what the next step is told.
func TestExceptionalRunChoicesWardenLetRun(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	f.broker.running = []grants.BoardRun{choiceRun("g-warden", []string{"go", "test", "./..."})}
	letRun := `{"status":"done","choice":"let_run","run":"g-warden","nextCheckSeconds":120,` +
		`"reason":"the run is still making progress"}`
	f.steps.queue(wardenDoneRow(letRun))
	wakeExceptionalRun(t, w, "g-warden")

	started := f.steps.stepStarts()
	if len(started) != 1 {
		t.Fatalf("%d steps started, want 1", len(started))
	}
	checkWardenStart(t, started[0], letRun)
	want := []wardenLookAgain{{grant: "g-warden", after: 2 * time.Minute}}
	if got := f.broker.looked(); !reflect.DeepEqual(got, want) {
		t.Errorf("looks = %+v, want %+v", got, want)
	}
	if got := f.broker.stopped(); len(got) != 0 {
		t.Errorf("runs stopped = %+v, want none", got)
	}
	expectLastOutcome(t, w, f, "let_run: g-warden looked at again in 2m0s")
}

// TestExceptionalRunChoicesWardenRerun checks a rerun of a marked run with no task: the broker stops the run with the
// reason and no host, nothing is looked at again, and the outcome is what the next step is told.
func TestExceptionalRunChoicesWardenRerun(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	f.broker.running = []grants.BoardRun{choiceRun("g-warden", []string{"go", "test", "./..."})}
	rerun := `{"status":"done","choice":"rerun","run":"g-warden","reason":"the run hung on a lock the host holds"}`
	f.steps.queue(wardenDoneRow(rerun))
	wakeExceptionalRun(t, w, "g-warden")

	started := f.steps.stepStarts()
	if len(started) != 1 {
		t.Fatalf("%d steps started, want 1", len(started))
	}
	checkWardenStart(t, started[0], rerun)
	want := []grants.RunStop{{Grant: "g-warden", Reason: "the run hung on a lock the host holds"}}
	if got := f.broker.stopped(); !reflect.DeepEqual(got, want) {
		t.Errorf("runs stopped = %+v, want %+v", got, want)
	}
	if got := f.broker.looked(); len(got) != 0 {
		t.Errorf("looks = %+v, want none", got)
	}
	expectLastOutcome(t, w, f, "rerun: g-warden stopped to rerun")
}

// TestExceptionalRunChoicesWardenMove checks a move of a marked run with no task to another host: the broker stops
// the run with that host and the reason. The return check refuses the run's own host and a host nothing resolves, and
// the outcome is what the next step is told.
func TestExceptionalRunChoicesWardenMove(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	f.broker.running = []grants.BoardRun{choiceRun("g-warden", []string{"go", "test", "./..."})}
	move := `{"status":"done","choice":"move","run":"g-warden","host":"other",` +
		`"reason":"box has no memory left for this run"}`
	f.steps.queue(wardenDoneRow(move))
	wakeExceptionalRun(t, w, "g-warden")

	started := f.steps.stepStarts()
	if len(started) != 1 {
		t.Fatalf("%d steps started, want 1", len(started))
	}
	checkWardenStart(t, started[0], move)
	want := []grants.RunStop{{Grant: "g-warden", Host: "other", Reason: "box has no memory left for this run"}}
	if got := f.broker.stopped(); !reflect.DeepEqual(got, want) {
		t.Errorf("runs stopped = %+v, want %+v", got, want)
	}
	check := started[0].ReturnCheck
	for _, refused := range []struct{ name, host, want string }{
		{name: "the run's own host", host: "box", want: "move names host box, which is the run's own host"},
		{name: "an unknown host", host: "elsewhere", want: "move names host elsewhere, which orreryd does not resolve"},
	} {
		result := `{"status":"done","choice":"move","run":"g-warden","host":"` + refused.host + `","reason":"r"}`
		if failures := check(t.Context(), json.RawMessage(result)); !slices.Contains(failures, refused.want) {
			t.Errorf("return check of a move to %s = %v, want %q", refused.name, failures, refused.want)
		}
	}
	expectLastOutcome(t, w, f, "move: g-warden stopped to rerun on other")
}

// TestExceptionalRunChoicesReleaseStepOnlyLetRunOrRerun checks that a release step's run offers let_run and rerun and
// no move: the return check refuses a move of it, the broker is asked to look at it again, and then it is stopped to
// rerun.
func TestExceptionalRunChoicesReleaseStepOnlyLetRunOrRerun(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	f.broker.running = []grants.BoardRun{choiceRun("g-release",
		releasestep.Argv(releasestep.KindTag, releasestep.Params{}, "candidate-1", "title"))}
	letRun := `{"status":"done","choice":"let_run","run":"g-release","nextCheckSeconds":300,` +
		`"reason":"the tag push is still running"}`
	rerunRun := `{"status":"done","choice":"rerun","run":"g-release","reason":"the tag push hung"}`
	f.steps.queue(wardenDoneRow(letRun))
	wakeExceptionalRun(t, w, "g-release")

	started := f.steps.stepStarts()
	if len(started) != 1 {
		t.Fatalf("%d steps started, want 1", len(started))
	}
	checkWardenStart(t, started[0], letRun)
	if !strings.Contains(started[0].Prompt, "Choices it may take: let_run, rerun.") {
		t.Errorf("prompt does not offer let_run and rerun alone:\n%s", started[0].Prompt)
	}
	move := `{"status":"done","choice":"move","run":"g-release","host":"other","reason":"move it"}`
	want := "move is refused for run g-release, a release step, which runs on the controller"
	if failures := started[0].ReturnCheck(t.Context(), json.RawMessage(move)); !slices.Equal(failures, []string{want}) {
		t.Errorf("return check of a move of a release step = %v, want [%q]", failures, want)
	}

	f.steps.queue(wardenDoneRow(rerunRun))
	w.Wake(t.Context(), exceptionalWakeOf("exceptional run on box: g-release is due a look",
		grants.WokenRun{Grant: "g-release", For: grants.WakeForLook}))
	w.drives.Wait()
	started = f.steps.stepStarts()
	if len(started) != 2 {
		t.Fatalf("%d steps started, want 2", len(started))
	}
	checkWardenStart(t, started[1], rerunRun)
	if !strings.Contains(started[1].Prompt, "Your last step decided: let_run: g-release looked at again in 5m0s\n") {
		t.Errorf("second step's prompt lacks the let_run outcome:\n%s", started[1].Prompt)
	}
	looks := []wardenLookAgain{{grant: "g-release", after: 5 * time.Minute}}
	if got := f.broker.looked(); !reflect.DeepEqual(got, looks) {
		t.Errorf("looks = %+v, want %+v", got, looks)
	}
	stops := []grants.RunStop{{Grant: "g-release", Reason: "the tag push hung"}}
	if got := f.broker.stopped(); !reflect.DeepEqual(got, stops) {
		t.Errorf("runs stopped = %+v, want %+v", got, stops)
	}
}

// TestExceptionalRunChoicesWardenRefusesRunWithTask checks that the return check refuses each choice on a run that
// names a task, since the task's orchestrator rules on that run, and that the warden's own run is still ruled on by
// the warden.
func TestExceptionalRunChoicesWardenRefusesRunWithTask(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	taskRun := choiceRun("g-task", []string{"gradle", "test"})
	taskRun.Task = "T2"
	f.broker.running = []grants.BoardRun{choiceRun("g-warden", []string{"go", "test", "./..."}), taskRun}
	f.steps.queue(wardenDoneRow(exceptionalWaitReturn))
	wakeExceptionalRun(t, w, "g-warden", "g-task")

	if handed := f.tasks.handed(); len(handed) != 1 || handed[0].Run.Grant != "g-task" {
		t.Fatalf("runs handed to tasks = %d, want only g-task", len(handed))
	}
	started := f.steps.stepStarts()
	if len(started) != 1 {
		t.Fatalf("%d steps started, want 1", len(started))
	}
	check := started[0].ReturnCheck
	for _, result := range []string{
		`{"status":"done","choice":"let_run","run":"g-task","nextCheckSeconds":60,"reason":"r"}`,
		`{"status":"done","choice":"rerun","run":"g-task","reason":"r"}`,
		`{"status":"done","choice":"move","run":"g-task","host":"other","reason":"r"}`,
	} {
		want := "run g-task names task T2, so it is ruled by its task's orchestrator"
		if failures := check(t.Context(), json.RawMessage(result)); !slices.Contains(failures, want) {
			t.Errorf("return check of %s = %v, want a line with %q", result, failures, want)
		}
	}
	if failures := check(t.Context(), json.RawMessage(
		`{"status":"done","choice":"rerun","run":"g-warden","reason":"r"}`)); len(failures) != 0 {
		t.Errorf("return check refuses a rerun of the warden's own run: %v", failures)
	}
	if stopped := f.broker.stopped(); len(stopped) != 0 {
		t.Errorf("runs stopped = %+v, want none", stopped)
	}
}

// TestExceptionalRunChoicesReturnRefuses checks the faults the return check names for the three choices on a marked
// run: a run that is not on the board or not marked, a let_run with no delay, a move with no host, and a choice the
// list does not hold, against a rerun and a let_run that are sound.
func TestExceptionalRunChoicesReturnRefuses(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	unmarked := choiceRun("g-plain", []string{"make", "check"})
	unmarked.Mark = ""
	f.broker.running = []grants.BoardRun{choiceRun("g-warden", []string{"go", "test", "./..."}), unmarked}
	f.steps.queue(wardenDoneRow(exceptionalWaitReturn))
	wakeExceptionalRun(t, w, "g-warden")
	check := f.steps.stepStarts()[0].ReturnCheck
	tests := []struct {
		name   string
		result string
		want   string
	}{
		{
			name:   "rerun of a run not on the board",
			result: `{"status":"done","choice":"rerun","run":"g-missing","reason":"r"}`,
			want:   "run g-missing is not a marked run on host box",
		},
		{
			name:   "rerun of a run not marked",
			result: `{"status":"done","choice":"rerun","run":"g-plain","reason":"r"}`,
			want:   "run g-plain is not a marked run on host box",
		},
		{
			name:   "rerun names no run",
			result: `{"status":"done","choice":"rerun","reason":"r"}`,
			want:   "rerun names no run",
		},
		{
			name:   "let_run names no delay",
			result: `{"status":"done","choice":"let_run","run":"g-warden","reason":"r"}`,
			want:   "let_run gives no nextCheckSeconds above zero",
		},
		{
			name:   "move names no host",
			result: `{"status":"done","choice":"move","run":"g-warden","reason":"r"}`,
			want:   "move names no host",
		},
		{
			name:   "choice not among the eight",
			result: `{"status":"done","choice":"send_back","run":"g-warden","reason":"r"}`,
			want:   `choice "send_back" is not one of reorder, cancel, ask, wait, tell, report, let_run, rerun, move`,
		},
		{
			name:   "sound let_run is accepted",
			result: `{"status":"done","choice":"let_run","run":"g-warden","nextCheckSeconds":60,"reason":"r"}`,
		},
		{
			name:   "sound rerun is accepted",
			result: `{"status":"done","choice":"rerun","run":"g-warden","reason":"r"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			failures := check(t.Context(), json.RawMessage(tt.result))
			if tt.want == "" {
				if len(failures) != 0 {
					t.Errorf("return check refuses %s: %v", tt.result, failures)
				}
				return
			}
			if !slices.ContainsFunc(failures, func(line string) bool { return strings.Contains(line, tt.want) }) {
				t.Errorf("return check of %s = %v, want a line with %q", tt.result, failures, tt.want)
			}
		})
	}
}

// TestExceptionalRunChoicesRulingErrorIsOutcome checks that when the broker refuses a ruling, the refusal is the
// outcome the next step is told, for each of the three choices.
func TestExceptionalRunChoicesRulingErrorIsOutcome(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		result  string
		outcome string
	}{
		{
			name:    "let_run",
			result:  `{"status":"done","choice":"let_run","run":"g-warden","nextCheckSeconds":60,"reason":"r"}`,
			outcome: "let_run refused: grant g-warden: run not running",
		},
		{
			name:    "rerun",
			result:  `{"status":"done","choice":"rerun","run":"g-warden","reason":"r"}`,
			outcome: "rerun refused: grant g-warden: run not running",
		},
		{
			name:    "move",
			result:  `{"status":"done","choice":"move","run":"g-warden","host":"other","reason":"r"}`,
			outcome: "move refused: grant g-warden: run not running",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w, f := newWardenTest(t)
			f.broker.running = []grants.BoardRun{choiceRun("g-warden", []string{"go", "test", "./..."})}
			f.broker.refuse = errors.New("grant g-warden: run not running")
			f.steps.queue(wardenDoneRow(tt.result))
			wakeExceptionalRun(t, w, "g-warden")
			expectLastOutcome(t, w, f, tt.outcome)
		})
	}
}
