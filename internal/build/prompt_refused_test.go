package build

import (
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// promptRefusedReason is the reason an invented step's refusal gives: the prompt's bytes and its largest sections.
const promptRefusedReason = "prompt is 300412 bytes; largest sections: known failures 120411, history 98002"

// promptRefusedStep returns the step of a unit's build that ended failed naming store.StepFaultPrompt, with
// promptRefusedReason as its reason.
func promptRefusedStep() *store.StepRow {
	return &store.StepRow{ID: "unit-step", End: "failed", Fault: store.StepFaultPrompt, Reason: promptRefusedReason}
}

// TestPromptRefusedStepRerunsFreeOnce decides an implement unit and an orchestrate unit whose step ended failed naming
// store.StepFaultPrompt: each reruns free once under its next rerun, with the fault stored as the task's fault, and
// spends no attempt.
func TestPromptRefusedStepRerunsFreeOnce(t *testing.T) {
	t.Parallel()
	for _, build := range []store.TaskBuild{
		{Stage: StageImplement, Base: decideBranch, Attempt: 1, Step: "unit-step"},
		{Stage: StageOrchestrate, Base: decideBranch, Attempt: 3, Rerun: 2, Decisions: 1, Step: "unit-step"},
	} {
		view := faultView(build, store.TaskFault{})
		view.Step = promptRefusedStep()
		got := Decide(view)
		want := faultRerunOf(build, faultWait, build.Stage+" prompt")
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s prompt fault = %+v, want %+v", build.Stage, got, want)
		}
	}
}

// TestPromptRefusedStepParksWhenNothingChanged decides an implement unit whose prompt was refused again on its free
// rerun with nothing changed: the task parks held for the planner, and its reason gives that the unit was refused its
// prompt as too long and the step's reason.
func TestPromptRefusedStepParksWhenNothingChanged(t *testing.T) {
	t.Parallel()
	build := store.TaskBuild{Stage: StageImplement, Base: decideBranch, Attempt: 1, Step: "unit-step"}
	first := Decide(View{
		Epic: decideEpic, Now: faultNow(), Step: promptRefusedStep(), Task: store.ChangeTask{Seq: 3, Build: build},
	})
	if first.Kind != ActFault || first.Fault == nil {
		t.Fatalf("first prompt fault = %+v, want a free rerun", first)
	}
	view := faultView(first.Next, *first.Fault)
	view.Step = promptRefusedStep()
	got := Decide(view)
	parked := first.Next
	parked.Held = HeldParked
	if got.Kind != ActPark || !reflect.DeepEqual(got.Next, parked) {
		t.Fatalf("repeated prompt fault = %+v, want a park of build %+v", got, parked)
	}
	for _, part := range []string{"refused its prompt as too long", promptRefusedReason} {
		if !strings.Contains(got.Reason, part) {
			t.Errorf("park reason = %q, want it to hold %q", got.Reason, part)
		}
	}
}
