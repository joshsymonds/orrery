package build

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestParallelBaselineRecovery(t *testing.T) {
	t.Parallel()
	plan := passPlan()
	plan.Tasks[0].AdditionalEvidence = []evidence.Item{redCheckItem()}
	f := newPlanFixture(t, plan)
	f.pass()
	if len(f.checks.runs) != 2 {
		t.Fatalf("want both before captures in flight, got %v", f.checks.runs)
	}
	first, second := f.checks.runs[0], f.checks.runs[1]
	f.finishCheck(second.ID, store.NodeCheckEnd{NotRun: store.LostAtRestart})
	f.runner = f.runnerOver(f.store, nil)
	report := f.runner.PassTasks(f.ctx, passEpic, []int64{1})
	if len(report.Tasks) != 1 || report.Tasks[0].Waiting != "check "+first.ID ||
		len(f.checks.runs) != 2 || len(f.steps.starts) != 0 {
		t.Fatalf("waiting for primary: %+v, captures %v", report, f.checks.runs)
	}
	f.finishCheck(first.ID, store.NodeCheckEnd{Exit: 1})
	f.pass()
	retry := f.lastCheck()
	if len(f.checks.runs) != 3 || retry.Path != second.Path || retry.ID == second.ID ||
		f.task().Build.ProofPos != 1 || f.task().Build.Rerun != 1 || len(f.steps.starts) != 0 {
		t.Fatalf("expected a free rerun of only the lost sibling, got %+v: %+v", f.task().Build, f.checks.runs)
	}
	f.finishCheck(retry.ID, store.NodeCheckEnd{TimedOut: true})
	f.pass()
	task := f.task()
	if task.Build.Held != HeldParked || task.Build.ProofPos != 1 ||
		!strings.Contains(task.Park.Reason, "proof 2") || !strings.Contains(task.Park.Reason, retry.ID) ||
		len(f.steps.starts) != 0 || len(f.checks.runs) != 3 {
		t.Fatalf("timeout did not park on the exact sibling: %+v", task)
	}
}

// The writer consumes the latest receipt by path. A newer measurement must
// never replace one of the exact checks the runner sent to judgment.
func TestParallelBaselineSuperseded(t *testing.T) {
	t.Parallel()
	plan := passPlan()
	plan.Tasks[0].AdditionalEvidence = []evidence.Item{redCheckItem()}
	f := newPlanFixture(t, plan)
	f.pass()
	for _, check := range f.checks.runs {
		f.finishCheck(check.ID, store.NodeCheckEnd{Exit: 1})
	}
	sibling := f.task()
	sibling.Build.ProofPos = 1
	sibling.Build.Rerun++
	replacement := f.recordCheck(sibling, store.NodeCheckEnd{Exit: 1})
	report := f.runner.PassTasks(f.ctx, passEpic, []int64{1})
	if len(f.steps.starts) != 0 || f.task().Build.Stage != StageRed ||
		!strings.Contains(report.Detail(), replacement) || !strings.Contains(report.Detail(), "proof 2") {
		t.Fatalf("superseding check %s: build %+v, report %+v", replacement, f.task().Build, report)
	}
}
