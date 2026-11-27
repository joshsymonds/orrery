package build

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// envEnded is the time the environment tests' runs ended at.
func envEnded() time.Time {
	return time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
}

// envRun returns an evidence run of phase at rerun of attempt of task 3 of decideEpic, ended with exit and kept with the
// not-captured reason notCaptured. A run that exited store.EnvironmentExit is kept with store.NotCapturedEnvironment.
func envRun(phase string, attempt, rerun int64, exit int, notCaptured string) *store.EvidenceRun {
	return &store.EvidenceRun{
		ID: RunID(decideEpic, 3, phase, attempt, rerun), Phase: phase, Ended: envEnded(), State: "ended",
		Exit: exit, NotCaptured: notCaptured,
	}
}

// envExited returns envRun of a run that exited store.EnvironmentExit, whose stderr log has the hash stderr.
func envExited(phase string, attempt, rerun int64, stderr string) *store.EvidenceRun {
	run := envRun(phase, attempt, rerun, store.EnvironmentExit, store.NotCapturedEnvironment)
	run.StderrHash = stderr
	return run
}

// noSlotStderr is the stderr of a capture whose gate found no slot.
const noSlotStderr = "gate-remote: starting\ngate-remote: cannot hold a slot; the run ends without a slot (exit 75)\n"

// TestDecideRedEnvironmentExit: a red run that exits store.EnvironmentExit reruns the unit however many runs came
// before while it fails otherwise than the run before it, and one that repeats the run before it, with the same stderr,
// parks the task for the planner with that fact and the stderr's tail. A run that holds at the base moves to
// implement, and any other exit is decided at once.
func TestDecideRedEnvironmentExit(t *testing.T) {
	t.Parallel()
	capture := evidence.Item{Kind: evidence.KindCapture, Capture: []string{"scripts/check"}}
	red := store.TaskBuild{Stage: StageRed, Base: decideBranch}
	withRerun := func(rerun int64) store.TaskBuild {
		build := red
		build.Rerun = rerun
		return build
	}
	parked := withRerun(5)
	parked.Held = HeldParked
	implement := store.TaskBuild{
		Stage: StageImplement, Base: decideBranch, Attempt: 1, RedRun: RunID(decideEpic, 3, StageRed, 0, 1),
	}
	holds := envRun(StageRed, 0, 1, 1, "")
	holds.Verdict = evidence.VerdictFails
	holds.Passed = true
	exitOne := envRun(StageRed, 0, 0, 1, "")
	exitOne.Verdict = evidence.VerdictFails
	exitOne.Passed = true
	reason := "T3 red capture scripts/check exited 75, its gate's word that its environment failed it, as the run " +
		"before it did at the same commit with the same stderr, so nothing changed between the runs and it was not " +
		"run again; its stderr ends:\n" + strings.TrimSpace(noSlotStderr)
	runDecideCases(t, Decide, []decideCase{
		{
			name: "exit 75 on the first run reruns the unit",
			view: View{Epic: decideEpic, Task: store.EpicTask{Seq: 3, Build: red, Evidence: capture},
				Run: envExited(StageRed, 0, 0, "slot")},
			want: Action{Kind: ActMove, Next: withRerun(1)},
		},
		{
			name: "a sixth exit 75 that differs from the fifth reruns the unit",
			view: View{Epic: decideEpic, Task: store.EpicTask{Seq: 3, Build: withRerun(5), Evidence: capture},
				Run: envExited(StageRed, 0, 5, "slot"), Before: envExited(StageRed, 0, 4, "box")},
			want: Action{Kind: ActMove, Next: withRerun(6)},
		},
		{
			name: "exit 75 after a run that did not exit 75 reruns the unit",
			view: View{Epic: decideEpic, Task: store.EpicTask{Seq: 3, Build: withRerun(2), Evidence: capture},
				Run: envExited(StageRed, 0, 2, "slot"), Before: exitOne},
			want: Action{Kind: ActMove, Next: withRerun(3)},
		},
		{
			name: "exit 75 as the run before it did parks for the planner with the stderr tail",
			view: View{Epic: decideEpic, Task: store.EpicTask{Seq: 3, Build: withRerun(5), Evidence: capture},
				Run: envExited(StageRed, 0, 5, "slot"), Before: envExited(StageRed, 0, 4, "slot"),
				Stderr: noSlotStderr},
			want: Action{Kind: ActPark, Next: parked, Reason: reason},
		},
		{
			name: "a rerun that holds at the base passes into implement",
			view: View{Epic: decideEpic, Task: store.EpicTask{Seq: 3, Build: withRerun(1), Evidence: capture},
				Run: holds, Before: envExited(StageRed, 0, 0, "slot")},
			want: Action{Kind: ActMove, Next: implement},
		},
		{
			name: "exit 1 at the base moves to implement at once",
			view: View{Epic: decideEpic, Task: store.EpicTask{Seq: 3, Build: red, Evidence: capture}, Run: exitOne},
			want: Action{Kind: ActMove, Next: store.TaskBuild{
				Stage: StageImplement, Base: decideBranch, Attempt: 1, RedRun: RunID(decideEpic, 3, StageRed, 0, 0),
			}},
		},
		{
			name: "a red capture not captured for another reason is a note and red moves on",
			view: View{Epic: decideEpic, Task: store.EpicTask{Seq: 3, Build: red, Evidence: capture},
				Run: envRun(StageRed, 0, 0, 0, "the runner has no display")},
			want: Action{
				Kind: ActMove,
				Next: store.TaskBuild{
					Stage:   StageImplement,
					Base:    decideBranch,
					Attempt: 1,
					RedRun:  RunID(decideEpic, 3, StageRed, 0, 0),
				},
				Notes: []string{"T3 red: not captured: the runner has no display"},
				Tells: []string{"T3 red: not captured: the runner has no display"},
			},
		},
	})
}

