package build

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type ambiguousWitness struct {
	stagedTask
	starts int
	err    error
}

func (s *ambiguousWitness) ResolveTaskProof(
	ctx context.Context,
	req enginehost.TaskProofRequest,
) (*enginehost.TaskProofPlan, error) {
	if req.Stage == enginehost.TaskWitness {
		s.starts++
		return nil, fmt.Errorf("two possible wire tests: %w", s.err)
	}
	return s.stagedTask.ResolveTaskProof(ctx, req)
}

func TestClaimIdentificationParksOnlyThisTask(t *testing.T) {
	t.Parallel()
	for _, failure := range []error{
		&enginehost.ClaimIdentificationError{Reason: "no assertion"},
		&enginehost.WitnessStepError{Step: "verifier", End: "failed", Reason: "no host"},
	} {
		checkIdentificationPark(t, failure)
	}
}

func checkIdentificationPark(t *testing.T, failure error) {
	t.Helper()
	service := &ambiguousWitness{err: failure}
	r := &Runner{proofStages: enginehost.NewProofStages(service)}
	task := store.ChangeTask{Seq: 1, Version: 4, Evidence: suppliedPlan().Tasks[0].Evidence,
		Build: store.TaskBuild{Stage: StageGreen, Base: "base", Revision: "tip", Attempt: 2}}
	view := View{
		Epic: "change",
		Task: task,
		Run: &store.EvidenceRun{ID: "run", Epic: "change", Item: "T1", Spec: task.Evidence,
			Revision: "tip", Phase: StageGreen, Ended: passClock()},
	}
	if err := r.readTaskProof(t.Context(), &view, "run"); err != nil {
		t.Fatalf("lost decision as build error: %v", err)
	}
	park := Decide(view)
	if park.Kind != ActPark || park.Next.Held != HeldParked || park.Next.Revision != "tip" ||
		!strings.Contains(park.Reason, failure.Error()) || !strings.Contains(park.Reason, "retry_task") {
		t.Fatalf("wanted diagnostic park on tip, got %+v", park)
	}
	held := View{Epic: "change", Task: task, TaskParked: true, Run: view.Run}
	held.Task.Build = park.Next
	if err := r.readTaskProof(
		t.Context(),
		&held,
		"run",
	); err != nil || Decide(held).Kind != ActNone ||
		service.starts != 1 {
		t.Fatalf("waiting for planner: %d starts, %v", service.starts, err)
	}
	held.TaskParked = false
	if retry := Decide(held); retry.Kind != ActMove || retry.Next.Rerun != 1 || retry.Next.Held != "" {
		t.Fatalf("retry: %+v", retry)
	}
	for _, cause := range []error{proof.ErrUnavailable, proof.ErrStale, enginehost.ErrStepExists, errors.New("overlay unavailable")} {
		service.err = cause
		other := View{Epic: "change", Task: task, Run: view.Run}
		if err := r.readTaskProof(t.Context(), &other, "run"); !errors.Is(err, cause) {
			t.Errorf("infrastructure error %v became a verifier decision: %v", cause, err)
		}
	}
}

// A new interpretation is a new model step, not another candidate measurement.
// A release of the park must still find that exact successful receipt.
func TestRetryIdentificationKeepsOnlyTheMatchingCapture(t *testing.T) {
	t.Parallel()
	data := assessmentTasks(1, StageGreen)
	task := data.row.Tasks[0]
	check := data.receipts[1]
	v := View{Epic: passEpic, Task: task, ordinaryCheck: &check, staged: true}
	if err := solutionError(t.Context(), &v, evidenceReceiver(v.Epic, task, check.ID),
		&enginehost.ClaimIdentificationError{Step: "judge1", Reason: "which test?"}); err != nil {
		t.Fatal(err)
	}
	park := Decide(v)
	if park.Kind != ActPark || !strings.Contains(park.Reason, "without another capture") {
		t.Fatalf("expected reassessment of the same capture: %s", park.Reason)
	}
	held := View{Epic: v.Epic, Task: task, ordinaryCheck: &check, staged: true, TaskParked: true}
	held.Task.Build = park.Next
	if Decide(held).Kind != ActNone {
		t.Fatal("resumed before planner decision")
	}
	held.TaskParked = false
	retry := Decide(held)
	if retry.Kind != ActMove || retry.Next.Held != "" || retry.Next.Rerun != 0 {
		t.Fatalf("recaptured: %+v", retry)
	}
	resumed := held
	resumed.Task.Build = retry.Next
	if got := pendingIdentification(resumed); got != "judge1" {
		t.Fatalf("lost prior identification on release: %q", got)
	}
	if err := solutionError(t.Context(), &resumed, evidenceReceiver(v.Epic, task, check.ID),
		&enginehost.WitnessStepError{Step: "judge2", End: "failed"}); err != nil {
		t.Fatal(err)
	}
	repark := Decide(resumed)
	resumed.Task.Build = repark.Next
	if repark.Kind != ActPark || pendingIdentification(resumed) != "judge2" {
		t.Fatal("further recovery must follow the most recent failed verifier")
	}
	for _, mutate := range []func(*store.NodeCheck){
		func(c *store.NodeCheck) { c.Revision = "other" },
		func(c *store.NodeCheck) { c.Exit = 1 },
		func(c *store.NodeCheck) { c.Argv = []string{"other"} },
		func(c *store.NodeCheck) { c.TimedOut = true },
		func(c *store.NodeCheck) { c.ID = "stale" },
	} {
		other := check
		mutate(&other)
		held.ordinaryCheck = &other
		if Decide(held).Next.Rerun != 1 {
			t.Errorf("kept inapplicable receipt: %+v", other)
		}
	}
	// The capture's id covers neither the task version nor the base, so the receipt still matches here. Only the
	// identification key can tell that the unanswered question belonged to other inputs.
	held.ordinaryCheck = &check
	for name, mutate := range map[string]func(*store.ChangeTask){
		"version": func(task *store.ChangeTask) { task.Version++ },
		"base":    func(task *store.ChangeTask) { task.Build.Base = "moved" },
	} {
		moved := held
		mutate(&moved.Task)
		if !identificationReceipt(moved) {
			t.Fatalf("%s: the receipt must still match to exercise the key", name)
		}
		if got := pendingIdentification(moved); got != "" {
			t.Errorf("%s: carried identification %q to other inputs", name, got)
		}
		if again := Decide(moved); again.Kind != ActMove || again.Next.Rerun != 1 || again.Next.Held != "" {
			t.Errorf("%s: want a fresh capture, got %+v", name, again)
		}
	}
}

