package build

import (
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// The invented values the approach tests use: the number of the version a change of approach stores in the view tests,
// and the reason and deliverable of the change the runner test stores.
const (
	ladderApproachWaitNumber      = 2
	ladderApproachWaitReason      = "the approach names the field it needs"
	ladderApproachWaitDeliverable = "The thing holds through the field."
)

// ladderApproachWaitBuild returns a build of task 3 in stage on attempt, with a red run held and no step, refs or run
// begun.
func ladderApproachWaitBuild(stage string, attempt int64) store.TaskBuild {
	return store.TaskBuild{Stage: stage, Base: decideBranch, Attempt: attempt, RedRun: "red-run"}
}

// ladderApproachWaitView returns the view of open task 3 of decideEpic on build, with versions stored and no step.
func ladderApproachWaitView(build store.TaskBuild, versions ...store.TaskVersion) View {
	task := store.EpicTask{Seq: 3, Files: []string{"a.go"}, Status: taskOpen, Build: build, Versions: versions}
	return View{Epic: decideEpic, Task: task}
}

// ladderApproachWaitOn returns view with its task's ladder set to rungs.
func ladderApproachWaitOn(view View, rungs ...store.TaskRung) View {
	view.Task.Rungs = rungs
	return view
}

// ladderApproachWaitClimbed is the ladder of a task that climbed from rung 3 onto the approach rung, by the orchestrator's
// fail decision: rung 3 ended failed, and rung 4 is the approach rung the climb moved the task onto.
func ladderApproachWaitClimbed() []store.TaskRung {
	return []store.TaskRung{
		{Rung: 3, Kind: store.RungOrchestrator, Outcome: store.RungFailed},
		{Rung: 4, Kind: store.RungApproach, MovedBy: store.MovedByFailDecision},
	}
}

// ladderApproachWaitVersion returns a change of approach in state, as the planner's change_approach stores it.
func ladderApproachWaitVersion(state string) store.TaskVersion {
	return store.TaskVersion{Version: ladderApproachWaitNumber, Source: store.SourceApproach, State: state}
}

// TestTaskLadderApproachWaitsForVersion: a task that climbed onto the approach rung starts no unit until the planner's
// change of approach is stored. An applied version starts its implementer as on any try, a checking version moves the
// build to red at the base, and a refused version does not wait again. A try the approach climb did not start, one
// after the first approach rung, and a build in another stage, decides as it did before.
func TestTaskLadderApproachWaitsForVersion(t *testing.T) {
	t.Parallel()
	movedRed := ladderApproachWaitBuild(StageImplement, 4)
	movedRed.Stage = StageRed
	review := ladderApproachWaitView(ladderApproachWaitBuild(StageReview, 4))
	review.ReviewGates = []string{"review"}
	reviewStep := StepID(decideEpic, 3, StageReview, 4, 0, 0, 0)
	for _, tc := range []struct {
		name string
		view View
		want Action
	}{
		{
			"implement waits with no version", ladderApproachWaitOn(ladderApproachWaitView(
				ladderApproachWaitBuild(StageImplement, 4)), ladderApproachWaitClimbed()...),
			Action{Kind: ActNone},
		},
		{
			"red waits with no run", ladderApproachWaitOn(
				ladderApproachWaitView(ladderApproachWaitBuild(StageRed, 4)), ladderApproachWaitClimbed()...),
			Action{Kind: ActNone},
		},
		{
			"a second approach rung with no version does not wait", ladderApproachWaitOn(
				ladderApproachWaitView(ladderApproachWaitBuild(StageImplement, 5)),
				append(ladderApproachWaitClimbed(), store.TaskRung{Rung: 5, Kind: store.RungApproach})...),
			Action{Kind: ActSnapshot},
		},
		{
			"an applied version starts the snapshot", ladderApproachWaitView(
				ladderApproachWaitBuild(StageImplement, 4),
				ladderApproachWaitVersion(store.VersionApplied)),
			Action{Kind: ActSnapshot},
		},
		{
			"a checking version moves to red", ladderApproachWaitView(
				ladderApproachWaitBuild(StageImplement, 4),
				ladderApproachWaitVersion(store.VersionChecking)),
			Action{Kind: ActMove, Next: movedRed},
		},
		{
			"a refused version does not wait again", ladderApproachWaitView(
				ladderApproachWaitBuild(StageImplement, 4),
				ladderApproachWaitVersion(store.VersionRefused)),
			Action{Kind: ActSnapshot},
		},
		{
			"rung 5 with no version does not wait", ladderApproachWaitView(
				ladderApproachWaitBuild(StageImplement, 5)),
			Action{Kind: ActSnapshot},
		},
		{
			"rung 3 with no version does not wait", ladderApproachWaitView(
				ladderApproachWaitBuild(StageImplement, 3)),
			Action{Kind: ActSnapshot},
		},
		{
			"a review on rung 4 is not held", review,
			Action{Kind: ActStartStep, Unit: StageReview, ID: reviewStep},
		},
	} {
		if got := Decide(tc.view); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: Decide = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// ladderApproachWaitCheckLastStart fails the test unless the last step f's runner started is id.
func ladderApproachWaitCheckLastStart(f *passFixture, id string) {
	f.t.Helper()
	if len(f.steps.starts) == 0 {
		f.t.Fatalf("no step started, want %s", id)
	}
	if got := f.lastStart().ID; got != id {
		f.t.Errorf("last start %s, want %s", got, id)
	}
}

// TestTaskLadderApproachRunsTwoAttempts: a task whose try ends with the epic parked for the planner starts no step until
// the planner's change of approach is stored, which starts its try under approach with the change's version. That try runs
// under the version, and when it fails the orchestrator's rerun starts the next try with no wait and no second version.
func TestTaskLadderApproachRunsTwoAttempts(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.writeRoles("orchestrator = \"" + orchAgent + "\"\nplanner = \"" + plannerAgent + "\"\n")
	f.setBuild(store.TaskBuild{Stage: StageGreen, Base: f.base, Attempt: 3, Revision: f.base})
	ladderClimbExecute(f, Action{
		Kind: ActFail, Reason: "the orchestrator's attempt failed the gate",
		Park: "the planner writes the change of approach",
	})
	ladderClimbEndedAt(f, 3)

	started := len(f.steps.starts)
	f.pass()
	if got := len(f.steps.starts); got != started {
		t.Errorf("steps started = %d while awaiting the change of approach, want none", got-started)
	}
	ladderRungRecarve(t, f, []string{ladderRungFile}, nil)
	f.pass()
	ladderApproachWaitCheckLastStart(f, passStep(StageImplement, 4, 0))

	f.setStep(passStep(StageImplement, 4, 0), endChecksFailed, "")
	f.pass()
	ladderClimbEndedAt(f, 4)
	ladderNextTry(f, writerImplementer)
	ladderApproachWaitCheckLastStart(f, passStep(StageImplement, 5, 0))
	if n := len(f.task().Versions); n != 1 {
		t.Errorf("task has %d versions, want the change of approach's alone", n)
	}

	f.setStep(passStep(StageImplement, 5, 0), endChecksFailed, "")
	f.pass()
	ladderClimbEndedAt(f, 5)
}