// TestDecideGreenEnvironmentExit: a green run that exits store.EnvironmentExit reruns the unit at its commit while it
// fails otherwise than the run before it, a passing rerun goes on to review, one that repeats the run before it parks
// the task for the planner, and exit 1 spends the attempt at once.
func TestDecideGreenEnvironmentExit(t *testing.T) {
	t.Parallel()
	capture := evidence.Item{Kind: evidence.KindCapture, Capture: []string{"scripts/check"}}
	green := store.TaskBuild{Stage: StageGreen, Base: "base", Attempt: 1, Revision: "rev", RedRun: "red-run"}
	withRerun := func(rerun int64) store.TaskBuild {
		build := green
		build.Rerun = rerun
		return build
	}
	parked := withRerun(3)
	parked.Held = HeldParked
	review := store.TaskBuild{
		Stage: StageReview, Base: "base", Attempt: 1, Revision: "rev", RedRun: "red-run",
		GreenRun: RunID(decideEpic, 3, StageGreen, 1, 1),
	}
	reason := "T3 green capture scripts/check exited 75, its gate's word that its environment failed it, as the run " +
		"before it did at the same commit with the same stderr, so nothing changed between the runs and it was not " +
		"run again"
	passing := envRun(StageGreen, 1, 1, 0, "")
	passing.Verdict = evidence.VerdictHolds
	passing.Passed = true
	failing := envRun(StageGreen, 1, 0, 1, "")
	failing.Verdict = evidence.VerdictFails
	runDecideCases(t, Decide, []decideCase{
		{
			name: "exit 75 on the first run reruns the unit",
			view: View{Epic: decideEpic, Task: store.EpicTask{Seq: 3, Build: green, Evidence: capture},
				Run: envExited(StageGreen, 1, 0, "slot")},
			want: Action{Kind: ActMove, Next: withRerun(1)},
		},
		{
			name: "a fourth exit 75 that differs from the third reruns the unit",
			view: View{Epic: decideEpic, Task: store.EpicTask{Seq: 3, Build: withRerun(3), Evidence: capture},
				Run: envExited(StageGreen, 1, 3, "box"), Before: envExited(StageGreen, 1, 2, "slot")},
			want: Action{Kind: ActMove, Next: withRerun(4)},
		},
		{
			name: "exit 75 as the run before it did parks for the planner",
			view: View{Epic: decideEpic, Task: store.EpicTask{Seq: 3, Build: withRerun(3), Evidence: capture},
				Run: envExited(StageGreen, 1, 3, "slot"), Before: envExited(StageGreen, 1, 2, "slot")},
			want: Action{Kind: ActPark, Next: parked, Reason: reason},
		},
		{
			name: "a passing rerun goes on to review",
			view: View{Epic: decideEpic, Task: store.EpicTask{Seq: 3, Build: withRerun(1), Evidence: capture},
				Run: passing, Before: envExited(StageGreen, 1, 0, "slot")},
			want: Action{Kind: ActMove, Next: review},
		},
		{
			name: "exit 1 spends the first attempt at once",
			view: View{Epic: decideEpic, Task: store.EpicTask{Seq: 3, Build: green, Evidence: capture}, Run: failing},
			want: Action{Kind: ActFail, Reason: "green not met: exit 1, verdict fails"},
		},
	})
}

