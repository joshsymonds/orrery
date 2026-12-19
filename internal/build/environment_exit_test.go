package build

import (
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

func envRun(phase string, attempt, rerun int64, exit int, notRun string) *store.NodeCheck {
	rev := decideBranch
	if phase == StageGreen {
		rev = "rev"
	}
	return &store.NodeCheck{
		ID:       RunID(decideEpic, store.ChangeTask{Seq: 3}, phase, attempt, rerun),
		State:    store.NodeEnded,
		Revision: rev,
		Ended:    envEnded(),
		Exit:     exit,
		NotRun:   notRun,
		Argv:     []string{"scripts/check"},
	}
}

func envExited(phase string, attempt, rerun int64, stderr string) *store.NodeCheck {
	check := envRun(phase, attempt, rerun, store.EnvironmentExit, "")
	check.Stderr = stderr
	return check
}

func envEarlier(phase string, attempt int64, stderrs ...string) []store.NodeCheck {
	runs := make([]store.NodeCheck, 0, len(stderrs))
	for rerun, stderr := range stderrs {
		runs = append(runs, *envExited(phase, attempt, int64(rerun), stderr))
	}
	return runs
}

// noSlotStderr and noSlotAgain are the stderr of two captures whose gate found no slot, as two runs print it: their
// load figures, box ids and waits differ, and nothing else.
const (
	noSlotStderr = "gate-remote: load 3.12 2.80 2.11 nproc 64\n" +
		"gate-remote: cannot hold a slot on i-0abc1234 after 12s; the run ends without a slot (exit 75)\n"
	noSlotAgain = "gate-remote: load 41.07 39.90 30.00 nproc 64\n" +
		"gate-remote: cannot hold a slot on i-0fed9876 after 1m2.5s; the run ends without a slot (exit 75)\n"
)

// envLine returns the stderr of a remote gate that exited 75 for cause: its reason line, which names the exit.
func envLine(cause string) string {
	return "gate-remote: " + cause + " (exit 75)\n"
}

// envParked returns the reason a task 3 unit parks with when its run, which left failed, exited 75 as the earlier run
// earlier of unit did.
func envParked(unit, earlier, failed string) string {
	return "T3 " + unit + " scripts/check exited 75, its gate's word that its environment failed it, as the earlier " +
		"run " + earlier + " did at the same commit with the same stderr, so nothing changed between the runs and it " +
		"was not run again; " + failed
}

// TestDecideRedEnvironmentExit: a red run that exits store.EnvironmentExit reruns the unit however many runs came
// before while it fails otherwise than every earlier run of the unit, and one that repeats an earlier run, the one
// before it or one before that, with the same stderr but for its timings, load figures and ids, parks the task for the
// planner with that fact and the stderr's tail. A run at another commit is no repeat. A run that holds at the base
// moves to implement, and any other exit is decided at once.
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
		Stage:   StageImplement,
		Base:    decideBranch,
		Attempt: 1,
	}
	holds := envRun(StageRed, 0, 1, 1, "")
	exitOne := envRun(StageRed, 0, 0, 1, "")
	failed := "its stderr ends:\n" + strings.TrimSpace(noSlotAgain)
	elsewhere := envExited(StageRed, 0, 4, noSlotStderr)
	elsewhere.Revision = "other-base"
	runDecideCases(t, Decide, []decideCase{
		{
			name: "exit 75 on the first run reruns the unit",
			view: View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3, Build: red, Evidence: capture},
				ordinaryCheck: envExited(StageRed, 0, 0, envLine("slot"))},
			want: Action{Kind: ActMove, Next: withRerun(1)},
		},
		{
			name: "a sixth exit 75 that differs from every earlier one reruns the unit",
			view: View{
				Epic:          decideEpic,
				Task:          store.ChangeTask{Seq: 3, Build: withRerun(5), Evidence: capture},
				ordinaryCheck: envExited(StageRed, 0, 5, envLine("no slot")),
				ordinaryEarlier: envEarlier(
					StageRed,
					0,
					envLine("box gone"),
					envLine("ssh refused"),
					envLine("disk full"),
					envLine("network lost"),
					envLine("run killed"),
				),
			},
			want: Action{Kind: ActMove, Next: withRerun(6)},
		},
		{
			name: "exit 75 after a run that did not exit 75 reruns the unit",
			view: View{
				Epic: decideEpic,
				Task: store.ChangeTask{Seq: 3, Build: withRerun(2), Evidence: capture},
				ordinaryCheck: envExited(
					StageRed,
					0,
					2,
					envLine("slot"),
				),
				ordinaryEarlier: []store.NodeCheck{*exitOne},
			},
			want: Action{Kind: ActMove, Next: withRerun(3)},
		},
		{
			name: "exit 75 as the run before it did parks for the planner with the stderr tail",
			view: View{
				Epic:          decideEpic,
				Task:          store.ChangeTask{Seq: 3, Build: withRerun(5), Evidence: capture},
				ordinaryCheck: envExited(StageRed, 0, 5, noSlotAgain),
				ordinaryEarlier: envEarlier(
					StageRed,
					0,
					envLine("box gone"),
					envLine("ssh refused"),
					envLine("disk full"),
					envLine("run killed"),
					noSlotStderr,
				),
			},
			want: Action{
				Kind: ActPark,
				Next: parked,
				Reason: envParked("red capture", RunID(decideEpic, store.ChangeTask{Seq: 3}, StageRed, 0,
					4), failed),
			},
		},
		{
			name: "exit 75 as a run before the one before it did parks for the planner",
			view: View{
				Epic:          decideEpic,
				Task:          store.ChangeTask{Seq: 3, Build: withRerun(5), Evidence: capture},
				ordinaryCheck: envExited(StageRed, 0, 5, noSlotAgain),
				ordinaryEarlier: envEarlier(
					StageRed,
					0,
					envLine("box gone"),
					noSlotStderr,
					envLine("ssh refused"),
					envLine("disk full"),
					envLine("run killed"),
				),
			},
			want: Action{
				Kind: ActPark,
				Next: parked,
				Reason: envParked("red capture", RunID(decideEpic, store.ChangeTask{Seq: 3}, StageRed, 0,
					1), failed),
			},
		},
		{
			name: "the same stderr at another commit reruns the unit",
			view: View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3, Build: withRerun(5), Evidence: capture},
				ordinaryCheck: envExited(StageRed, 0, 5, noSlotAgain), ordinaryEarlier: []store.NodeCheck{*elsewhere}},
			want: Action{Kind: ActMove, Next: withRerun(6)},
		},
		{
			name: "a rerun that holds at the base passes into implement",
			view: View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3, Build: withRerun(1), Evidence: capture},
				ordinaryCheck: holds, ordinaryEarlier: envEarlier(StageRed, 0, envLine("slot"))},
			want: Action{Kind: ActMove, Next: implement},
		},
		{
			name: "exit 1 at the base moves to implement at once",
			view: View{
				Epic:          decideEpic,
				Task:          store.ChangeTask{Seq: 3, Build: red, Evidence: capture},
				ordinaryCheck: exitOne,
			},
			want: Action{Kind: ActMove, Next: store.TaskBuild{
				Stage:   StageImplement,
				Base:    decideBranch,
				Attempt: 1,
			}},
		},
		{
			name: "a red capture that did not run retries before implementation",
			view: View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3, Build: red, Evidence: capture},
				ordinaryCheck: envRun(StageRed, 0, 0, 0, "the runner has no display")},
			want: Action{Kind: ActMove, Next: withRerun(1)},
		},
	})
}

