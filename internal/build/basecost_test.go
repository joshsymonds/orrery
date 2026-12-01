package build

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestReviewersHaveNoRepository_TaskStageGateOutputReviewerReadsBaseRuns: a gate_output reviewer's start reads the
// epic's base run and ends its prompt with the candidate gate run and then each base check as a run, labeled with its
// command line when the row holds one and with its id otherwise, and with its kept stdout and stderr verbatim.
func TestReviewersHaveNoRepository_TaskStageGateOutputReviewerReadsBaseRuns(t *testing.T) {
	t.Parallel()
	steps := []store.StepRow{gateStep("test-budget: internal/store 195 cpu-s > 124 (+57%)\n")}
	base := []store.NodeCheck{
		{
			ID: "cost-1", Argv: []string{"scripts/test-budget.sh", "./internal/store"}, State: store.NodeEnded,
			Stdout: "test-budget: cost internal/store 190.0\n",
		},
		{ID: "cost-2", State: store.NodeEnded, Stderr: "warn: slow\n"},
	}
	calls := 0
	task := briefTask()
	task.Build = store.TaskBuild{Stage: StageReview, Base: "base1", Revision: "rev1"}
	runner := New(Config{Store: reviewCostStore{steps: steps, base: base, baseCalls: &calls}})
	start, err := runner.reviewStart(context.Background(), reviewEpic("rigor", true), task, "review-1")
	if err != nil {
		t.Fatalf("reviewStart: %v", err)
	}
	want := strings.Join([]string{
		"candidate run: gate",
		"stdout:",
		"test-budget: internal/store 195 cpu-s > 124 (+57%)",
		"stderr: (empty)",
		"base run: scripts/test-budget.sh ./internal/store",
		"stdout:",
		"test-budget: cost internal/store 190.0",
		"stderr: (empty)",
		"base run: cost-2",
		"stdout: (empty)",
		"stderr:",
		"warn: slow",
	}, "\n")
	if !strings.HasSuffix(start.Prompt, "\n"+want) {
		t.Fatalf("review prompt does not end with\n%s\nprompt:\n%s", want, start.Prompt)
	}
	if calls != 1 {
		t.Errorf("BaseCost calls = %d, want 1", calls)
	}
}

// TestReviewersHaveNoRepository_TaskStageReviewerWithoutGateOutputReadsNoBaseRun: a reviewer that does not set
// gate_output gets no gate output section, and its start reads no base run.
func TestReviewersHaveNoRepository_TaskStageReviewerWithoutGateOutputReadsNoBaseRun(t *testing.T) {
	t.Parallel()
	steps := []store.StepRow{gateStep("test-budget: internal/store 195 cpu-s > 124 (+57%)\n")}
	base := []store.NodeCheck{{
		ID: "cost-1", State: store.NodeEnded, Stdout: "test-budget: cost internal/store 190.0\n",
	}}
	calls := 0
	task := briefTask()
	task.Build = store.TaskBuild{Stage: StageReview, Base: "base1", Revision: "rev1"}
	runner := New(Config{Store: reviewCostStore{steps: steps, base: base, baseCalls: &calls}})
	start, err := runner.reviewStart(context.Background(), reviewEpic("rigor", false), task, "review-1")
	if err != nil {
		t.Fatalf("reviewStart: %v", err)
	}
	if strings.Contains(start.Prompt, "Gate output:") {
		t.Fatalf("review prompt carries the gate output section:\n%s", start.Prompt)
	}
	if calls != 0 {
		t.Errorf("BaseCost calls = %d, want 0", calls)
	}
}

// TestReviewersHaveNoRepository_TaskStageFailedBaseReadSaysNoBaseRun: when the epic's base run cannot be read, the
// gate_output reviewer's start is not an error, and its prompt says the epic has no base run in place of the runs.
func TestReviewersHaveNoRepository_TaskStageFailedBaseReadSaysNoBaseRun(t *testing.T) {
	t.Parallel()
	steps := []store.StepRow{gateStep("test-budget: internal/store 195 cpu-s > 124 (+57%)\n")}
	task := briefTask()
	task.Build = store.TaskBuild{Stage: StageReview, Base: "base1", Revision: "rev1"}
	runner := New(Config{Store: reviewCostStore{steps: steps, baseErr: errors.New("disk gone")}})
	start, err := runner.reviewStart(context.Background(), reviewEpic("rigor", true), task, "review-1")
	if err != nil {
		t.Fatalf("reviewStart: %v", err)
	}
	want := strings.Join([]string{
		"candidate run: gate",
		"stdout:",
		"test-budget: internal/store 195 cpu-s > 124 (+57%)",
		"stderr: (empty)",
		"base: the epic's base run did not run or has not ended.",
	}, "\n")
	if !strings.HasSuffix(start.Prompt, "\n"+want) {
		t.Fatalf("review prompt does not end with\n%s\nprompt:\n%s", want, start.Prompt)
	}
}
