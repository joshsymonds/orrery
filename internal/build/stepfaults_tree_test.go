package build

import (
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// treeFaultStep returns the step of an implement unit's build that ended failed naming store.StepFaultTree, with reason
// as its read error.
func treeFaultStep(reason string) *store.StepRow {
	return &store.StepRow{ID: "impl-step", End: "failed", Fault: store.StepFaultTree, Reason: reason}
}

// TestStepFaultsReachTheCallerTreeBuildRerunsFault decides an implement unit whose step ended failed naming
// store.StepFaultTree: the unit reruns free under its next rerun, as a start or grant fault does.
func TestStepFaultsReachTheCallerTreeBuildRerunsFault(t *testing.T) {
	t.Parallel()
	implement := store.TaskBuild{Stage: StageImplement, Base: decideBranch, Attempt: 1, Step: "impl-step"}
	runDecideCases(t, Decide, []decideCase{
		{
			name: "an implementer whose worktree's tree could not be read reruns free",
			view: View{
				Epic: decideEpic, Now: faultNow(), Step: treeFaultStep("git in /wt: read failed"),
				Task: store.ChangeTask{Seq: 3, Build: implement},
			},
			want: faultRerunOf(implement, faultWait, "implement tree"),
		},
	})
}

// TestStepFaultsReachTheCallerTreeBuildHandsOnRepeat decides an implement unit whose tree fault repeats on its free rerun
// with nothing changed in the worktree: the second such fault parks the task for the planner, with the read error in the
// park's reason.
func TestStepFaultsReachTheCallerTreeBuildHandsOnRepeat(t *testing.T) {
	t.Parallel()
	build := store.TaskBuild{Stage: StageImplement, Base: decideBranch, Attempt: 1, Step: "impl-step"}
	const readErr = "git in /wt: read failed"
	step := treeFaultStep(readErr)
	view := faultView(build, store.TaskFault{})
	view.Tree = "tree-a"
	first := stepFault(view, step)
	if want := faultRerunOf(build, faultWait, "implement tree tree tree-a"); !reflect.DeepEqual(first, want) {
		t.Fatalf("first tree fault = %+v, want %+v", first, want)
	}
	again := faultView(first.Next, *first.Fault)
	again.Tree = "tree-a"
	got := stepFault(again, step)
	parked := first.Next
	parked.Held = HeldParked
	const ended = "implement could not read its worktree's tree: " + readErr
	if got.Kind != ActPark || !strings.HasSuffix(got.Reason, ended) {
		t.Errorf("second tree fault = %+v, want a park for the planner whose reason ends %q", got, ended)
	}
	if !reflect.DeepEqual(got.Next, parked) {
		t.Errorf("parked build = %+v, want %+v", got.Next, parked)
	}
}