// TestDecideGreenEnvironmentExit: a green run that exits store.EnvironmentExit reruns the unit at its commit while it
// fails otherwise than every earlier run of the unit, a passing rerun goes on to review, one that repeats an earlier
// run parks the task for the planner with the stderr's tail, and exit 1 spends the attempt at once.
func TestDecideGreenEnvironmentExit(t *testing.T) {
	t.Parallel()
	capture := evidence.Item{Kind: evidence.KindCapture, Capture: []string{"scripts/check"}}
	green := store.TaskBuild{Stage: StageGreen, Base: "base", Attempt: 1, Revision: "rev"}
	withRerun := func(rerun int64) store.TaskBuild {
		build := green
		build.Rerun = rerun
		return build
	}
	parked := withRerun(3)
	parked.Held = HeldParked
	review := store.TaskBuild{
		Stage: StageReview, Base: "base", Attempt: 1, Revision: "rev",
	}
	reason := envParked("green capture", RunID(decideEpic, store.ChangeTask{Seq: 3}, StageGreen, 1, 0),
		"its stderr ends:\n"+strings.TrimSpace(noSlotAgain))
	passing := envRun(StageGreen, 1, 1, 0, "")
	failing := envRun(StageGreen, 1, 0, 1, "")
	runDecideCases(t, Decide, []decideCase{
		{
			name: "exit 75 on the first run reruns the unit",
			view: View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3, Build: green, Evidence: capture},
				ordinaryCheck: envExited(StageGreen, 1, 0, envLine("slot"))},
			want: Action{Kind: ActMove, Next: withRerun(1)},
		},
		{
			name: "a fourth exit 75 that differs from every earlier one reruns the unit",
			view: View{
				Epic: decideEpic,
				Task: store.ChangeTask{Seq: 3, Build: withRerun(3), Evidence: capture},
				ordinaryCheck: envExited(
					StageGreen,
					1,
					3,
					envLine("box"),
				),
				ordinaryEarlier: envEarlier(StageGreen, 1, envLine("slot"), envLine("ssh"), envLine("disk")),
			},
			want: Action{Kind: ActMove, Next: withRerun(4)},
		},
		{
			name: "exit 75 as an earlier run did parks for the planner",
			view: View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3, Build: withRerun(3), Evidence: capture},
				ordinaryCheck:   envExited(StageGreen, 1, 3, noSlotAgain),
				ordinaryEarlier: envEarlier(StageGreen, 1, noSlotStderr, envLine("box"), envLine("disk"))},
			want: Action{Kind: ActPark, Next: parked, Reason: reason},
		},
		{
			name: "a passing rerun goes on to review",
			view: View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3, Build: withRerun(1), Evidence: capture},
				ordinaryCheck: passing, ordinaryEarlier: envEarlier(StageGreen, 1, envLine("slot"))},
			want: Action{Kind: ActMove, Next: review},
		},
		{
			name: "exit 1 spends the first attempt at once",
			view: View{
				Epic:          decideEpic,
				Task:          store.ChangeTask{Seq: 3, Build: green, Evidence: capture},
				ordinaryCheck: failing,
			},
			want: Action{
				Kind:   ActFail,
				Reason: "green capture scripts/check exited 1 at rev (check " + failing.ID + ")",
			},
		},
	})
}

