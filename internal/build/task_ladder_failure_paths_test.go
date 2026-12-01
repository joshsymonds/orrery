package build

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// ladderPathsStep is the id of the implementer step the failure path tests end, which an orchestrate build keeps as its
// step.
const ladderPathsStep = "impl-step"

// ladderPathsWantFail fails the test unless action is a fail for reason.
func ladderPathsWantFail(t *testing.T, action Action, reason string) {
	t.Helper()
	if action.Kind != ActFail || action.Reason != reason {
		t.Fatalf("decision = %v %q, want %v %q", action.Kind, action.Reason, ActFail, reason)
	}
}

// ladderPathsHoldingRun returns the red run of task 1 that ended with a verdict that holds at the base, and did not
// pass.
func ladderPathsHoldingRun() *store.EvidenceRun {
	return &store.EvidenceRun{
		ID: passRunID(StageRed, 1), Ended: time.Unix(1700000900, 0), Verdict: evidence.VerdictHolds, Passed: false,
	}
}

// ladderPathsCheckingVersion stores the evidence of task 1 changed at its stored build from, as an orchestrator's rerun
// does, so the task has a checking version for a red run to settle.
func ladderPathsCheckingVersion(f *passFixture, from store.TaskBuild) {
	f.t.Helper()
	item := evidence.Item{
		Capture: []string{"scripts/check"}, Limit: 60, Conclusion: "the thing holds at its base", Judge: "the judge",
	}
	to := store.TaskBuild{Stage: StageRed, Base: f.base, Attempt: 1, Rerun: 1, Revision: f.base}
	version := store.TaskVersionInput{
		Source: store.SourceOrchestrator, Step: "orch-step", Reason: "the evidence moved", Evidence: &item,
	}
	decision := store.TaskDecision{ID: "T1-request-1", Text: "T1 rerun: the evidence moved"}
	if err := f.store.RerunTask(f.ctx, passEpic, 1, from, to, version, decision, passClock()); err != nil {
		f.t.Fatalf("RerunTask: %v", err)
	}
}

// ladderPathsImplementBuild returns task 1's build at implement on attempt 1 at base, whose implementer step is
// ladderPathsStep, with decisions orchestrator decisions made.
func ladderPathsImplementBuild(base string, decisions int64) store.TaskBuild {
	return store.TaskBuild{
		Stage: StageImplement, Base: base, Attempt: 1, Revision: base, Step: ladderPathsStep, Decisions: decisions,
	}
}

// ladderPathsReturnedStep returns the implementer step of task 1, ended returned with status and the kept return
// result.
func ladderPathsReturnedStep(status, result string) *store.StepRow {
	return &store.StepRow{ID: ladderPathsStep, End: endReturned, Status: status, Result: result}
}

// ladderPathsVerifyBuild returns task 1's build at verify on attempt 1 past its two findings, at the base.
func ladderPathsVerifyBuild(f *passFixture) store.TaskBuild {
	return store.TaskBuild{Stage: StageVerify, Base: f.base, Attempt: 1, Revision: f.base, FindingPos: 2}
}

// ladderPathsReturned fails the test unless an implementer step that ended returned with status and the kept return
// result moves the build to orchestrate and climbs nothing, on a build with no decisions made and on one with three,
// and unless an orchestrator step that failed on it climbs nothing either: the orchestrator runs again under its next
// rerun, on the task's rung, with no needs files stored. The request's fallback, which names the request in a decision's
// record and a park, gives reason and carries the needs files wantNeeds.
func ladderPathsReturned(t *testing.T, status, result, reason string, wantNeeds []string) {
	t.Helper()
	for _, decisions := range []int64{0, 3} {
		f := newPassFixture(t)
		f.setBuild(ladderPathsImplementBuild(f.base, decisions))
		ladderClimbBefore(f, 1)
		returned := ladderPathsReturnedStep(status, result)
		move := Decide(View{Epic: passEpic, Task: f.task(), Step: returned})
		if move.Kind != ActMove || move.Next.Stage != StageOrchestrate {
			t.Fatalf("decision after %d decisions = %v %+v, want a move to orchestrate", decisions, move.Kind,
				move.Next)
		}
		ladderClimbExecute(f, move)
		if task := f.task(); task.Build.Stage != StageOrchestrate || task.Build.Attempt != 1 || len(task.Rungs) != 0 {
			t.Errorf("task build %+v rungs %+v, want orchestrate at attempt 1 with no rungs", task.Build, task.Rungs)
		}
		view := View{
			Epic: passEpic, Task: f.task(), Returned: returned,
			Step: &store.StepRow{ID: "orch-step", End: "failed", Reason: "claude exited"},
		}
		action := Decide(view)
		if action.Kind != ActMove || action.Next.Stage != StageOrchestrate ||
			action.Next.Rerun != f.task().Build.Rerun+1 {
			t.Fatalf("decision on a failed orchestrator = %v %+v, want the orchestrator run again", action.Kind,
				action.Next)
		}
		ladderClimbExecute(f, action)
		if task := f.task(); task.Build.Attempt != 1 || len(task.Rungs) != 0 || len(task.NeedsFiles) != 0 {
			t.Errorf("task build %+v rungs %+v needs files %v, want attempt 1 with no rungs and no needs files",
				task.Build, task.Rungs, task.NeedsFiles)
		}
		fallback := requestFallback(view)
		ladderPathsWantFail(t, fallback, reason)
		if !slices.Equal(fallback.NeedsFiles, wantNeeds) {
			t.Errorf("fallback NeedsFiles = %v, want %v", fallback.NeedsFiles, wantNeeds)
		}
	}
}

