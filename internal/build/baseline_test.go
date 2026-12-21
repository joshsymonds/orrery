package build

import (
	"context"
	"errors"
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

func TestOrdinaryBaselineSet(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name             string
		primary, control int
	}{
		{"new test absent and controls pass", 0, 0},
		{"primary fails and controls pass", 1, 0},
		{"primary passes and sibling fails", 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			plan := passPlan()
			plan.Tasks[0].Evidence = ordinaryItem()
			plan.Tasks[0].AdditionalEvidence = []evidence.Item{redCheckItem()}
			if tc.primary == 0 {
				plan.Tasks[0].Evidence.BaselineShows = "primary output"
			}
			if tc.control == 0 {
				plan.Tasks[0].AdditionalEvidence[0].BaselineShows = "control output"
			}
			f := newPlanFixture(t, plan)
			f.runner.proofStages = enginehost.NewProofStages(new(stagedTask))
			f.pass()
			if len(f.checks.runs) != 2 {
				t.Fatalf("expected both due captures, got %v", f.checks.runs)
			}
			first, second := f.checks.runs[0], f.checks.runs[1]
			f.finishCheck(second.ID, store.NodeCheckEnd{Exit: tc.control, Stderr: "control output"})
			f.pass()
			if len(f.steps.starts) != 0 || f.task().Park.Parked() {
				t.Fatal("decided on a partial baseline")
			}
			f.finishCheck(first.ID, store.NodeCheckEnd{Exit: tc.primary, Stdout: "primary output"})
			f.runner = f.runnerOver(f.store, nil)
			driver := new(stagedTask)
			f.runner.proofStages = enginehost.NewProofStages(driver)
			f.pass()
			task := f.task()
			if task.Park.Parked() || task.Build.Stage != StageImplement || len(f.steps.starts) != 1 ||
				len(f.checks.runs) != 2 || len(driver.keys) != 2 || task.Status != taskOpen {
				t.Fatalf(
					"want both assessments and one writer, got build %+v, park %+v, checks %d, starts %d, stages %d",
					task.Build,
					task.Park,
					len(f.checks.runs),
					len(f.steps.starts),
					len(driver.keys),
				)
			}
			prompt := f.lastStart().Prompt
			for _, want := range []string{first.ID, second.ID, "primary output", "control output",
				ordinaryItem().Conclusion, redCheckItem().Conclusion, "before editing", "passing control",
				"already satisfies", "blocked", "receipt IDs"} {
				if !strings.Contains(prompt, want) {
					t.Errorf("joint brief lacks %q", want)
				}
			}
			if strings.Index(prompt, first.ID) > strings.Index(prompt, second.ID) {
				t.Fatal("brief lost proof order")
			}
		})
	}
}

func retryBaseline(t *testing.T, f *passFixture) {
	t.Helper()
	ladderRungTurn(t, f, store.PlannerTurnResult{
		Outcome: "work", Outline: "Continue the task",
		Actions: []store.EpicActionInput{{Kind: store.ActionRetryTask, Task: 1, Reason: "Continue with the evidence"}},
	})
	ladderRungCarryApproach(t, f)
}

// A prior park advanced to the next slot before the planner released it.
// Both captures survived, but the next slot still needs its stage decision.
func TestOrdinaryBaselineResumeRetainedSibling(t *testing.T) {
	t.Parallel()
	plan := passPlan()
	plan.Tasks[0].AdditionalEvidence = []evidence.Item{redCheckItem()}
	f := newPlanFixture(t, plan)
	f.pass()
	first, second := f.checks.runs[0], f.checks.runs[1]
	f.finishCheck(first.ID, store.NodeCheckEnd{})
	f.finishCheck(second.ID, store.NodeCheckEnd{Exit: 1})
	from := f.task().Build
	next := from
	next.ProofPos, next.Held = 1, HeldParked
	if err := f.store.ParkTask(f.ctx, passEpic, 1, from, next, store.ParkClassTask, "review", passClock()); err != nil {
		t.Fatal(err)
	}
	retryBaseline(t, f)
	f.runner = f.runnerOver(f.store, nil)
	driver := new(stagedTask)
	f.runner.proofStages = enginehost.NewProofStages(driver)
	f.pass()
	if len(f.checks.runs) != 2 || len(f.steps.starts) != 1 || f.task().Park.Parked() ||
		driver.spec.EvidenceRun != second.ID || !strings.Contains(f.lastStart().Prompt, first.ID) ||
		!strings.Contains(f.lastStart().Prompt, second.ID) {
		t.Fatalf("retained sibling %s, assessed %s, checks %d, build %+v",
			second.ID, driver.spec.EvidenceRun, len(f.checks.runs), f.task().Build)
	}
}

