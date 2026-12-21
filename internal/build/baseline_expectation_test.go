package build

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestBaselinePrediction(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, want, output string
		exit               int
		advance            bool
	}{
		{"as planned", "missing", "test missing", 0, true},
		{"unexpected pass", "missing", "test passed", 0, false},
		{"unexpected failure", "control", "control", 1, false},
		{"undeclared", "", "test passed", 0, false},
		{"red", "", "failed", 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			red := store.TaskBuild{Stage: StageRed, Base: decideBranch}
			view := ordinaryView(red, endedCheck("receipt", decideBranch, tc.exit, tc.output))
			view.Task.Evidence.BaselineShows = tc.want
			a := Decide(view)
			if tc.advance {
				if a.Kind != ActMove || a.Next.Stage != StageImplement || len(a.Tells) > 0 {
					t.Fatalf("expected advance without a wake, got %+v", a)
				}
			} else if a.Kind != ActPark || !strings.Contains(a.Reason, "receipt") ||
				!strings.Contains(a.Reason, tc.want) {
				t.Fatalf("expected planner reassessment with the receipt, got %+v", a)
			}
		})
	}
}

func TestUnexpectedBaselinesTravelTogether(t *testing.T) {
	t.Parallel()
	plan := passPlan()
	plan.Tasks[0].AdditionalEvidence = []evidence.Item{redCheckItem()}
	f := newPlanFixture(t, plan)
	f.pass()
	first, second := f.checks.runs[0], f.checks.runs[1]
	f.finishCheck(first.ID, store.NodeCheckEnd{})
	f.finishCheck(second.ID, store.NodeCheckEnd{})
	f.pass()
	task := f.task()
	if task.Build.Stage != StageImplement || !task.Park.Parked() || len(f.steps.starts) != 0 ||
		len(f.pendingTriggers()) != 1 || !strings.Contains(task.Park.Reason, first.ID) ||
		!strings.Contains(task.Park.Reason, second.ID) {
		t.Fatalf("expected one decision on both receipts before writing, got %+v", task.Park)
	}
	ladderRungTurn(t, f, store.PlannerTurnResult{
		Outcome: "work", Outline: "Resume the task",
		Actions: []store.EpicActionInput{{Kind: store.ActionRetryTask, Task: 1, Reason: "Both controls expected"}},
	})
	ladderRungCarryApproach(t, f)
	f.pass()
	if len(f.checks.runs) != 2 || len(f.steps.starts) != 1 || f.task().Park.Parked() {
		t.Fatalf("unexpected work after reassessment, got %+v", f.task().Build)
	}
}

func TestCheckingWithPreservedControl(t *testing.T) {
	t.Parallel()
	plan := passPlan()
	control := redCheckItem()
	control.BaselineShows = "control passed"
	plan.Tasks[0].AdditionalEvidence = []evidence.Item{control}
	f := newPlanFixture(t, plan)
	f.setBuild(store.TaskBuild{Stage: StageImplement, Base: f.base, Attempt: 1})
	approachWithItem(t, f, approachCheckItem())
	f.pass()
	f.finishCheck(f.checks.runs[0].ID, store.NodeCheckEnd{Exit: 1})
	f.finishCheck(f.checks.runs[1].ID, store.NodeCheckEnd{Stdout: "control passed"})
	f.pass()
	if task := f.task(); task.Version != 2 || task.Park.Parked() || len(f.checks.runs) != 2 ||
		len(f.steps.starts) != 1 {
		t.Fatalf("unchanged control blocked the new failing primary: %+v %+v", task.Build, task.Park)
	}
}

func TestSurprisesBeforeInterruptedCapture(t *testing.T) {
	t.Parallel()
	slots := make([]View, 0, 3)
	for i := range 3 {
		red := store.TaskBuild{Stage: StageRed, Base: decideBranch, ProofPos: int64(i)}
		v := ordinaryView(red, endedCheck([]string{"one", "two", "three"}[i], decideBranch, 0, ""))
		v.Task.AdditionalEvidence = []evidence.Item{redCheckItem(), redCheckItem()}
		slots = append(slots, v)
	}
	slots[2].ordinaryCheck.NotRun = store.LostAtRestart
	a := jointBaselineDecision(slots)
	if a.Kind != ActPark || a.Next.ProofPos != 2 || !strings.Contains(a.Reason, "check one") ||
		!strings.Contains(a.Reason, "check two") {
		t.Fatalf("expected one decision before retrying the interrupted check, got %+v", a)
	}
}
