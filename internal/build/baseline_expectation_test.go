package build

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// Every completed measurement reaches the Engineer, whatever the planner
// predicted. The exit and output are facts to assess, never a routing rule.
func TestCompletedBaselineAdvances(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, want, output string
		exit               int
	}{
		{"as planned", "missing", "test missing", 0},
		{"another output", "missing", "test passed", 0},
		{"failure where a pass was planned", "control", "control", 1},
		{"undeclared pass", "", "test passed", 0},
		{"no tests", "", "no tests to run", 0},
		{"red", "", "failed", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			red := store.TaskBuild{Stage: StageRed, Base: decideBranch}
			view := ordinaryView(red, endedCheck("receipt", decideBranch, tc.exit, tc.output))
			view.Task.Evidence.BaselineShows = tc.want
			a := Decide(view)
			if a.Kind != ActMove || a.Next.Stage != StageImplement || a.Next.Held != "" || len(a.Tells) > 0 {
				t.Fatalf("expected the Engineer without a wake, got %+v", a)
			}
		})
	}
}

func TestPassingBaselinesReachTheEngineerTogether(t *testing.T) {
	t.Parallel()
	plan := passPlan()
	plan.Tasks[0].AdditionalEvidence = []evidence.Item{redCheckItem()}
	plan.Tasks[0].AdditionalEvidence[0].BaselineShows = "planned output"
	f := newPlanFixture(t, plan)
	f.pass()
	first, second := f.checks.runs[0], f.checks.runs[1]
	f.finishCheck(first.ID, store.NodeCheckEnd{Stdout: "no tests to run"})
	f.finishCheck(second.ID, store.NodeCheckEnd{Stdout: "other output"})
	f.pass()
	task := f.task()
	if task.Build.Stage != StageImplement || task.Park.Parked() || len(f.steps.starts) != 1 ||
		len(f.pendingTriggers()) != 0 || len(f.checks.runs) != 2 {
		t.Fatalf("expected one writer and no planner wake, got build %+v, park %+v", task.Build, task.Park)
	}
	prompt := f.lastStart().Prompt
	for _, want := range []string{first.ID, second.ID, "no tests to run", "other output"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("brief lacks %q", want)
		}
	}
}

// A checking version keeps its explicit controls. The exit decides them, and
// their output is left for the Engineer to read.
func TestCheckingControls(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		pos      int64
		declared string
		end      store.NodeCheck
		held     string
	}{
		{"failing primary", 0, "", store.NodeCheck{Exit: 1}, ""},
		{"passing primary", 0, "", store.NodeCheck{}, HeldParked},
		{"passing primary with a prediction", 0, "ok", store.NodeCheck{Stdout: "ok"}, HeldParked},
		{"declared control with other output", 1, "ok", store.NodeCheck{Stdout: "reworded"}, ""},
		{"declared control fails", 1, "ok", store.NodeCheck{Exit: 1, Stdout: "ok"}, HeldParked},
		{"declared control times out", 1, "ok", store.NodeCheck{TimedOut: true}, HeldParked},
		{"undeclared sibling passes", 1, "", store.NodeCheck{}, HeldParked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			check := tc.end
			check.ID, check.Revision, check.State = "receipt", decideBranch, store.NodeEnded
			view := ordinaryView(store.TaskBuild{Stage: StageRed, Base: decideBranch, ProofPos: tc.pos}, &check)
			control := redCheckItem()
			control.BaselineShows = tc.declared
			view.Task.Evidence.BaselineShows = tc.declared
			view.Task.AdditionalEvidence = []evidence.Item{control, redCheckItem()}
			view.Task.Versions = []store.TaskVersion{{Version: 2, State: store.VersionChecking}}
			a := Decide(view)
			next := tc.pos
			if tc.held == "" {
				next++
			}
			if a.Next.Held != tc.held || a.Next.ProofPos != next || a.Next.Stage != StageRed ||
				tc.held != "" && (a.Kind != ActPark || !strings.Contains(a.Reason, "receipt")) {
				t.Fatalf("got %+v, want hold %q at position %d", a, tc.held, next)
			}
		})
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
