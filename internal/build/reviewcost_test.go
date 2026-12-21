package build

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// reviewCostStore is a Store that holds the steps labeled with a task, or fails to read them with err, and the epic's
// base run, or fails to read it with baseErr. When baseCalls is set, BaseCost counts its calls in it. Only
// LabelledSteps and BaseCost are called; any other method panics on the nil Store it embeds.
type reviewCostStore struct {
	Store
	steps     []store.StepRow
	err       error
	base      []store.NodeCheck
	baseErr   error
	baseCalls *int
}

// LabelledSteps returns the steps the fake holds, or its error.
func (f reviewCostStore) LabelledSteps(context.Context, string, string) ([]store.StepRow, error) {
	return f.steps, f.err
}

// BaseCost returns the base run's checks the fake holds, or its error, and counts the call.
func (f reviewCostStore) BaseCost(context.Context, string) ([]store.NodeCheck, error) {
	if f.baseCalls != nil {
		*f.baseCalls++
	}
	return f.base, f.baseErr
}

// reviewEpic is briefEpic with one more enabled task-stage reviewer, named name, that sets gate_output when gateOutput
// is true, and whose only review gate it is.
func reviewEpic(name string, gateOutput bool) store.ChangeRow {
	epic := briefEpic()
	epic.ReviewGates = []string{name}
	epic.Reviewers = append(epic.Reviewers, reviewers.Reviewer{
		Name: name, Enabled: true, Stage: []string{reviewers.StageTask},
		MustNot: []string{"The change adds a slow test."}, Model: "sonnet", Limit: 1800, GateOutput: gateOutput,
	})
	return epic
}

// gateStep returns an implementer step that ran its gate once per stdout, in order.
func gateStep(stdouts ...string) store.StepRow {
	row := store.StepRow{Schema: ImplementerSchema, End: endDone}
	for index, stdout := range stdouts {
		round := index + 1
		row.LoopRound = round
		row.Checks = append(row.Checks,
			store.StepCheck{Round: round, Name: "head", OK: true, Revision: "rev1"},
			store.StepCheck{Round: round, Name: "owned", OK: true},
			store.StepCheck{Round: round, Name: gateCheck, OK: round == len(stdouts), Stdout: stdout},
		)
	}
	return row
}

// TestReviewersHaveNoRepository_TaskStageGateOutputGivesThePassedGate: a gate_output reviewer's prompt carries as its
// candidate the last gate run of the task's newest implementer step, the run its commit passed, and not an earlier
// round, an earlier implementer step or another kind of step.
func TestReviewersHaveNoRepository_TaskStageGateOutputGivesThePassedGate(t *testing.T) {
	t.Parallel()
	steps := []store.StepRow{
		gateStep("test-budget: internal/old 90 cpu-s > 40 (+125%)\n"),
		gateStep(
			"test-budget: internal/store 330 cpu-s > 160 (+106%), over twice its baseline\n",
			"test-budget: internal/store 212 cpu-s > 160 (+33%)\ncheck-changed: OK after 97s of its 240s budget\n",
		),
		{Schema: OrchestratorSchema, End: endDone, Checks: []store.StepCheck{
			{Name: gateCheck, Stdout: "test-budget: internal/orchestrated 1 cpu-s, no baseline\n"},
		}},
	}
	task := briefTask()
	task.Build = store.TaskBuild{Stage: StageReview, Base: "base1", Revision: "rev1"}
	runner := New(Config{Store: reviewCostStore{steps: steps}})
	start, err := runner.reviewStart(context.Background(), reviewEpic("rigor", true), task, "review-1")
	if err != nil {
		t.Fatalf("reviewStart: %v", err)
	}
	want := strings.Join([]string{
		"candidate run: gate",
		"stdout:",
		"test-budget: internal/store 212 cpu-s > 160 (+33%)",
		"check-changed: OK after 97s of its 240s budget",
		"stderr: (empty)",
		"base: the epic's base run did not run or has not ended.",
	}, "\n")
	if !strings.HasSuffix(start.Prompt, "\n"+want) {
		t.Fatalf("review prompt does not end with\n%s\nprompt:\n%s", want, start.Prompt)
	}
}

// TestReviewersHaveNoRepository_TaskStageGateOutputNoPassedGateRunSaysSo: a gate_output reviewer whose task has no
// implementer gate run, or whose steps cannot be read, is told the change has no kept gate run.
func TestReviewersHaveNoRepository_TaskStageGateOutputNoPassedGateRunSaysSo(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		store reviewCostStore
	}{
		{name: "no steps", store: reviewCostStore{}},
		{name: "implementer without a gate run", store: reviewCostStore{steps: []store.StepRow{gateStep()}}},
		{name: "steps unreadable", store: reviewCostStore{err: errors.New("disk gone")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			task := briefTask()
			task.Build = store.TaskBuild{Stage: StageReview, Base: "base1", Revision: "rev1"}
			start, err := New(Config{Store: tc.store}).reviewStart(
				context.Background(), reviewEpic("rigor", true), task, "r")
			if err != nil {
				t.Fatalf("reviewStart: %v", err)
			}
			want := "candidate: the change has no kept gate run.\n" +
				"base: the epic's base run did not run or has not ended."
			if !strings.HasSuffix(start.Prompt, "\n"+want) {
				t.Fatalf("review prompt does not end with\n%s\nprompt:\n%s", want, start.Prompt)
			}
		})
	}
}