func TestOrdinaryBaselineContraryEvidence(t *testing.T) {
	t.Parallel()
	plan := passPlan()
	plan.Tasks[0].Evidence.BaselineShows = "existing assertion exercised"
	f := newPlanFixture(t, plan)
	f.writeRoles(orchAgent)
	f.pass()
	id := f.lastCheck().ID
	f.finishCheck(id, store.NodeCheckEnd{Stdout: "existing assertion exercised"})
	f.pass()
	if len(f.steps.starts) != 1 || !strings.Contains(f.lastStart().Prompt, id) {
		t.Fatalf("missing pre-edit assessment, park %+v", f.task().Park)
	}
	conflict := "The existing test already proves the deliverable in " + id
	f.returnRequest(0, statusBlocked, conflict)
	f.pass()
	start := f.lastStart()
	if start.Agent != orchAgent || !start.ReadOnly || !strings.Contains(start.Prompt, conflict) ||
		!strings.Contains(start.Prompt, "existing assertion exercised") || !strings.Contains(start.Prompt, f.base) {
		t.Fatal("orchestrator missing the contradiction or its evidence")
	}
	f.endOrchestrator(start.ID, orchReturn(t, map[string]any{"decision": "fail", "failure": conflict}))
	f.pass()
	task := f.task()
	if task.Build.Held != HeldParked || !strings.Contains(task.Build.Failure, id) ||
		len(f.pendingTriggers()) != 1 || len(f.checks.runs) != 1 || task.Status != taskOpen {
		t.Fatalf("expected one handoff to planning with the receipt, got %+v", task.Build)
	}
}

type refusedBaseline struct{ stagedTask }

func (s *refusedBaseline) InspectDelivery(
	ctx context.Context, auth proof.RunAuthority, activation proof.Activation,
) ([]proof.StageProgress, error) {
	rows, err := s.stagedTask.InspectDelivery(ctx, auth, activation)
	if err == nil && len(rows) == 1 && rows[0].Verdicts.GetReceiver().GetSlot() == 1 {
		rows[0].Disposition = proof.Outstanding
		rows[0].Explanation = "missing observed input"
	}
	return rows, err
}

func TestOrdinaryBaselineRefusalRequiresFreshCapture(t *testing.T) {
	t.Parallel()
	plan := passPlan()
	plan.Tasks[0].AdditionalEvidence = []evidence.Item{redCheckItem()}
	plan.Tasks[0].AdditionalEvidence[0].BaselineShows = "control passes"
	f := newPlanFixture(t, plan)
	f.runner.proofStages = enginehost.NewProofStages(new(refusedBaseline))
	f.pass()
	first, second := f.checks.runs[0], f.checks.runs[1]
	f.finishCheck(first.ID, store.NodeCheckEnd{})
	f.finishCheck(second.ID, store.NodeCheckEnd{})
	f.pass()
	task := f.task()
	refused := strings.Contains(task.Park.Reason, "missing observed input") &&
		strings.Contains(task.Park.Reason, second.ID)
	if !refused || task.Build.ProofPos != 1 || task.Build.Held != HeldParked || len(f.steps.starts) != 0 {
		t.Fatalf("expected the refused application to reach the planner, got %+v", task.Park)
	}
	retryBaseline(t, f)
	f.runner = f.runnerOver(f.store, nil)
	f.runner.proofStages = enginehost.NewProofStages(new(stagedTask))
	f.pass()
	fresh := f.lastCheck()
	if len(f.checks.runs) != 3 || fresh.Path != second.Path || fresh.ID == second.ID || len(f.steps.starts) != 0 {
		t.Fatalf("retry must remeasure only the refused sibling, got %+v", f.checks.runs)
	}
	f.finishCheck(fresh.ID, store.NodeCheckEnd{Stdout: "control passes"})
	f.pass()
	if len(f.steps.starts) != 1 || !strings.Contains(f.lastStart().Prompt, first.ID) ||
		!strings.Contains(f.lastStart().Prompt, fresh.ID) || strings.Contains(f.lastStart().Prompt, second.ID) {
		t.Fatal("writer did not receive the applicable pair")
	}
}

