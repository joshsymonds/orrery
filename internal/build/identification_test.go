package build

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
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
}