// TestDecideReproductionEnvironmentExit: a reproduction of a test item's green unit that exits store.EnvironmentExit
// without timing out reruns the unit while it fails otherwise than every earlier reproduction of the unit, one that
// repeats an earlier one parks the task for the planner with its stderr's tail, a reproduction that exits 1 starts the
// green run, and a timeout is decided as before.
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
			ID: RunID(
				decideEpic,
				store.ChangeTask{Seq: 3, Evidence: item},
				unitRepro,
				1,
				rerun,
			),
			State:    store.NodeEnded,
			Revision: reproRevision,
			Exit:     exit,
			TimedOut: timedOut,
			Stderr:   stderr,
		}
	}
	startGreen := func(rerun int64) Action {
		return Action{
			Kind: ActStartRun, Phase: StageGreen, Revision: reproRevision,
			ID: RunID(decideEpic, store.ChangeTask{Seq: 3, Evidence: item}, StageGreen, 1, rerun),
		}
	}
	reason := func(earlier int64) string {
		return strings.Replace(envParked(
			"reproduction",
			RunID(decideEpic, store.ChangeTask{Seq: 3, Evidence: item}, unitRepro, 1, earlier),
			"its stderr ends:\n"+strings.TrimSpace(noSlotAgain),
		), "T3 reproduction", "T3 proof 1 reproduction", 1)
	}
	exited := func(stderrs ...string) []store.NodeCheck {
		checks := make([]store.NodeCheck, 0, len(stderrs))
		for rerun, stderr := range stderrs {
			checks = append(checks, *repro(int64(rerun), store.EnvironmentExit, false, stderr))
		}
		return checks
	}
	runDecideCases(t, Decide, []decideCase{
		{
			name: "exit 75 on the first reproduction reruns the unit",
			view: View{
				Epic: decideEpic,
				Task: store.ChangeTask{
					Seq:                3,
					Build:              green,
					Evidence:           item,
					AdditionalEvidence: []evidence.Item{suppliedPlan().Tasks[0].Evidence},
				},
				Repro: repro(0, store.EnvironmentExit, false, noSlotStderr),
			},
			want: Action{Kind: ActMove, Next: withRerun(1)},
		},
		{
			name: "a fifth exit 75 that differs from every earlier one reruns the unit",
			view: View{
				Epic: decideEpic,
				Task: store.ChangeTask{
					Seq:                3,
					Build:              withRerun(4),
					Evidence:           item,
					AdditionalEvidence: []evidence.Item{suppliedPlan().Tasks[0].Evidence},
				},
				Repro: repro(4, store.EnvironmentExit, false, noSlotStderr),
				ReproEarlier: exited(
					envLine("box gone"),
					envLine("ssh refused"),
					envLine("disk full"),
					envLine("run killed"),
				),
			},
			want: Action{Kind: ActMove, Next: withRerun(5)},
		},
		{
			name: "exit 75 as the reproduction before it did parks for the planner with its stderr tail",
			view: View{
				Epic: decideEpic,
				Task: store.ChangeTask{
					Seq:                3,
					Build:              withRerun(4),
					Evidence:           item,
					AdditionalEvidence: []evidence.Item{suppliedPlan().Tasks[0].Evidence},
				},
				Repro:        repro(4, store.EnvironmentExit, false, noSlotAgain),
				ReproEarlier: exited(envLine("box gone"), envLine("ssh refused"), envLine("disk full"), noSlotStderr),
			},
			want: Action{Kind: ActPark, Next: parked, Reason: reason(3)},
		},
		{
			name: "exit 75 as a reproduction before the one before it did parks for the planner",
			view: View{
				Epic: decideEpic,
				Task: store.ChangeTask{
					Seq:                3,
					Build:              withRerun(4),
					Evidence:           item,
					AdditionalEvidence: []evidence.Item{suppliedPlan().Tasks[0].Evidence},
				},
				Repro:        repro(4, store.EnvironmentExit, false, noSlotAgain),
				ReproEarlier: exited(noSlotStderr, envLine("box gone"), envLine("ssh refused"), envLine("disk full")),
			},
			want: Action{Kind: ActPark, Next: parked, Reason: reason(0)},
		},
		{
			name: "a reproduction that exits 1 on its rerun starts the green run on that rerun",
			view: View{
				Epic: decideEpic,
				Task: store.ChangeTask{
					Seq:                3,
					Build:              withRerun(1),
					Evidence:           item,
					AdditionalEvidence: []evidence.Item{suppliedPlan().Tasks[0].Evidence},
				},
				Repro:        repro(1, 1, false, ""),
				ReproEarlier: exited(noSlotStderr),
			},
			want: startGreen(1),
		},
		{
			name: "exit 1 on the first reproduction starts the green run at once",
			view: View{
				Epic: decideEpic,
				Task: store.ChangeTask{
					Seq:                3,
					Build:              green,
					Evidence:           item,
					AdditionalEvidence: []evidence.Item{suppliedPlan().Tasks[0].Evidence},
				},
				Repro: repro(0, 1, false, ""),
			},
			want: startGreen(0),
		},
		{
			name: "exit 75 that timed out is decided as before",
			view: View{
				Epic: decideEpic,
				Task: store.ChangeTask{
					Seq:                3,
					Build:              green,
					Evidence:           item,
					AdditionalEvidence: []evidence.Item{suppliedPlan().Tasks[0].Evidence},
				},
				Repro: repro(0, store.EnvironmentExit, true, ""),
			},
			want: startGreen(0),
		},
	})
}

