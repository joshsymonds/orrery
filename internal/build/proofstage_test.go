package build

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/gates"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type stagedTask struct {
	proof.UnavailableStages
	mu                     sync.Mutex
	keys                   []proof.StageKey
	spec                   proof.ActivationSpec
	fail, missing, witness string
	failedExecution        bool
	witnessBaseline        string
}

func (s *stagedTask) ResolveTaskProof(
	_ context.Context,
	req enginehost.TaskProofRequest,
) (*enginehost.TaskProofPlan, error) {
	if req.Stage == enginehost.TaskWitness {
		s.witnessBaseline = req.Baseline
	}
	if req.Slot == nil {
		return nil, proof.ErrInvalid
	}
	if req.Gate != "" && req.Gate != "check" {
		return &enginehost.TaskProofPlan{Unbound: true}, nil
	}
	return &enginehost.TaskProofPlan{Spec: proof.ActivationSpec{Actor: "driver", Authority: "pin"},
		Binding: proof.StageBinding{Stage: req.Stage, Gate: req.Gate}, Obligations: []string{"claim"}}, nil
}

func (s *stagedTask) PrepareStage(
	_ context.Context,
	_ proof.RunAuthority,
	spec proof.ActivationSpec,
	b proof.StageBinding,
) (proof.StageKey, error) {
	a, err := proof.FreezeActivation(spec)
	key := proof.StageKey{Activation: a, Stage: b.Stage, Gate: b.Gate}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys = append(s.keys, key)
	s.spec = spec
	return key, err
}

func (s *stagedTask) InspectDelivery(
	_ context.Context,
	_ proof.RunAuthority,
	activation proof.Activation,
) ([]proof.StageProgress, error) {
	var spec proof.ActivationSpec
	if err := json.Unmarshal([]byte(activation.Identity()), &spec); err != nil {
		return nil, err
	}
	k := proof.StageKey{Activation: activation, Stage: spec.TaskStage}
	if k.Stage == s.missing {
		return nil, nil
	}
	receiver := &v1.ProofRecord_Consumer{
		Scope:       &v1.ProofRecord_Scope{Change: spec.Change, Candidate: spec.Candidate},
		Task:        spec.Task,
		TaskTry:     spec.Try,
		TaskVersion: spec.TaskVersion,
		Slot:        spec.Slot,
		Obligation:  "claim",
		Phase:       StageGreen,
	}
	verdict := func() *v1.ProofRecord_Verdict {
		return &v1.ProofRecord_Verdict{
			Outcome:        v1.ProofRecord_OUTCOME_SUCCEEDED,
			ExpectationIds: []string{"expect"},
			ObservationIds: []string{k.Stage + "-observation"},
		}
	}
	pair := &v1.ProofRecord_Verdicts{Receiver: receiver, Execution: verdict(), Assertion: verdict()}
	if k.Stage == enginehost.TaskWitness || k.Stage == enginehost.TaskBaseline {
		receiver.Scope.Candidate = spec.ExecutionBase
		receiver.Phase = StageRed
		pair.Execution.Outcome = v1.ProofRecord_OUTCOME_FAILED
	}
	result := k.Stage + "-result"
	if k.Stage == enginehost.TaskWitness {
		result += s.witness
	}
	if s.failedExecution && k.Stage == enginehost.TaskCandidate {
		pair.Execution.Outcome = v1.ProofRecord_OUTCOME_FAILED
	}
	if k.Stage == s.fail {
		pair.Assertion.Outcome = v1.ProofRecord_OUTCOME_FAILED
		pair.Assertion.Reason = "wrong named value"
	}
	return []proof.StageProgress{
		{
			Key:           k,
			Obligation:    "claim",
			Revision:      1,
			Disposition:   proof.Settled,
			RequestID:     "req",
			ApplicationID: "app",
			VerdictID:     result,
			Verdicts:      pair,
		},
	}, nil
}