// TestDecideReproductionEnvironmentExit: a reproduction of a test item's green unit that exits store.EnvironmentExit
// without timing out reruns the unit while it fails otherwise than the reproduction before it, one that repeats it
// parks the task for the planner with its stderr's tail, a reproduction that exits 1 starts the green run, and a
// timeout is decided as before.
func TestDecideReproductionEnvironmentExit(t *testing.T) {
	t.Parallel()
	item := evidence.Item{
		Kind: evidence.KindTest, Capture: []string{"scripts/check"}, Tests: []string{"feature_test.go"},
	}
	green := store.TaskBuild{Stage: StageGreen, Base: reproBase, Attempt: 1, Revision: reproRevision, RedRun: "red-run"}
	withRerun := func(rerun int64) store.TaskBuild {
		build := green
		build.Rerun = rerun
		return build
	}
	parked := withRerun(4)
	parked.Held = HeldParked
	repro := func(rerun int64, exit int, timedOut bool, stderr string) *store.NodeCheck {
		return &store.NodeCheck{
			ID: RunID(decideEpic, 3, unitRepro, 1, rerun), State: store.NodeEnded, Revision: reproRevision,
			Exit: exit, TimedOut: timedOut, Stderr: stderr,
		}
	}
	startGreen := func(rerun int64) Action {
		return Action{
			Kind: ActStartRun, Phase: StageGreen, Revision: reproRevision,
			ID: RunID(decideEpic, 3, StageGreen, 1, rerun),
		}
	}
	reason := "T3 reproduction scripts/check exited 75, its gate's word that its environment failed it, as the run " +
		"before it did at the same commit with the same stderr, so nothing changed between the runs and it was not " +
		"run again; its stderr ends:\n" + strings.TrimSpace(noSlotStderr)
	runDecideCases(t, Decide, []decideCase{
		{
			name: "exit 75 on the first reproduction reruns the unit",
			view: View{Epic: decideEpic, Task: store.EpicTask{Seq: 3, Build: green, Evidence: item},
				Repro: repro(0, store.EnvironmentExit, false, noSlotStderr)},
			want: Action{Kind: ActMove, Next: withRerun(1)},
		},
		{
			name: "a fifth exit 75 that differs from the fourth reruns the unit",
			view: View{Epic: decideEpic, Task: store.EpicTask{Seq: 3, Build: withRerun(4), Evidence: item},
				Repro:       repro(4, store.EnvironmentExit, false, noSlotStderr),
				ReproBefore: repro(3, store.EnvironmentExit, false, "box gone")},
			want: Action{Kind: ActMove, Next: withRerun(5)},
		},
		{
			name: "exit 75 as the reproduction before it did parks for the planner with its stderr tail",
			view: View{Epic: decideEpic, Task: store.EpicTask{Seq: 3, Build: withRerun(4), Evidence: item},
				Repro:       repro(4, store.EnvironmentExit, false, noSlotStderr),
				ReproBefore: repro(3, store.EnvironmentExit, false, noSlotStderr)},
			want: Action{Kind: ActPark, Next: parked, Reason: reason},
		},
		{
			name: "a reproduction that exits 1 on its rerun starts the green run on that rerun",
			view: View{Epic: decideEpic, Task: store.EpicTask{Seq: 3, Build: withRerun(1), Evidence: item},
				Repro: repro(1, 1, false, ""), ReproBefore: repro(0, store.EnvironmentExit, false, noSlotStderr)},
			want: startGreen(1),
		},
		{
			name: "exit 1 on the first reproduction starts the green run at once",
			view: View{Epic: decideEpic, Task: store.EpicTask{Seq: 3, Build: green, Evidence: item},
				Repro: repro(0, 1, false, "")},
			want: startGreen(0),
		},
		{
			name: "exit 75 that timed out is decided as before",
			view: View{Epic: decideEpic, Task: store.EpicTask{Seq: 3, Build: green, Evidence: item},
				Repro: repro(0, store.EnvironmentExit, true, "")},
			want: startGreen(0),
		},
	})
}

