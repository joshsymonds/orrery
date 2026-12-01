package build

import (
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// ladderClimbBefore returns task 1's build as it stands before a failing pass, and fails the test unless its attempt is
// attempt.
func ladderClimbBefore(f *passFixture, attempt int64) store.TaskBuild {
	f.t.Helper()
	build := f.task().Build
	if build.Attempt != attempt {
		f.t.Fatalf("build attempt = %d before the failing pass, want %d", build.Attempt, attempt)
	}
	return build
}

// ladderClimbCheck fails the test unless task 1 of f's epic, read after a pass that climbed it off rung left, is open and
// holds the rung after left: its build is on that rung, rung left ended failed with the task's failure as its reason,
// and the rung after left was moved by movedBy.
func ladderClimbCheck(f *passFixture, left int64, movedBy string) {
	f.t.Helper()
	task := f.task()
	if task.Status != taskOpen || task.Build.Attempt != left+1 {
		f.t.Errorf("task status %q attempt %d, want %q on rung %d",
			task.Status, task.Build.Attempt, taskOpen, left+1)
	}
	var ended, moved bool
	for _, rung := range task.Rungs {
		ended = ended || rung.Rung == left && rung.Outcome == store.RungFailed && rung.Reason == task.Build.Failure
		moved = moved || rung.Rung == left+1 && rung.MovedBy == movedBy
	}
	if !ended {
		f.t.Errorf("rungs = %+v, want rung %d ended failed with reason %q", task.Rungs, left, task.Build.Failure)
	}
	if !moved {
		f.t.Errorf("rungs = %+v, want rung %d moved by %q", task.Rungs, left+1, movedBy)
	}
}

// ladderClimbCheckEnded fails the test unless task 1 of f, read after a failure ended its try ended, is open on that try
// with its build at orchestrate and failure as its failure, and that try's outcome is failed with failure as its reason.
func ladderClimbCheckEnded(f *passFixture, ended int64, failure string) {
	f.t.Helper()
	task := f.task()
	if task.Status != taskOpen || task.Build.Attempt != ended || task.Build.Stage != StageOrchestrate ||
		task.Build.Failure != failure {
		f.t.Errorf("task status %q build %+v, want open at orchestrate on try %d with failure %q",
			task.Status, task.Build, ended, failure)
	}
	var failed bool
	for _, rung := range task.Rungs {
		failed = failed || rung.Rung == ended && rung.Outcome == store.RungFailed && rung.Reason == failure
	}
	if !failed {
		f.t.Errorf("rungs = %+v, want try %d ended failed with reason %q", task.Rungs, ended, failure)
	}
}

// ladderClimbEndedAt fails the test unless task 1 of f is open on try ended, at orchestrate, with that try ended failed.
func ladderClimbEndedAt(f *passFixture, ended int64) {
	f.t.Helper()
	task := f.task()
	if task.Status != taskOpen || task.Build.Attempt != ended || task.Build.Stage != StageOrchestrate {
		f.t.Errorf("task status %q build %+v, want open at orchestrate on try %d", task.Status, task.Build, ended)
	}
	var failed bool
	for _, rung := range task.Rungs {
		failed = failed || rung.Rung == ended && rung.Outcome == store.RungFailed
	}
	if !failed {
		f.t.Errorf("rungs = %+v, want try %d ended failed", task.Rungs, ended)
	}
}

// ladderClimbKeepsWorktrees fails the test unless task 1's directory still exists and git still lists the worktree at
// path, as a climb to a rung before the gap rung leaves them.
func ladderClimbKeepsWorktrees(f *passFixture, path string) {
	f.t.Helper()
	if _, err := os.Stat(TaskDir(f.stateDir, passEpic, 1)); err != nil {
		f.t.Errorf("task directory stat = %v, want it kept", err)
	}
	if !buildListsWorktree(f.t, f.repo, path) {
		f.t.Errorf("git does not list worktree %s, want it kept", path)
	}
}

// ladderClimbExecute carries out action for task 1 of f's epic, and fails the test when the store wrote nothing.
func ladderClimbExecute(f *passFixture, action Action) {
	f.t.Helper()
	if !f.runner.execute(f.ctx, f.epic(), View{Epic: passEpic, Task: f.task()}, action) {
		f.t.Fatalf("execute(%s) = false, want the climb written", action.Kind)
	}
}

// TestTaskLadderFailuresEndTheTry: a unit's failure on any try is a fail with no move named, a confirmed finding is a fail
// moved by the finding at its gate, and a fail decision is a fail moved by the decision, which hands the task to the
// planner with its reason.
func TestTaskLadderFailuresEndTheTry(t *testing.T) {
	t.Parallel()
	const failure = "the judge found a defect in the second attempt"
	for _, attempt := range []int64{1, 2} {
		got := spend(taskView(store.TaskBuild{Stage: StageGreen, Attempt: attempt}), failure)
		if want := (Action{Kind: ActFail, Reason: failure}); !reflect.DeepEqual(got, want) {
			t.Errorf("spend on attempt %d = %+v, want %+v", attempt, got, want)
		}
	}

	findings := View{
		Epic: decideEpic, ReviewGates: []string{"lint", "security"},
		Task: store.EpicTask{Seq: 3, Reviews: verifyReviews(1, "dropped", "confirmed"), Build: store.TaskBuild{
			Stage: StageVerify, Base: decideBranch, Attempt: 1, GatePos: 0, FindingPos: 2, RedRun: "red-run",
			GreenRun: "green-run", Revision: "rev",
		}},
	}
	wantFinding := Action{
		Kind: ActFail, Reason: "confirmed: F2 claim two",
		Move: store.RungMove{MovedBy: store.MovedByFinding, Gate: "lint", Assertion: "F2 claim two"},
	}
	if got := Decide(findings); !reflect.DeepEqual(got, wantFinding) {
		t.Errorf("settled finding = %+v, want %+v", got, wantFinding)
	}

	decided := orchView(2, orchDone(orchReturn(t, map[string]any{
		"decision": "fail", "failure": "the approach cannot meet the gate", "reason": "the gate is unmeetable",
		"needs_files": []string{"b.go"},
	})))
	got := Decide(decided)
	if got.Park == "" {
		t.Fatalf("fail decision = %+v, want a park that hands the task to the planner", got)
	}
	got.Park = ""
	wantDecided := Action{
		Kind: ActFail, Reason: "the approach cannot meet the gate", NeedsFiles: []string{"b.go"},
		Decision: &store.TaskDecision{
			ID: "T3-request-3", Text: "T3 fail: the gate is unmeetable", Refused: []string{"b.go"},
		},
		Move: store.RungMove{MovedBy: store.MovedByFailDecision},
	}
	if !reflect.DeepEqual(got, wantDecided) {
		t.Errorf("fail decision = %+v, want %+v", got, wantDecided)
	}
}

// TestTaskLadderExecuteClimbs: executing a fail ends the try over a real store, writing its outcome, its build on
// orchestrate with the failure, its needs files and its decision, and keeps its worktree. The next try starts only once
// the orchestrator decides it.
func TestTaskLadderExecuteClimbs(t *testing.T) {
	t.Parallel()
	t.Run("a green attempt one ends its try and waits for the orchestrator", func(t *testing.T) {
		t.Parallel()
		f := newPassFixture(t)
		f.setBuild(store.TaskBuild{Stage: StageGreen, Base: f.base, Attempt: 1, Revision: f.base})
		from := ladderClimbBefore(f, 1)
		const cause = "green not met: exit 1, verdict fails"
		ladderClimbExecute(f, Action{Kind: ActFail, Reason: cause})
		task := f.task()
		want := from
		want.Stage, want.Failure = StageOrchestrate, cause
		if !reflect.DeepEqual(task.Build, want) || task.Status != taskOpen {
			t.Errorf("task status %q build %+v, want open on %+v", task.Status, task.Build, want)
		}
		wantRungs := []store.TaskRung{
			{Rung: 1, Kind: store.RungAttempt, Created: passClock(), Outcome: store.RungFailed, Reason: cause,
				Ended: passClock(), Tree: f.base},
		}
		if !reflect.DeepEqual(task.Rungs, wantRungs) {
			t.Errorf("rungs:\n got %+v\nwant %+v", task.Rungs, wantRungs)
		}
	})

	t.Run("a red build before its first attempt ends its try", func(t *testing.T) {
		t.Parallel()
		f := newPassFixture(t)
		f.setBuild(store.TaskBuild{Stage: StageRed, Base: f.base})
		ladderClimbBefore(f, 0)
		const cause = "red: the conclusion holds at the base"
		ladderClimbExecute(f, Action{Kind: ActFail, Reason: cause})
		task := f.task()
		if task.Build.Attempt != 0 || task.Build.Stage != StageOrchestrate || task.Status != taskOpen {
			t.Errorf("task status %q build %+v, want open at orchestrate on its first try", task.Status, task.Build)
		}
		wantRungs := []store.TaskRung{
			{Rung: 1, Kind: store.RungAttempt, Created: passClock(), Outcome: store.RungFailed, Reason: cause,
				Ended: passClock()},
		}
		if !reflect.DeepEqual(task.Rungs, wantRungs) {
			t.Errorf("rungs:\n got %+v\nwant %+v", task.Rungs, wantRungs)
		}
	})

	t.Run("a finding move records its gate and assertion on the next try's rung", func(t *testing.T) {
		t.Parallel()
		f := newPassFixture(t)
		f.setBuild(store.TaskBuild{Stage: StageVerify, Base: f.base, Attempt: 1, Revision: f.base})
		const claim = "F1 the thing is wrong"
		ladderClimbExecute(f, Action{Kind: ActFail, Reason: "confirmed: " + claim, Move: store.RungMove{
			MovedBy: store.MovedByFinding, Gate: "review", Assertion: claim,
		}})
		ladderNextTry(f, writerImplementer)
		rungs := f.task().Rungs
		if len(rungs) != 2 || rungs[1].Rung != 2 || rungs[1].MovedBy != store.MovedByFinding ||
			rungs[1].Gate != "review" || rungs[1].Cause != "confirmed: "+claim {
			t.Errorf("rungs = %+v, want try 2 moved by the finding at gate review", rungs)
		}
	})

	t.Run("needs files are stored as the task's needs files", func(t *testing.T) {
		t.Parallel()
		f := newPassFixture(t)
		f.setBuild(store.TaskBuild{Stage: StageImplement, Base: f.base, Attempt: 1, Revision: f.base})
		ladderClimbExecute(f, Action{
			Kind: ActFail, Reason: "returned needs_context: stuck", NeedsFiles: []string{"internal/other/a.go"},
		})
		if got, want := f.task().NeedsFiles, []string{"internal/other/a.go"}; !reflect.DeepEqual(got, want) {
			t.Errorf("NeedsFiles = %v, want %v", got, want)
		}
	})

	t.Run("a fail decision is appended to the decisions and its cause keeps the decision's length", func(t *testing.T) {
		t.Parallel()
		f := newPassFixture(t)
		f.setBuild(store.TaskBuild{Stage: StageImplement, Base: f.base, Attempt: 1, Revision: f.base})
		long := strings.Repeat("x", store.TaskDecisionMax+200)
		decision := &store.TaskDecision{ID: "T1-request-1", Text: "T1 fail: the code says so"}
		ladderClimbExecute(f, Action{
			Kind: ActFail, Reason: long, Decision: decision,
			Move: store.RungMove{MovedBy: store.MovedByFailDecision},
		})
		if got := f.task().Build.Failure; got != store.ClimbCause(long, true) || len(got) != store.TaskDecisionMax {
			t.Errorf("failure of %d bytes, want the %d bytes of the decided cut of the reason", len(got),
				store.TaskDecisionMax)
		}
		d := f.epic().Decisions
		if len(d) == 0 || d[len(d)-1].ID != decision.ID || d[len(d)-1].Text != decision.Text {
			t.Errorf("decisions = %+v, want %s recorded last", d, decision.ID)
		}
	})

	t.Run("the implement worktree is kept after the try ends", func(t *testing.T) {
		t.Parallel()
		f := newPassFixture(t)
		f.setBuild(store.TaskBuild{Stage: StageImplement, Base: f.base, Attempt: 1, Revision: f.base})
		worktree := f.addTaskWorktree("implement")
		ladderClimbBefore(f, 1)
		const cause = "returned blocked: the gate is broken"
		ladderClimbExecute(f, Action{Kind: ActFail, Reason: cause})
		ladderClimbCheckEnded(f, 1, cause)
		ladderClimbKeepsWorktrees(f, worktree)
	})
}

// TestTaskLadderClimbFromLastRungRemovesWorktrees: a fail on the fifth try ends that try and no task: no gap is written,
// the task stays open on its build at orchestrate, and its worktree is kept for the orchestrator's next decision.
func TestTaskLadderClimbFromLastRungRemovesWorktrees(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.setBuild(store.TaskBuild{Stage: StageGreen, Base: f.base, Attempt: 5, Revision: f.base})
	worktree := f.addTaskWorktree("implement")
	const cause = "green not met: exit 1, verdict fails"
	ladderClimbExecute(f, Action{Kind: ActFail, Reason: cause})

	ladderClimbCheckEnded(f, 5, cause)
	if got := f.pendingTriggers(); slices.Contains(got, "T1-gap") {
		t.Errorf("pending triggers = %v, want no gap trigger", got)
	}
	ladderClimbKeepsWorktrees(f, worktree)
}

// TestTaskLadderRedPassKeepsRung: a red run that passes on attempt two moves the build into implement on attempt two,
// not attempt one, since a build that climbed while in red keeps its rung.
func TestTaskLadderRedPassKeepsRung(t *testing.T) {
	t.Parallel()
	passed := &store.EvidenceRun{
		ID: "red-run", Ended: time.Unix(1700000900, 0), Verdict: evidence.VerdictFails, Passed: true,
	}
	build := store.TaskBuild{
		Stage: StageRed, Base: decideBranch, Attempt: 2, Rerun: 1, NoVerdicts: withSeen("", "red-run-0", "earlier-key"),
	}
	got := Decide(View{Epic: decideEpic, Run: passed, Task: store.EpicTask{Seq: 3, Build: build}})
	want := Action{Kind: ActMove, Next: store.TaskBuild{
		Stage: StageImplement, Base: decideBranch, Attempt: 2, RedRun: "red-run",
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("red pass at attempt 2 = %+v, want %+v", got, want)
	}
}

// TestTaskLadderWaitOnGapTaskClimbsNoRung: a build waiting on a task that ended as a gap climbs no rung: it keeps
// waiting, its failure names the loss, and the planner is woken with it.
func TestTaskLadderWaitOnGapTaskClimbsNoRung(t *testing.T) {
	t.Parallel()
	gapped := integrationOf(store.EpicTask{Seq: 4, Status: store.TaskGap}, nil)
	waiting := store.TaskBuild{Stage: StageImplement, Base: decideBranch, Attempt: 1, Held: HeldWaiting, After: "4"}
	view := View{
		Epic: decideEpic, Peers: []Peer{gapped},
		Task: store.EpicTask{Seq: 3, Status: taskOpen, Build: waiting},
	}
	want := lostWait(t, waiting, store.EpicTask{Seq: 4, Status: store.TaskGap}, "ended as a gap",
		"T3 waits after T4 (after_tasks), which ended as a gap")
	if got := Decide(view); !reflect.DeepEqual(got, want) {
		t.Errorf("wait on a gap task = %+v, want %+v", got, want)
	}
}

// ladderNextTry carries task 1 of f from its failed try to the try after it: the pass starts the orchestrate unit the
// failure left the build on, the orchestrator returns rerun with writer, and the pass starts the next try.
func ladderNextTry(f *passFixture, writer string) {
	f.t.Helper()
	ladderNextTryWith(f, f.runner, writer)
}

// ladderNextTryWith is ladderNextTry with the passes run by runner, so a test can run them over the git it fakes.
func ladderNextTryWith(f *passFixture, runner *Runner, writer string) {
	f.t.Helper()
	f.writeRoles("orchestrator = \"" + orchAgent + "\"\nplanner = \"" + plannerAgent + "\"\n")
	runner.pass(f.ctx)
	build := f.task().Build
	id := StepID(unitScope(passEpic, f.task()), 1, StageOrchestrate, build.Attempt, build.Rerun, build.Decisions, 0)
	f.endOrchestrator(id, orchReturn(f.t, map[string]any{
		"decision": "rerun", "writer": writer, "reason": "the next try runs under the same spec",
	}))
	runner.pass(f.ctx)
}