func TestProofTaskStages(t *testing.T) {
	t.Parallel()
	service := new(stagedTask)
	r := &Runner{proofStages: enginehost.NewProofStages(service)}
	item := suppliedPlan().Tasks[0].Evidence
	task := store.ChangeTask{Seq: 1, Version: 4, Evidence: item, AdditionalEvidence: []evidence.Item{item},
		Build: store.TaskBuild{Stage: StageRed, Base: "base", Attempt: 2}}
	read := func() View {
		t.Helper()
		phase := task.Build.Stage
		rev := "base"
		if phase == StageGreen {
			rev = task.Build.Revision
		}
		run := &store.EvidenceRun{
			ID:       "run",
			Epic:     "change",
			Item:     "T1",
			Spec:     task.RunItem(phase),
			Revision: rev,
			Phase:    phase,
			Ended:    passClock(),
			Passed:   true,
			Verdict:  evidence.VerdictHolds,
		}
		v := View{Task: task, Epic: "change", Run: run}
		if err := r.readTaskProof(t.Context(), &v, run.ID); err != nil {
			t.Fatal(err)
		}
		return v
	}
	read()
	if len(service.keys) != 1 || service.keys[0].Stage != enginehost.TaskBaseline || service.spec.Slot == nil ||
		*service.spec.Slot != 0 ||
		service.spec.TaskVersion != 4 ||
		service.spec.Try != 2 {
		t.Fatalf("primary baseline %+v", service)
	}
	task.Build.Stage, task.Build.Revision = StageGreen, "tip"
	service.missing = enginehost.TaskWitness
	v := View{
		Epic: "change",
		Task: task,
		Run: &store.EvidenceRun{
			ID:       "run",
			Epic:     "change",
			Item:     "T1",
			Spec:     item,
			Revision: "tip",
			Phase:    StageGreen,
			Ended:    passClock(),
		},
	}
	if err := r.readTaskProof(t.Context(), &v, "run"); err == nil || len(service.keys) != 2 {
		t.Fatal("baseline substituted for isolated witness")
	}
	service.missing = ""
	next := Decide(read())
	if next.Kind != ActMove || next.Next.ProofPos != 1 || service.keys[2] != service.keys[1] ||
		service.keys[3].Stage != enginehost.TaskCandidate {
		t.Fatalf("restart: %+v %+v", next, service.keys)
	}
	task.Evidence.Conclusion = "changed witness"
	read()
	if service.keys[4] == service.keys[2] || service.keys[5] == service.keys[3] {
		t.Fatal("edited assertion retained credit")
	}
	task.Build = next.Next
	service.fail = enginehost.TaskCandidate
	failed := Decide(read())
	if *service.spec.Slot != 1 || failed.Kind != ActFail || !strings.Contains(failed.Reason, "proof 2") ||
		!strings.Contains(failed.Reason, "wrong named value") {
		t.Fatalf("second proof: %+v", failed)
	}
	task.Build.Attempt++
	read()
	if service.keys[8] == service.keys[6] {
		t.Fatal("new try retained the previous witness")
	}
	service.fail = ""
	service.witness = "reassessed"
	service.failedExecution = true
	if execution := Decide(read()); execution.Kind != ActFail || service.keys[11] == service.keys[9] {
		t.Fatal("candidate retained credit across witness reassessment or failed execution")
	}
	t.Run("deferred slot", func(t *testing.T) {
		t.Parallel()
		plan := passPlan()
		deferred := plan.Tasks[0].Evidence
		deferred.Kind, deferred.AfterRelease = evidence.KindCapture, true
		plan.Tasks[0].AdditionalEvidence = []evidence.Item{deferred, plan.Tasks[0].Evidence}
		f := newPlanFixture(t, plan)
		driver := new(stagedTask)
		f.runner.proofStages = enginehost.NewProofStages(driver)
		f.pass()
		if len(f.checks.runs) != 2 {
			t.Fatalf("expected just the two due checks, got %v", f.checks.runs)
		}
		for _, check := range f.checks.runs {
			f.finishCheck(check.ID, store.NodeCheckEnd{Exit: 1})
		}
		f.pass()
		runs := store.OrdinaryBaseline(f.receipts(), f.task())
		if runs[0].ID == "" || runs[1].ID != "" || runs[2].ID == "" || len(driver.keys) != 2 ||
			len(f.steps.starts) != 1 {
			t.Fatal("deferred item shifted later proof")
		}
		seen := make(map[uint32]bool)
		for _, key := range driver.keys {
			var spec proof.ActivationSpec
			if err := json.Unmarshal([]byte(key.Activation.Identity()), &spec); err != nil || spec.Slot == nil {
				t.Fatalf("baseline activation: %+v, %v", spec, err)
			}
			seen[*spec.Slot] = true
		}
		if !seen[0] || !seen[2] {
			t.Fatalf("judged slots %v, want 0 and 2", seen)
		}
	})
	t.Run("gate", func(t *testing.T) {
		t.Parallel()
		f := newPlanFixture(t, passPlan())
		f.runner.proofStages = r.proofStages
		f.pass()
		f.finishCheck(f.lastCheck().ID, store.NodeCheckEnd{Exit: 1})
		f.pass()
		start := f.lastStart()
		if start.ProofGate == nil || start.CommandGate != nil || start.ProofGate.Gate != "check" ||
			start.ProofGate.GateDigest == "" ||
			start.ProofGate.Candidate != "" {
			t.Fatalf("gate: %+v", start.ProofGate)
		}
		explicit := enginehost.StepStart{Epic: passEpic}
		if err := r.bindTaskGate(
			t.Context(),
			&explicit,
			f.task(),
			gates.Gate{Name: "lint"},
		); err != nil || explicit.CommandGate == nil ||
			explicit.ProofGate != nil {
			t.Fatalf("unrelated command gate was replaced: %v", err)
		}
	})
}