func TestOrdinaryBaselineSerialSuperseded(t *testing.T) {
	t.Parallel()
	plan := passPlan()
	plan.Tasks[0].AdditionalEvidence = []evidence.Item{redCheckItem()}
	f := newPlanFixture(t, plan)
	f.pass()
	f.finishCheck(f.checks.runs[0].ID, store.NodeCheckEnd{Exit: 1})
	f.finishCheck(f.checks.runs[1].ID, store.NodeCheckEnd{})
	at := f.task()
	at.Build.ProofPos = 1
	f.setBuild(at.Build)
	at.Build.Rerun++
	newer := f.recordCheck(at, store.NodeCheckEnd{Exit: 1})
	report := f.runner.PassTasks(f.ctx, passEpic, []int64{1})
	if len(f.steps.starts) != 0 || f.task().Build.Stage != StageRed || !strings.Contains(report.Detail(), newer) {
		t.Fatalf("a serial resume must revalidate the receipt against %s, got %+v", newer, report)
	}
}

// A checking version must never settle on a passing receipt substituted
// for the primary while a second measurement was pending.
func TestCheckingBaselineChangedPrimary(t *testing.T) {
	t.Parallel()
	plan := passPlan()
	plan.Tasks[0].AdditionalEvidence = []evidence.Item{redCheckItem()}
	f := newPlanFixture(t, plan)
	f.setBuild(store.TaskBuild{Stage: StageImplement, Base: f.base, Attempt: 1})
	approachWithItem(t, f, approachCheckItem())
	f.pass()
	initial := f.task()
	f.finishCheck(f.checks.runs[0].ID, store.NodeCheckEnd{Exit: 1})
	f.finishCheck(f.checks.runs[1].ID, store.NodeCheckEnd{})
	f.pass()
	if task := f.task(); task.Version != 1 || task.Build.ProofPos != 1 || !task.Park.Parked() {
		t.Fatalf("checking version advanced on a passing sibling: %+v", task.Build)
	}
	retryBaseline(t, f)
	f.pass()
	retry := f.lastCheck()
	if len(f.checks.runs) != 3 || retry.Path != f.checks.runs[1].Path || len(f.steps.starts) != 0 {
		t.Fatal("expected a fresh measurement for the checking version")
	}
	initial.Build.Rerun++
	newer := f.recordCheck(initial, store.NodeCheckEnd{})
	f.finishCheck(retry.ID, store.NodeCheckEnd{Exit: 1})
	report := f.runner.PassTasks(f.ctx, passEpic, []int64{1})
	if task := f.task(); task.Version != 1 || len(f.steps.starts) != 0 || !strings.Contains(report.Detail(), newer) {
		t.Fatalf("changed primary %s settled version %d, report %+v", newer, task.Version, report)
	}
}

func TestOrdinaryBaselineAuthorityChanged(t *testing.T) {
	t.Parallel()
	plan := passPlan()
	plan.Tasks[0].AdditionalEvidence = []evidence.Item{redCheckItem()}
	f := newPlanFixture(t, plan)
	f.pass()
	for _, check := range f.checks.runs {
		f.finishCheck(check.ID, store.NodeCheckEnd{})
	}
	before := f.task()
	approachWithItem(t, f, approachCheckItem())
	view := View{Epic: passEpic, Task: before}
	if err := f.runner.readBaselines(f.ctx, &view); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("earlier observations advanced a changed assignment: %v", err)
	}
	f.pass()
	after := f.task()
	if _, checking := after.Checking(); !checking || len(f.steps.starts) != 0 || len(f.checks.runs) != 4 {
		t.Fatalf("expected the replacement to measure its own receipts, got %+v", after.Build)
	}
}

func TestOrdinaryBaselinePassStillNeedsWitness(t *testing.T) {
	t.Parallel()
	plan := passPlan()
	plan.Tasks[0].Evidence.BaselineShows = "missing test"
	f := newPlanFixture(t, plan)
	f.writeRoles(orchAgent)
	driver := &stagedTask{fail: enginehost.TaskWitness}
	f.runner.proofStages = enginehost.NewProofStages(driver)
	f.pass()
	red := f.lastCheck()
	f.finishCheck(red.ID, store.NodeCheckEnd{Stdout: "missing test"})
	f.pass()
	start := f.lastStart()
	commit := guardCommitFiles(t, start.Workspace, map[string]string{"thing.go": "package thing\n"})
	f.setStep(start.ID, endDone, guardDone(commit))
	f.pass()
	green := f.lastCheck()
	if green.Revision != commit || green.ID == red.ID {
		t.Fatalf("expected independent candidate capture, got %+v", green)
	}
	f.finishCheck(green.ID, store.NodeCheckEnd{})
	f.pass()
	task := f.task()
	if driver.witnessBaseline != red.ID || task.Build.Stage != StageOrchestrate ||
		!strings.Contains(task.Build.Failure, "wrong named value") || task.Status != taskOpen {
		t.Fatalf("passing commands hid the failed witness: %+v", task.Build)
	}
}
