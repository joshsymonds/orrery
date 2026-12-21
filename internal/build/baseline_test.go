package build

import (
	"context"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/proof"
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

type unavailableBaseline struct{ stagedTask }

func (s *unavailableBaseline) PrepareStage(
	ctx context.Context, auth proof.RunAuthority, spec proof.ActivationSpec, binding proof.StageBinding,
) (proof.StageKey, error) {
	if spec.Slot != nil && *spec.Slot == 1 {
		return proof.StageKey{}, proof.ErrUnavailable
	}
	return s.stagedTask.PrepareStage(ctx, auth, spec, binding)
}

func TestParallelBaselineProofOrder(t *testing.T) {
	t.Parallel()
	plan := passPlan()
	plan.Tasks[0].AdditionalEvidence = []evidence.Item{redCheckItem()}
	f := newPlanFixture(t, plan)
	f.runner.proofStages = enginehost.NewProofStages(new(unavailableBaseline))
	f.pass()
	if len(f.checks.runs) != 2 {
		t.Fatalf("expected two initial captures, got %+v", f.checks.runs)
	}
	first, second := f.checks.runs[0], f.checks.runs[1]
	f.finishCheck(first.ID, store.NodeCheckEnd{NotRun: store.LostAtRestart})
	f.finishCheck(second.ID, store.NodeCheckEnd{Exit: 1})
	report := f.runner.PassTasks(f.ctx, passEpic, []int64{1})
	build := f.task().Build
	if len(f.checks.runs) != 3 || f.lastCheck().Path != first.Path || build.ProofPos != 0 || build.Rerun != 1 {
		t.Fatalf("later judgment blocked primary recovery: %+v, report %+v", build, report)
	}
	f.finishCheck(f.lastCheck().ID, store.NodeCheckEnd{Exit: 1})
	report = f.runner.PassTasks(f.ctx, passEpic, []int64{1})
	if f.task().Build.ProofPos != 1 || !strings.Contains(report.Detail(), proof.ErrUnavailable.Error()) ||
		len(f.steps.starts) != 0 || len(f.checks.runs) != 3 {
		t.Fatalf("failed assessment should block at the active slot: %+v", report)
	}
}

// A checking version keeps its rerun through implementation to fence the
// previous writer. Later slots must use that same rerun identity as well.
func TestCheckingBaselineLostSibling(t *testing.T) {
	t.Parallel()
	plan := passPlan()
	plan.Tasks[0].AdditionalEvidence = []evidence.Item{redCheckItem(), plan.Tasks[0].Evidence}
	f := newPlanFixture(t, plan)
	f.setBuild(store.TaskBuild{Stage: StageImplement, Base: f.base, Attempt: 1})
	approachWithItem(t, f, approachCheckItem())
	f.pass()
	if len(f.checks.runs) != 3 {
		t.Fatalf("expected three initial captures, got %+v", f.checks.runs)
	}
	first, lost, last := f.checks.runs[0], f.checks.runs[1], f.checks.runs[2]
	f.finishCheck(first.ID, store.NodeCheckEnd{Exit: 1})
	f.finishCheck(lost.ID, store.NodeCheckEnd{NotRun: store.LostAtRestart})
	f.finishCheck(last.ID, store.NodeCheckEnd{Exit: 1})
	for i, original := range []store.NodeCheck{lost, last} {
		f.pass()
		retry := f.lastCheck()
		if len(f.checks.runs) != 4+i || retry.Path != original.Path || retry.ID == original.ID ||
			f.task().Build.Rerun != 1 || len(f.steps.starts) != 0 {
			t.Fatalf("expected retry of %s, got %+v, build %+v", original.ID, f.checks.runs, f.task().Build)
		}
		f.finishCheck(retry.ID, store.NodeCheckEnd{Exit: 1})
	}
	f.pass()
	task := f.task()
	if task.Version != 2 || task.Versions[0].RedRun != first.ID || task.Build.Rerun != 1 ||
		len(f.checks.runs) != 5 || len(f.steps.starts) != 1 {
		t.Fatalf("checking version after recovery: %+v, captures %d", task, len(f.checks.runs))
	}
}