func TestBaselineMissingClaimIsBlockedUntilProofArrives(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t, suppliedPlan())
	driver := &stagedTask{missing: enginehost.TaskBaseline}
	f.runner.proofStages = enginehost.NewProofStages(driver)
	pass := func() store.BuildPass { return f.runner.PassTasks(f.ctx, passEpic, []int64{1}) }
	started := pass()
	id := f.lastRun().id
	if !started.Moved {
		t.Fatal("red did not start")
	}
	if waiting := pass(); waiting.Moved || len(waiting.Tasks) != 1 || waiting.Tasks[0].Problem != "" ||
		!strings.Contains(waiting.Tasks[0].Waiting, id) {
		t.Fatalf("live run misreported: %+v", waiting)
	}
	f.addRun(id, StageRed, f.base, 1, evidence.VerdictFails)
	got := pass()
	if got.Moved || len(got.Tasks) != 1 || !strings.Contains(got.Tasks[0].Problem, "task-baseline missing claim") ||
		!strings.Contains(got.Tasks[0].Problem, id) {
		t.Fatalf("missing exact task evidence: %+v", got)
	}
	driver.missing = ""
	if next := pass(); !next.Moved || next.Tasks[0].Problem != "" {
		t.Fatalf("proof did not unblock task: %+v", next)
	}
}

func TestOutstandingProofAlreadyHasAPlannerWake(t *testing.T) {
	t.Parallel()
	v := View{staged: true, proofWaiting: true}
	v.Task.Build.Stage = StageGreen
	action := Decide(v)
	if action.Kind != ActNone || waitingFor(v, action) == "" {
		t.Fatalf("an outstanding receiver must wait for its own planner handoff: %+v", action)
	}
}