func (f *passFixture) addEnvironmentCapture(id, phase, revision, stderr string) {
	f.t.Helper()
	task := f.task()
	check := store.NodeCheck{
		ID:       id,
		Epic:     passEpic,
		Revision: revision,
		Argv:     task.Evidence.Capture,
		Limit:    task.Evidence.Limit,
		Path:     store.OrdinaryReceiptPath(task.Seq, task.Generation, phase, 0),
	}
	if err := f.store.AddNodeCheck(f.ctx, check, passClock()); err != nil {
		f.t.Fatal(err)
	}
	f.finishCheck(id, store.NodeCheckEnd{Exit: store.EnvironmentExit, Stderr: stderr})
}

// TestPassRedEnvironmentExitRerunsUnderNewID covers R2 for the red capture through a pass: an exit 75 of the red run
// moves the build to its next rerun, and the pass starts the red run under that rerun's own id.
func TestPassRedEnvironmentExitRerunsUnderNewID(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.pass()
	f.addEnvironmentCapture(f.checkID(StageRed, 0, 0), evidence.PhaseRed, f.base, envLine("slot"))
	f.pass()
	build := f.task().Build
	if build.Stage != StageRed || build.Rerun != 1 {
		t.Fatalf("build = %+v, want red at rerun 1", build)
	}
	want := f.checkID(StageRed, 0, 1)
	if got := f.lastCheck(); got.ID != want || got.Revision != f.base {
		t.Errorf("last evidence run = %+v, want %+v", got, want)
	}
}