// TestStderrTail: a park reason quotes the newest stderrTailMax bytes of a stderr, from the start of a line.
func TestStderrTail(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("old line\n", 100) + "the last line\n"
	got := stderrTail(long)
	if len(got) > stderrTailMax || !strings.HasSuffix(got, "the last line") || !strings.HasPrefix(got, "old line") {
		t.Errorf("stderrTail() = %q, want whole newest lines within %d bytes", got, stderrTailMax)
	}
	if got := stderrTail("  short\n"); got != "short" {
		t.Errorf("stderrTail(short) = %q, want it whole and trimmed", got)
	}
}

// envRunID returns the derived id of the evidence run of phase for attempt and rerun of task 1 of passEpic.
func envRunID(phase string, attempt, rerun int64) string {
	return RunID(passEpic, 1, phase, attempt, rerun)
}

// addEnvironmentCapture stores evidence run id of phase at revision as a capture that exited store.EnvironmentExit,
// whose stderr log has the hash stderr. It is added first when the runner did not start it, and ends uncaptured and
// unjudged, as the engine leaves it.
func (f *passFixture) addEnvironmentCapture(id, phase, revision, stderr string) {
	f.t.Helper()
	at := passClock()
	_, err := f.store.EvidenceRun(f.ctx, id)
	switch {
	case errors.Is(err, store.ErrNoEvidenceRun):
		if err = f.store.AddEvidenceRun(f.ctx, store.EvidenceRun{
			ID: id, Epic: passEpic, Item: "T1", Revision: revision, Phase: phase, Source: evidence.SourceCaptured,
			Spec: f.task().Evidence, Created: at,
		}); err != nil {
			f.t.Fatalf("AddEvidenceRun: %v", err)
		}
	case err != nil:
		f.t.Fatalf("EvidenceRun: %v", err)
	}
	if err := f.store.RecordEvidenceCapture(f.ctx, id, store.EvidenceCapture{
		Exit: store.EnvironmentExit, NotCaptured: store.NotCapturedEnvironment, StderrHash: stderr, At: at,
	}); err != nil {
		f.t.Fatalf("RecordEvidenceCapture: %v", err)
	}
}

// TestPassRedEnvironmentExitRerunsUnderNewID covers R2 for the red capture through a pass: an exit 75 of the red run
// moves the build to its next rerun, and the pass starts the red run under that rerun's own id.
func TestPassRedEnvironmentExitRerunsUnderNewID(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.pass()
	f.addEnvironmentCapture(envRunID(StageRed, 0, 0), evidence.PhaseRed, f.base, "slot")
	f.pass()
	build := f.task().Build
	if build.Stage != StageRed || build.Rerun != 1 {
		t.Fatalf("build = %+v, want red at rerun 1", build)
	}
	want := passRun{id: envRunID(StageRed, 0, 1), epic: passEpic, seq: 1, revision: f.base, phase: evidence.PhaseRed}
	if got := f.lastRun(); got != want {
		t.Errorf("last evidence run = %+v, want %+v", got, want)
	}
}