func TestCaptureRequiresTaskStages(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	checks := f.checks
	driver := &stagedTask{missing: enginehost.TaskBaseline}
	f.runner.proofStages = enginehost.NewProofStages(driver)
	pass := func() store.BuildPass { return f.runner.PassTasks(f.ctx, passEpic, []int64{1}) }
	pass()
	if len(checks.runs) != 1 || len(f.evidence.runs) != 0 {
		t.Fatalf("baseline checks %+v, evidence starts %+v", checks.runs, f.evidence.runs)
	}
	red := checks.runs[0]
	f.finishCheck(red.ID, store.NodeCheckEnd{Exit: 1, Stdout: ordinaryFail})
	blocked := func(stage, id string) {
		t.Helper()
		got := pass()
		if got.Moved || len(got.Tasks) != 1 || !strings.Contains(got.Tasks[0].Problem, stage+" missing claim") ||
			!strings.Contains(got.Tasks[0].Problem, id) {
			t.Fatalf("missing %s did not block capture %s: %+v", stage, id, got)
		}
	}
	blocked(enginehost.TaskBaseline, red.ID)
	if len(f.steps.starts) != 0 || driver.spec.EvidenceRun != red.ID {
		t.Fatalf("writer started without baseline or wrong receipt: %+v", driver.spec)
	}
	driver.missing = ""
	pass()
	start := f.lastStart()
	if start.ProofGate == nil || start.CommandGate != nil || start.ProofGate.Gate != "check" ||
		!strings.Contains(start.Prompt, red.ID) || !strings.Contains(start.Prompt, "--- FAIL: TestGreeting") {
		t.Fatalf("missing bound gate or baseline: %+v", start)
	}
	commit := guardCommitFiles(t, start.Workspace, map[string]string{"thing.go": "package thing\n"})
	f.setStep(start.ID, endDone, guardDone(commit))
	pass()
	if len(checks.runs) != 2 || checks.runs[1].Revision != commit {
		t.Fatalf("candidate checks %+v", checks.runs)
	}
	green := checks.runs[1]
	f.finishCheck(green.ID, store.NodeCheckEnd{})
	driver.missing = enginehost.TaskWitness
	blocked(enginehost.TaskWitness, green.ID)
	if driver.witnessBaseline != red.ID {
		t.Fatalf("witness baseline %q, want %s", driver.witnessBaseline, red.ID)
	}
	witness := driver.keys[len(driver.keys)-1]
	driver.missing = enginehost.TaskCandidate
	blocked(enginehost.TaskCandidate, green.ID)
	if driver.keys[len(driver.keys)-2] != witness || driver.spec.Witness == "" || driver.spec.EvidenceRun != green.ID {
		t.Fatalf("candidate lost witness or receipt: %+v", driver.spec)
	}
	driver.missing = ""
	pass()
	if f.task().Status != "done" || len(checks.runs) != 2 || len(f.evidence.runs) != 0 || len(f.steps.starts) != 1 {
		t.Fatalf("unexpected final task or repeated work: %+v %+v", f.task(), checks.runs)
	}
}

func TestPinnedTaskNeedsProofResolver(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.pass()
	f.finishCheck(f.lastCheck().ID, store.NodeCheckEnd{Exit: 1})
	epic := f.epic()
	epic.ProofStages = &proof.StagePin{}
	if _, err := f.runner.view(f.ctx, epic, f.task(), f.base); !errors.Is(err, proof.ErrUnavailable) {
		t.Fatalf("a pinned task without a proof resolver must stop, got %v", err)
	}
}

func TestControlGapParksWithoutSpending(t *testing.T) {
	t.Parallel()
	req := enginehost.TaskProofRequest{Task: "T1", Candidate: "head", Run: "capture"}
	var view View
	if err := solutionError(t.Context(), &view, req, enginehost.ErrMissingDelta); err != nil ||
		!strings.Contains(view.proofPark, "change_approach") || strings.Contains(view.proofPark, "retry_task") ||
		view.proofFailure != "" {
		t.Fatalf("missing companion: %q, %q, %v", view.proofPark, view.proofFailure, err)
	}
	view = View{}
	err := solutionError(t.Context(), &view, req, errors.Join(proof.ErrStale, errors.New("withdrawn")))
	if !errors.Is(err, proof.ErrStale) || view.proofFailure != "" || view.proofPark != "" {
		t.Fatalf("withdrawn sibling: %q, %q, %v", view.proofPark, view.proofFailure, err)
	}
}