// TestPassRedEnvironmentExitPassOnRerunGoesOn covers R2 for the red capture through passes: a rerun that holds at the
// base moves the build to implement, as a red run that did not exit 75 does.
func TestPassRedEnvironmentExitPassOnRerunGoesOn(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.pass()
	f.addEnvironmentCapture(f.checkID(StageRed, 0, 0), evidence.PhaseRed, f.base, envLine("slot"))
	f.pass()
	f.finishCheck(f.checkID(StageRed, 0, 1), store.NodeCheckEnd{Exit: 1})
	f.pass()
	build := f.task().Build
	if build.Stage != StageImplement || build.Attempt != 1 ||
		store.OrdinaryBaseline(f.receipts(), f.task())[0].ID != f.checkID(StageRed, 0, 1) {
		t.Errorf("build = %+v, want implement at attempt 1 with the rerun as its red run", build)
	}
}

// TestPassRedEnvironmentExitRerunsPastThree: the stored runs carry no count, so a runner that starts afresh with three
// exits of 75 stored, each with a stderr unlike every other's, reruns the red unit a fourth time.
func TestPassRedEnvironmentExitRerunsPastThree(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.setBuild(store.TaskBuild{Stage: StageRed, Base: f.base, Rerun: 2})
	for rerun, stderr := range []string{envLine("slot"), envLine("box"), envLine("disk")} {
		f.addEnvironmentCapture(f.checkID(StageRed, 0, int64(rerun)), evidence.PhaseRed, f.base, stderr)
	}
	restarted := New(Config{
		Store:    f.store,
		Steps:    f.steps,
		Evidence: f.evidence,
		Checks:   f.checks,
		Getenv:   f.getenv,
		StateDir: f.stateDir,
		Now:      passClock,
	})
	restarted.pass(f.ctx)
	restarted.pass(f.ctx)
	if build := f.task().Build; build.Held != "" || build.Rerun != 3 {
		t.Errorf("build = %+v, want red at rerun 3, not held", build)
	}
	want := f.checkID(StageRed, 0, 3)
	if got := f.lastCheck(); got.ID != want || got.Revision != f.base {
		t.Errorf("last evidence run = %+v, want the fourth red run %+v", got, want)
	}
	if parked := f.epic().Parked; parked != "" {
		t.Errorf("epic parked for %q, want it running", parked)
	}
}