// TestTaskLadderFailurePathsRedHoldsAtBase: a red run whose conclusion holds at the base is a note, and the build moves on
// to implement. A checking version applies anyway, once its note is kept.
func TestTaskLadderFailurePathsRedHoldsAtBase(t *testing.T) {
	t.Parallel()
	t.Run("is a note and the build moves on to implement", func(t *testing.T) {
		t.Parallel()
		f := newPassFixture(t)
		f.setBuild(store.TaskBuild{Stage: StageRed, Base: f.base, Attempt: 1, Revision: f.base})
		view := View{Epic: passEpic, Run: ladderPathsHoldingRun(), Task: f.task()}
		note := taskLabel(view.Task.Seq) + " red: the conclusion holds at the base (exit 0)"
		want := Action{
			Kind: ActMove,
			Next: store.TaskBuild{
				Stage: StageImplement, Base: f.base, Attempt: 1, Revision: f.base, RedRun: passRunID(StageRed, 1),
			},
			Notes: []string{note},
			Tells: []string{note},
		}
		if got := Decide(view); !reflect.DeepEqual(got, want) {
			t.Errorf("decision = %+v, want %+v", got, want)
		}
	})
	t.Run("a checking version applies anyway once its note is kept", func(t *testing.T) {
		t.Parallel()
		f := newPassFixture(t)
		f.setBuild(store.TaskBuild{Stage: StageRed, Base: f.base, Attempt: 1, Revision: f.base})
		from := ladderClimbBefore(f, 1)
		ladderPathsCheckingVersion(f, from)
		version, ok := f.task().Checking()
		if !ok {
			t.Fatal("task has no checking version after its evidence changed")
		}
		note := taskLabel(f.task().Seq) + " red: the conclusion holds at the base (exit 0)"
		first := Decide(View{Epic: passEpic, Run: ladderPathsHoldingRun(), Task: f.task()})
		if first.Kind != ActMove || !reflect.DeepEqual(first.Notes, []string{note}) {
			t.Fatalf("decision before the note is kept = %v %+v, want the note %q", first.Kind, first.Notes, note)
		}
		ladderClimbExecute(f, first)
		f.addRun(passRunID(StageRed, 1), evidence.PhaseRed, f.base, 0, evidence.VerdictHolds)
		want := store.TaskVersionSettle{
			Version: version.Version,
			State:   store.VersionApplied,
			RedRun:  passRunID(StageRed, 1),
		}
		action := Decide(View{Epic: passEpic, Run: ladderPathsHoldingRun(), Task: f.task()})
		if action.Kind != ActSettleVersion || action.Settle == nil || *action.Settle != want {
			t.Fatalf("decision = %v %+v, want settling %+v applied", action.Kind, action.Settle, want)
		}
		ladderClimbExecute(f, action)
		task := f.task()
		if task.Build.Attempt != 1 || task.Status != taskOpen || len(task.Rungs) != 0 || task.Build.Failure != "" {
			t.Errorf(
				"task status %q attempt %d rungs %+v failure %q, want open at attempt 1 with no rungs and no failure",
				task.Status,
				task.Build.Attempt,
				task.Rungs,
				task.Build.Failure,
			)
		}
		if _, ok := task.Checking(); ok {
			t.Errorf("task still has a checking version after the red run settled it")
		}
	})
}