// TestPassRedEnvironmentExitPassOnRerunGoesOn covers R2 for the red capture through passes: a rerun that holds at the
// base moves the build to implement, as a red run that did not exit 75 does.
func TestPassRedEnvironmentExitPassOnRerunGoesOn(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.pass()
	f.addEnvironmentCapture(envRunID(StageRed, 0, 0), evidence.PhaseRed, f.base, "slot")
	f.pass()
	f.addRun(envRunID(StageRed, 0, 1), evidence.PhaseRed, f.base, 1, evidence.VerdictFails)
	f.pass()
	build := f.task().Build
	if build.Stage != StageImplement || build.Attempt != 1 || build.RedRun != envRunID(StageRed, 0, 1) {
		t.Errorf("build = %+v, want implement at attempt 1 with the rerun as its red run", build)
	}
}

// TestPassRedEnvironmentExitRerunsPastThree: the stored runs carry no count, so a runner that starts afresh with three
// exits of 75 stored, each with its own stderr, reruns the red unit a fourth time.
func TestPassRedEnvironmentExitRerunsPastThree(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.setBuild(store.TaskBuild{Stage: StageRed, Base: f.base, Rerun: 2})
	for rerun, stderr := range []string{"slot", "box", "slot"} {
		f.addEnvironmentCapture(envRunID(StageRed, 0, int64(rerun)), evidence.PhaseRed, f.base, stderr)
	}
	restarted := New(Config{
		Store: f.store, Steps: f.steps, Evidence: f.evidence, Getenv: f.getenv, StateDir: f.stateDir, Now: passClock,
	})
	restarted.pass(f.ctx)
	restarted.pass(f.ctx)
	if build := f.task().Build; build.Held != "" || build.Rerun != 3 {
		t.Errorf("build = %+v, want red at rerun 3, not held", build)
	}
	want := passRun{id: envRunID(StageRed, 0, 3), epic: passEpic, seq: 1, revision: f.base, phase: evidence.PhaseRed}
	if got := f.lastRun(); got != want {
		t.Errorf("last evidence run = %+v, want the fourth red run %+v", got, want)
	}
	if parked := f.epic().Parked; parked != "" {
		t.Errorf("epic parked for %q, want it running", parked)
	}
}

// TestPassRedEnvironmentExitRepeatedWakesThePlanner: a red run that exits 75 with the same stderr as the run before it
// parks the task as a planner park, which wakes the planner and opens no question for the owner, with a reason that
// says nothing changed and quotes the stderr's tail.
func TestPassRedEnvironmentExitRepeatedWakesThePlanner(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.setBuild(store.TaskBuild{Stage: StageRed, Base: f.base, Rerun: 1})
	for rerun := range int64(2) {
		f.addEnvironmentCapture(envRunID(StageRed, 0, rerun), evidence.PhaseRed, f.base, "slot")
	}
	f.evidence.stderr = map[string]string{envRunID(StageRed, 0, 1): noSlotStderr}
	f.pass()
	build := f.task().Build
	if build.Held != HeldParked || build.Rerun != 1 {
		t.Errorf("build = %+v, want parked at rerun 1", build)
	}
	if len(f.evidence.runs) != 0 {
		t.Errorf("evidence runs started = %d, want none once handed to the planner", len(f.evidence.runs))
	}
	epic := f.epic()
	if epic.ParkClass != store.ParkClassTask || epic.ParkClass.OpensQuestion() {
		t.Errorf("park class = %q, want the planner's %q", epic.ParkClass, store.ParkClassTask)
	}
	for _, want := range []string{"red capture", "nothing changed between the runs", "the run ends without a slot"} {
		if !strings.Contains(epic.Parked, want) {
			t.Errorf("epic parked for %q, want it to say %q", epic.Parked, want)
		}
	}
}

// TestPassGreenEnvironmentExitRerunsAndPassGoesOn covers R2 for the green capture through passes: an exit 75 reruns the
// green run under its own id, and a passing rerun goes on to review.
func TestPassGreenEnvironmentExitRerunsAndPassGoesOn(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t, "review")
	f.setBuild(store.TaskBuild{Stage: StageGreen, Base: f.base, Attempt: 1, Revision: f.base})
	f.addEnvironmentCapture(envRunID(StageGreen, 1, 0), evidence.PhaseGreen, f.base, "slot")
	f.pass()
	want := passRun{
		id: envRunID(StageGreen, 1, 1), epic: passEpic, seq: 1, revision: f.base, phase: evidence.PhaseGreen,
	}
	if got := f.lastRun(); got != want {
		t.Fatalf("last evidence run = %+v, want the green rerun %+v", got, want)
	}
	f.addRun(envRunID(StageGreen, 1, 1), evidence.PhaseGreen, f.base, 0, evidence.VerdictHolds)
	f.pass()
	build := f.task().Build
	if build.Stage != StageReview || build.GreenRun != envRunID(StageGreen, 1, 1) {
		t.Errorf("build = %+v, want review with the rerun as the green run", build)
	}
}

