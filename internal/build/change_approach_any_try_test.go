package build

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// The invented values the any-try tests give: the deliverable and reason of the planner's change of approach, and the
// failure the climb onto rung 4 records.
const (
	anyTryDeliverable = "The thing holds through the other route."
	anyTryReason      = "the first route cannot hold the field"
	anyTryFailure     = "returned blocked: the first route fails"
)

// anyTryRunningFixture returns a fixture whose task 1 climbed from its first try onto rung 4 with a change of approach
// stored, and whose implementer on rung 4 is running. The climb adds the trigger T1-approach, so the planner's turn that
// changes the approach is due, while the unit runs.
func anyTryRunningFixture(t *testing.T) *passFixture {
	t.Helper()
	f := newPassFixture(t)
	from := store.TaskBuild{Stage: StageImplement, Base: f.base, Attempt: 3, Revision: f.base}
	f.setBuild(from)
	deliverable := "the first route"
	version := store.TaskVersionInput{
		Source:      store.SourceApproach,
		Reason:      "the first route",
		Deliverable: &deliverable,
	}
	move := store.RungMove{MovedBy: store.MovedByCannotMeet, Cause: anyTryFailure}
	ended := from
	ended.Stage = "orchestrate"
	ended.Failure = move.Cause
	ended.Held = "parked"
	if err := f.store.EndTry(f.ctx, passEpic, 1, from, ended, move, "the planner writes the change of approach", nil,
		passClock()); err != nil {
		t.Fatalf("EndTry of try 3: %v", err)
	}
	to := store.ClimbedBuild(ended, 4, move.Cause)
	if err := f.store.StartTry(f.ctx, passEpic, 1, ended, to, store.RungApproach, &version, nil,
		passClock()); err != nil {
		t.Fatalf("StartTry of try 4 under approach: %v", err)
	}
	f.retry()
	f.pass()
	f.pass()
	if got := f.lastStart().ID; got != passStep(StageImplement, 4, 0) {
		t.Fatalf("last start %s, want the implementer on rung %d", got, 4)
	}
	return f
}

// anyTryChangeWhileRunning has the planner return one change_approach for task 1 of f, with item as its evidence item, and
// carries that action out while the task's unit runs.
func anyTryChangeWhileRunning(t *testing.T, f *passFixture, item evidence.Item) {
	t.Helper()
	ladderRungTurn(t, f, store.EpicPlan{
		Outline: "The change of approach", Outcome: "work",
		Actions: []store.EpicActionInput{{
			Kind: store.ActionChangeApproach, Task: 1, Deliverable: anyTryDeliverable, Item: item, Reason: anyTryReason,
		}},
	})
	ladderRungCarryApproach(t, f)
}

// TestChangeApproachAnyTryNextUnitRunsRedUnderTheNewVersion checks that a change of approach taken while the task's unit runs
// on rung 4 ends that try: the build starts rung 5 with no step, the change's checking version moves the build to red at the
// base, and the implementer runs after that red run, on rung 5, under the new version.
func TestChangeApproachAnyTryNextUnitRunsRedUnderTheNewVersion(t *testing.T) {
	t.Parallel()
	f := anyTryRunningFixture(t)
	running := f.lastStart().ID
	anyTryChangeWhileRunning(t, f, redCheckItem())
	task := f.task()
	if build := task.Build; build.Attempt != 5 || build.Stage != StageImplement || build.Step != "" ||
		build.Refs != "" {
		t.Fatalf("build %+v after the change, want the next try on rung 5 at implement with no step", build)
	}
	if _, ok := task.Checking(); !ok {
		t.Fatal("Checking() = false after a change that sets the evidence, want the version checking")
	}

	// The red run judges the checking version's evidence, so it is stored under that evidence before the pass that moves the
	// build to red, as the engine stores it: the fake runner would otherwise start it under the task's applied evidence.
	red := passRunID(StageRed, 5)
	addCheckingRun(f, red, evidence.VerdictFails)
	f.pass()
	if build := f.task().Build; build.Stage != StageImplement || build.Attempt != 5 {
		t.Fatalf("build stage %q attempt %d, want the red run settled and the implementer due on rung 5",
			build.Stage, build.Attempt)
	}
	if _, ok := f.task().Checking(); ok {
		t.Fatal("Checking() = true after red settled the version, want it applied")
	}
	if got := f.task().Build.RedRun; got != red {
		t.Fatalf("red run of the build = %q, want %s", got, red)
	}
	f.pass()
	f.pass()
	if got := f.lastStart().ID; got != passStep(StageImplement, 5, 0) || got == running {
		t.Errorf("last start %s, want the implementer on rung 5 in place of %s", got, running)
	}
}

// TestChangeApproachAnyTryNextUnitRunsUnderTheNewVersion checks that a change of approach taken while the task's unit runs on
// rung 4, with no evidence to change, starts rung 5 and runs its implementer straight away under the new version, with no red
// run.
func TestChangeApproachAnyTryNextUnitRunsUnderTheNewVersion(t *testing.T) {
	t.Parallel()
	f := anyTryRunningFixture(t)
	runs := len(f.evidence.runs)
	anyTryChangeWhileRunning(t, f, evidence.Item{})
	if build := f.task().Build; build.Attempt != 5 || build.Stage != StageImplement || build.Step != "" {
		t.Fatalf("build %+v after the change, want the next try on rung 5 at implement with no step", build)
	}

	f.pass()
	f.pass()
	if got := f.lastStart().ID; got != passStep(StageImplement, 5, 0) {
		t.Errorf("last start %s, want the implementer on rung 5", got)
	}
	if got := len(f.evidence.runs); got != runs {
		t.Errorf("evidence runs = %d, want none started: the version changes no evidence", got-runs)
	}
}