// identifierSteps stands in for the verifier's step rows. Production derives each step's identity from the runner's
// request, so asking one identity again observes that step, and only a new identity starts a verifier. The first
// verifier ends in doubt. The next one runs until settled, and then names the witness.
type identifierSteps struct {
	stagedTask
	steps   []string
	asked   []enginehost.TaskProofRequest
	settled bool
}

func (s *identifierSteps) ResolveTaskProof(
	ctx context.Context,
	req enginehost.TaskProofRequest,
) (*enginehost.TaskProofPlan, error) {
	plan, err := s.stagedTask.ResolveTaskProof(ctx, req)
	if err != nil || req.Stage != enginehost.TaskWitness {
		return plan, err
	}
	inputs, err := req.WitnessInputs(plan.Spec)
	if err != nil {
		return nil, fmt.Errorf("witness inputs: %w", err)
	}
	var model enginehost.ProofModel
	receiver := &v1.ProofRecord_Consumer{Task: req.Task, Slot: req.Slot}
	step, err := model.WitnessStepID(inputs, receiver, req.IdentifyAfter, nil)
	if err != nil {
		return nil, fmt.Errorf("witness step: %w", err)
	}
	s.asked = append(s.asked, req)
	if !slices.Contains(s.steps, step) {
		s.steps = append(s.steps, step)
	}
	if step == s.steps[0] {
		return nil, &enginehost.ClaimIdentificationError{Step: step, Reason: "which test?"}
	}
	if !s.settled {
		return nil, fmt.Errorf("verifier %s is still running: %w", step, proof.ErrUnavailable)
	}
	return plan, nil
}

// The planner's release is stored before the next verifier answers. Each controller that resumes from it must observe
// that one verifier on the capture already taken.
func TestReleasedIdentificationSurvivesRestart(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	driver := new(identifierSteps)
	restart := func() {
		f.runner = f.runnerOver(f.store, nil)
		f.runner.proofStages = enginehost.NewProofStages(driver)
	}
	restart()
	f.pass()
	f.finishCheck(f.lastCheck().ID, store.NodeCheckEnd{Exit: 1})
	f.pass()
	start := f.lastStart()
	commit := guardCommitFiles(t, start.Workspace, map[string]string{"thing.go": "package thing\n"})
	f.setStep(start.ID, endDone, guardDone(commit))
	f.pass()
	green := f.lastCheck()
	if green.Revision != commit || len(f.checks.runs) != 2 {
		t.Fatalf("want one red and one green capture, got %+v", f.checks.runs)
	}
	f.finishCheck(green.ID, store.NodeCheckEnd{})
	f.pass()
	parked := f.task()
	if parked.Build.Held != HeldParked || !strings.Contains(parked.Park.Reason, "which test?") ||
		len(driver.steps) != 1 {
		t.Fatalf("want the first verifier's doubt parked, got %+v after steps %v", parked.Park, driver.steps)
	}
	unrepeated := func(when string) {
		t.Helper()
		if len(f.checks.runs) != 2 || len(f.steps.starts) != 1 || f.task().Build.Rerun != 0 {
			t.Fatalf("%s: captures %d, writers %d, rerun %d, want the original receipt and writer",
				when, len(f.checks.runs), len(f.steps.starts), f.task().Build.Rerun)
		}
	}

	retryBaseline(t, f)
	restart()
	for _, when := range []string{"first pass after release", "controller restarted during the retry"} {
		asked := len(driver.asked)
		f.pass()
		unrepeated(when)
		if task := f.task(); task.Park.Parked() || task.Build.Held != "" || task.Status != taskOpen {
			t.Fatalf("%s: a running verifier decided the task: %+v park %+v", when, task.Build, task.Park)
		}
		if len(driver.asked) == asked || len(driver.steps) != 2 ||
			driver.asked[len(driver.asked)-1].IdentifyAfter != driver.steps[0] {
			t.Fatalf("%s: want the retry of %s observed once, got verifiers %v after %d requests",
				when, driver.steps[0], driver.steps, len(driver.asked)-asked)
		}
		restart()
	}
	driver.settled = true
	f.pass()
	unrepeated("verifier answered")
	if f.task().Status != "done" || len(driver.steps) != 2 {
		t.Fatalf("want the task finished by the second verifier, got %+v after %v", f.task().Build, driver.steps)
	}
	for _, req := range driver.asked {
		if req.Run != green.ID {
			t.Errorf("identified capture %s, want the retained %s", req.Run, green.ID)
		}
	}
}