// TestPassRedEnvironmentExitRepeatedWakesThePlanner: a red run that exits 75 with the same stderr as an earlier run of
// the unit, here the one before the one before it, but for its timings and ids, parks the task as a planner park, which
// wakes the planner and opens no question for the owner, with a reason that says nothing changed and quotes the
// stderr's tail.
func TestPassRedEnvironmentExitRepeatedWakesThePlanner(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.setBuild(store.TaskBuild{Stage: StageRed, Base: f.base, Rerun: 2})
	for rerun, stderr := range []string{noSlotStderr, envLine("box went away"), noSlotAgain} {
		f.addEnvironmentCapture(f.checkID(StageRed, 0, int64(rerun)), evidence.PhaseRed, f.base, stderr)
	}
	f.pass()
	build := f.task().Build
	if build.Held != HeldParked || build.Rerun != 2 {
		t.Errorf("build = %+v, want parked at rerun 2", build)
	}
	if len(f.checks.runs) != 0 {
		t.Errorf("evidence runs started = %d, want none once handed to the planner", len(f.checks.runs))
	}
	park := f.task().Park
	if park.Class != store.ParkClassTask || park.Class.OpensQuestion() {
		t.Errorf("park class = %q, want the planner's %q", park.Class, store.ParkClassTask)
	}
	for _, want := range []string{
		"red capture", "the earlier run " + f.checkID(StageRed, 0, 0), "nothing changed between the runs",
		"cannot hold a slot on i-0fed9876 after 1m2.5s",
	} {
		if !strings.Contains(park.Reason, want) {
			t.Errorf("task park for %q, want it to say %q", park.Reason, want)
		}
	}
}

// TestPassGreenEnvironmentExitRerunsAndPassGoesOn covers R2 for the green capture through passes: an exit 75 reruns the
// green run under its own id, and a passing rerun goes on to review.
func TestPassGreenEnvironmentExitRerunsAndPassGoesOn(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t, "review")
	f.setBuild(store.TaskBuild{Stage: StageGreen, Base: f.base, Attempt: 1, Revision: f.base})
	f.addEnvironmentCapture(f.checkID(StageGreen, 1, 0), evidence.PhaseGreen, f.base, envLine("slot"))
	f.pass()
	want := f.checkID(StageGreen, 1, 1)
	if got := f.lastCheck(); got.ID != want || got.Revision != f.base {
		t.Fatalf("last evidence run = %+v, want the green rerun %+v", got, want)
	}
	f.finishCheck(f.checkID(StageGreen, 1, 1), store.NodeCheckEnd{Exit: 0})
	f.pass()
	build := f.task().Build
	if build.Stage != StageReview ||
		store.OrdinaryCandidate(f.receipts(), f.task())[0].ID != f.checkID(StageGreen, 1, 1) {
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
	if got, want := checks.runs[len(checks.runs)-1].ID, f.runID(unitRepro, 1, 1); got != want {
		t.Fatalf("reproduction rerun id = %s, want %s", got, want)
	}
	endLastReproduction(t, f, checks, 1, "")
	f.pass()
	want := passRun{
		id: f.runID(StageGreen, 1, 1), epic: passEpic, seq: 1, revision: commit, phase: StageGreen,
		retried: true,
	}
	if got := f.lastRun(); got != want {
		t.Errorf("last evidence run = %+v, want the green run on the rerun %+v", got, want)
	}
}

// TestGreenReproductionEnvironmentExitHandsToThePlanner covers the reproduction through passes: exits of 75 that each
// differ from every one before them rerun the unit past three runs, and the first that repeats an earlier one, here
// the second, with other timings, parks the task for the planner with its stderr's tail.
func TestGreenReproductionEnvironmentExitHandsToThePlanner(t *testing.T) {
	t.Parallel()
	f, checks := newReproFixture(t)
	toReproGreen(f)
	for _, stderr := range []string{envLine("slot"), envLine("box gone after 12s"), envLine("disk"), envLine("ssh")} {
		endLastReproduction(t, f, checks, store.EnvironmentExit, stderr)
		f.pass()
	}
	if build := f.task().Build; build.Held != "" || build.Rerun != 4 {
		t.Fatalf("build = %+v, want green at rerun 4 after four changing exits 75", build)
	}
	endLastReproduction(t, f, checks, store.EnvironmentExit, envLine("box gone after 3m"))
	f.pass()
	if build := f.task().Build; build.Held != HeldParked {
		t.Fatalf("build = %+v, want parked once an exit 75 repeated an earlier one", build)
	}
	if got := len(checks.runs); got != 5 {
		t.Errorf("reproduction checks started = %d, want 5", got)
	}
	park := f.task().Park
	if park.Class != store.ParkClassTask || !strings.Contains(park.Reason, "reproduction") ||
		!strings.Contains(park.Reason, "its stderr ends:\ngate-remote: box gone after 3m (exit 75)") {
		t.Errorf("task park as %q for %q, want a planner park naming the reproduction and its stderr", park.Class,
			park.Reason)
	}
}