// TestTaskLadderFailurePathsReturned: an implementer step that ended returned is a request for the orchestrator however
// many decisions its build has made, and an orchestrator step that fails on it climbs no rung but runs again. The
// request's fallback names the status and summary of its return, carrying the files a needs_context return names.
func TestTaskLadderFailurePathsReturned(t *testing.T) {
	t.Parallel()
	t.Run("needs_context", func(t *testing.T) {
		t.Parallel()
		ladderPathsReturned(t, "needs_context",
			`{"status":"needs_context","summary":"the spec is short","needs_files":["thing.go"]}`,
			"returned needs_context: the spec is short", []string{"thing.go"})
	})
	t.Run("blocked", func(t *testing.T) {
		t.Parallel()
		ladderPathsReturned(t, "blocked", `{"status":"blocked","summary":"the gate is broken"}`,
			"returned blocked: the gate is broken", nil)
	})
}

// TestTaskLadderFailurePathsOrchestratorBlocked: an orchestrator that returned blocked on its implementer's blocked
// return climbs no rung: the task holds parked at orchestrate for the planner, on its rung.
func TestTaskLadderFailurePathsOrchestratorBlocked(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.setBuild(
		store.TaskBuild{Stage: StageOrchestrate, Base: f.base, Attempt: 1, Revision: f.base, Step: ladderPathsStep},
	)
	ladderClimbBefore(f, 1)
	orchestrator := &store.StepRow{
		ID: "orch-step", End: endReturned, Status: statusBlocked, Result: orchReturn(t, map[string]any{
			"status": "blocked", "evidence": "a.go:3 calls b", "reason": "the implementer could not finish",
		}),
	}
	action := Decide(View{
		Epic: passEpic, Task: f.task(), Step: orchestrator,
		Returned: ladderPathsReturnedStep("blocked", `{"status":"blocked","summary":"the gate cannot run"}`),
	})
	if action.Kind != ActPark || action.Next.Held != HeldParked {
		t.Fatalf("decision = %v %+v, want the build held parked", action.Kind, action.Next)
	}
	if !f.runner.execute(f.ctx, f.epic(), View{Epic: passEpic, Task: f.task()}, action) {
		t.Fatal("execute = false, want the park written")
	}
	task := f.task()
	if task.Build.Attempt != 1 || task.Build.Held != HeldParked || len(task.Rungs) != 0 {
		t.Errorf("task build %+v rungs %+v, want parked on rung 1 with no rung climbed", task.Build, task.Rungs)
	}
	if epic := f.epic(); epic.ParkClass != store.ParkClassTask || !strings.Contains(epic.Parked, "a.go:3 calls b") {
		t.Errorf("epic parked %q as %q, want a task park with the orchestrator's evidence", epic.Parked,
			epic.ParkClass)
	}
}

// TestTaskLadderFailurePathsOnlyConfirmedFindings: a review whose findings all settle dropped moves the build to the
// next gate, and only a confirmed finding climbs the task, moved by the finding at its gate.
func TestTaskLadderFailurePathsOnlyConfirmedFindings(t *testing.T) {
	t.Parallel()
	gates := []string{"lint", "security"}
	t.Run("dropped findings move to the next gate", func(t *testing.T) {
		t.Parallel()
		f := newPassFixture(t, gates...)
		f.setBuild(ladderPathsVerifyBuild(f))
		ladderClimbBefore(f, 1)
		task := f.task()
		task.Reviews = verifyReviews(1, "dropped", "dropped")
		action := Decide(View{Epic: passEpic, ReviewGates: gates, Task: task})
		if action.Kind != ActMove || action.Next.Stage != StageReview || action.Next.GatePos != 1 {
			t.Fatalf("decision = %v %+v, want a move to the review of gate 1", action.Kind, action.Next)
		}
		ladderClimbExecute(f, action)
		if after := f.task(); after.Build.Attempt != 1 || len(after.Rungs) != 0 {
			t.Errorf("task attempt %d rungs %+v, want attempt 1 with no rungs", after.Build.Attempt, after.Rungs)
		}
	})
	t.Run("a confirmed finding climbs the task at its gate", func(t *testing.T) {
		t.Parallel()
		f := newPassFixture(t, gates...)
		f.setBuild(ladderPathsVerifyBuild(f))
		ladderClimbBefore(f, 1)
		task := f.task()
		task.Reviews = verifyReviews(1, "dropped", "confirmed")
		action := Decide(View{Epic: passEpic, ReviewGates: gates, Task: task})
		ladderPathsWantFail(t, action, "confirmed: F2 claim two")
		move := action.Move
		if move.MovedBy != store.MovedByFinding || move.Gate != "lint" || move.Assertion != "F2 claim two" {
			t.Fatalf("move = %+v, want moved by %q at gate lint for F2 claim two", move, store.MovedByFinding)
		}
		ladderClimbExecute(f, action)
		ladderClimbEndedAt(f, 1)
		ladderNextTry(f, writerImplementer)
		ladderClimbCheck(f, 1, store.MovedByFinding)
	})
}
