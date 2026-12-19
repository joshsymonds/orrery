package build

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// approachCheckItem is the evidence item the change of approach in these tests sets: a conclusion neither the planner's
// item nor redCheckItem holds.
func approachCheckItem() evidence.Item {
	return evidence.Item{
		Capture: []string{"scripts/check"}, Limit: 60, Conclusion: "thing.go:3 and thing_test.go hold the field",
		Judge: "the judge", Kind: evidence.KindCapture,
	}
}

// steeredTurn kicks f's epic, as a steering conversation does, so the planner takes a turn, and completes that turn
// with plan.
func steeredTurn(t *testing.T, f *passFixture, plan store.PlannerTurnResult) {
	t.Helper()
	maker := store.Maker{By: store.MakerConversation, Session: "steering"}
	if err := f.store.KickEpic(f.ctx, passEpic, plan.Outline, maker, passClock()); err != nil {
		t.Fatalf("KickEpic: %v", err)
	}
	ladderRungTurn(t, f, plan)
}

// approachWithItem has the planner return one change_approach for task 1 of f that sets item as its evidence, and
// carries that action out.
func approachWithItem(t *testing.T, f *passFixture, item evidence.Item) {
	t.Helper()
	steeredTurn(t, f, store.PlannerTurnResult{
		Outline: "The change of approach", Outcome: "work",
		Actions: []store.EpicActionInput{{
			Kind: store.ActionChangeApproach, Task: 1, Deliverable: ladderRungDeliverable, Item: item,
			Reason: ladderRungReason,
		}},
	})
	ladderRungCarryApproach(t, f)
}

// versionState returns the state and refusal of version number of task, and fails the test when it is not stored.
func versionState(t *testing.T, task store.ChangeTask, number int64) (string, string) {
	t.Helper()
	for _, version := range task.Versions {
		if version.Version == number {
			return version.State, version.Refusal
		}
	}
	t.Fatalf("task has no version %d: %+v", number, task.Versions)
	return "", ""
}

// TestTaskVersionCheckingGreenAtTheBaseIsAccepted: a build on green while a version that changes the evidence is still
// checking, at a revision that is its base, as a task whose implementer made no commit is. The green run is held to the
// task's applied item, since a checking version is in force only for its red run, so the run the engine started is
// read back, and once it holds the task is accepted. Before, the build read its green run against the checking item,
// found it missing, and asked again for the run its id already named, which started nothing, so the task never moved.
func TestTaskVersionCheckingGreenAtTheBaseIsAccepted(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.carryRerun(redCheckRerun(t))
	if _, ok := f.task().Checking(); !ok {
		t.Fatal("no checking version after the rerun that changes the evidence")
	}
	f.setBuild(store.TaskBuild{Stage: StageGreen, Base: f.base, Attempt: 1, Revision: f.base})

	f.pass()
	green := f.lastCheck()
	if want := f.checkID(StageGreen, 1, 0); green.ID != want || green.Revision != f.base {
		t.Fatalf("green run %s at %s, want %s at the base %s", green.ID, green.Revision, want, f.base)
	}
	f.finishCheck(green.ID, store.NodeCheckEnd{Exit: 0})
	runs := len(f.checks.runs)
	f.pass()

	task := f.task()
	if task.Status != taskDone || task.Build.Review != ReviewUnreviewed ||
		store.OrdinaryCandidate(f.receipts(), task)[0].ID != green.ID {
		t.Errorf("task status %q review %q green run %q, want done, unreviewed, with green run %s", task.Status,
			task.Build.Review, store.OrdinaryCandidate(f.receipts(), task)[0].ID, green.ID)
	}
	if got := len(f.checks.runs) - runs; got != 0 {
		t.Errorf("RunTask calls after the green run held = %d, want 0", got)
	}
}

// TestTaskVersionChangeOfApproachSupersedesACheckingVersion: an orchestrator's rerun that changes the evidence leaves
// version 2 checking at red, and the planner's change of approach, which sets evidence too, arrives before that red run
// settles it. The change of approach is the version in force: version 2 is refused as superseded by version 3, the
// build moves to red under the new try, and the red run judges version 3's item and settles it applied.
func TestTaskVersionChangeOfApproachSupersedesACheckingVersion(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.carryRerun(redCheckRerun(t))
	approachWithItem(t, f, approachCheckItem())

	task := f.task()
	if state, refusal := versionState(t, task, 2); state != store.VersionRefused ||
		refusal != "superseded by version 3" {
		t.Errorf("version 2 is %q with refusal %q, want refused as superseded by version 3", state, refusal)
	}
	checking, ok := task.Checking()
	if !ok || checking.Version != 3 {
		t.Fatalf("Checking() = %+v, %t, want version 3", checking, ok)
	}

	starts := len(f.steps.starts)
	f.pass()
	if got := len(f.steps.starts) - starts; got != 0 {
		t.Errorf("steps started = %d, want none before version 3's red run", got)
	}
	attempt := f.task().Build.Attempt
	red := f.lastCheck()
	if want := f.checkID(
		StageRed,
		attempt,
		0,
	); red.ID != want ||
		red.Path != store.OrdinaryReceiptPath(1, f.task().Generation, StageRed, 0) {
		t.Fatalf("last run %+v, want red %s", red, want)
	}
	f.finishCheck(red.ID, store.NodeCheckEnd{Exit: 1})
	f.pass()

	task = f.task()
	if state, _ := versionState(t, task, 3); state != store.VersionApplied {
		t.Errorf("version 3 is %q, want applied", state)
	}
	if task.Evidence.Conclusion != approachCheckItem().Conclusion {
		t.Errorf("task evidence %q, want version 3's %q", task.Evidence.Conclusion, approachCheckItem().Conclusion)
	}
	if _, ok = task.Checking(); ok {
		t.Errorf("task still has a checking version: %+v", task.Versions)
	}
}

// TestTaskVersionCheckingVersionRunsRedAfterASendBack: an orchestrator's rerun that changes the evidence leaves version
// 2 checking at red, and the planner sends the task back before that red run settles it. The reopened build is at
// implement, and a checking version runs its red before any implementer, whichever unit wrote it, so version 2 is
// settled and applied, and its item is the one the try works to.
func TestTaskVersionCheckingVersionRunsRedAfterASendBack(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.carryRerun(redCheckRerun(t))
	steeredTurn(t, f, store.PlannerTurnResult{
		Outline: "Send it back", Outcome: "work",
		Actions: []store.EpicActionInput{{Kind: store.ActionSendBack, Task: 1, Reason: sendBackReason}},
	})
	f.carryPendingSendBack()
	if build := f.task().Build; build.Stage != StageImplement {
		t.Fatalf("build after the send_back = %+v, want implement", build)
	}

	starts := len(f.steps.starts)
	f.pass()
	if got := len(f.steps.starts) - starts; got != 0 {
		t.Errorf("steps started = %d, want none before version 2's red run", got)
	}
	task := f.task()
	red := f.lastCheck()
	if want := ordinaryCheckID(passEpic, task, task.Build.Rerun); red.ID != want {
		t.Fatalf("last run %+v, want red %s", red, want)
	}
	f.finishCheck(red.ID, store.NodeCheckEnd{Exit: 1})
	f.pass()

	task = f.task()
	if state, _ := versionState(t, task, 2); state != store.VersionApplied {
		t.Errorf("version 2 is %q, want applied", state)
	}
	if task.Evidence.Conclusion != redCheckItem().Conclusion {
		t.Errorf("task evidence %q, want version 2's %q", task.Evidence.Conclusion, redCheckItem().Conclusion)
	}
}
