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