// endLastReproduction ends the reproduction check the runner started last with exit and stderr, as the engine does when
// the capture exits. It fails the test when the runner started no reproduction.
func endLastReproduction(t *testing.T, f *passFixture, checks *reproChecks, exit int, stderr string) {
	t.Helper()
	if len(checks.runs) == 0 {
		t.Fatal("no reproduction check was started")
	}
	id := checks.runs[len(checks.runs)-1].ID
	if err := f.store.EndNodeCheck(f.ctx, id, store.NodeCheckEnd{Exit: exit, Stderr: stderr}, passClock()); err != nil {
		t.Fatalf("EndNodeCheck: %v", err)
	}
}

// TestGreenReproductionEnvironmentExitRerunsUnderNewID covers R2 for the reproduction through passes: an exit 75 reruns
// the unit, the rerun's reproduction runs under its own id, and its exit 1 starts the green run on that rerun.
func TestGreenReproductionEnvironmentExitRerunsUnderNewID(t *testing.T) {
	t.Parallel()
	f, checks := newReproFixture(t)
	commit := toReproGreen(f)
	endLastReproduction(t, f, checks, store.EnvironmentExit, noSlotStderr)
	f.pass()
	if build := f.task().Build; build.Stage != StageGreen || build.Rerun != 1 {
		t.Fatalf("build = %+v, want green at rerun 1", build)
	}
	if got, want := checks.runs[len(checks.runs)-1].ID, RunID(passEpic, 1, unitRepro, 1, 1); got != want {
		t.Fatalf("reproduction rerun id = %s, want %s", got, want)
	}
	endLastReproduction(t, f, checks, 1, "")
	f.pass()
	want := passRun{
		id: RunID(passEpic, 1, StageGreen, 1, 1), epic: passEpic, seq: 1, revision: commit, phase: StageGreen,
	}
	if got := f.lastRun(); got != want {
		t.Errorf("last evidence run = %+v, want the green run on the rerun %+v", got, want)
	}
}

// TestGreenReproductionEnvironmentExitHandsToThePlanner covers the reproduction through passes: exits of 75 that each
// differ from the one before them rerun the unit past three runs, and the first that repeats the one before it parks
// the task for the planner with its stderr's tail.
func TestGreenReproductionEnvironmentExitHandsToThePlanner(t *testing.T) {
	t.Parallel()
	f, checks := newReproFixture(t)
	toReproGreen(f)
	for _, stderr := range []string{"slot\n", "box\n", "slot\n", "box\n"} {
		endLastReproduction(t, f, checks, store.EnvironmentExit, stderr)
		f.pass()
	}
	if build := f.task().Build; build.Held != "" || build.Rerun != 4 {
		t.Fatalf("build = %+v, want green at rerun 4 after four changing exits 75", build)
	}
	endLastReproduction(t, f, checks, store.EnvironmentExit, "box\n")
	f.pass()
	if build := f.task().Build; build.Held != HeldParked {
		t.Fatalf("build = %+v, want parked once an exit 75 repeated the one before it", build)
	}
	if got := len(checks.runs); got != 5 {
		t.Errorf("reproduction checks started = %d, want 5", got)
	}
	epic := f.epic()
	if epic.ParkClass != store.ParkClassTask || !strings.Contains(epic.Parked, "reproduction") ||
		!strings.Contains(epic.Parked, "its stderr ends:\nbox") {
		t.Errorf("epic parked as %q for %q, want a planner park naming the reproduction and its stderr", epic.ParkClass,
			epic.Parked)
	}
}
