package build

import (
	"context"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type assessedTask struct {
	stagedTask
	change func(*v1.ProofRecord_Verdicts)
}

func (s *assessedTask) InspectDelivery(
	ctx context.Context,
	auth proof.RunAuthority,
	a proof.Activation,
) ([]proof.StageProgress, error) {
	rows, err := s.stagedTask.InspectDelivery(ctx, auth, a)
	if err == nil && len(rows) == 1 && rows[0].Key.Stage == enginehost.TaskCandidate {
		s.change(rows[0].Verdicts)
	}
	return rows, err
}

// A settled doubt blocks credit without claiming a failed implementation.
// A failed assertion or failed execution still ends the try.
func TestTaskAssessmentDisposition(t *testing.T) {
	t.Parallel()
	const issue = "the independent control is absent"
	for _, tc := range []struct {
		name   string
		change func(*v1.ProofRecord_Verdicts)
		want   ActionKind
	}{
		{"missing", func(p *v1.ProofRecord_Verdicts) { p.Assertion.Outcome = v1.ProofRecord_OUTCOME_MISSING }, ActPark},
		{"conflict", func(p *v1.ProofRecord_Verdicts) { p.Execution.Outcome = v1.ProofRecord_OUTCOME_CONTRADICTORY }, ActPark},
		{"doubt", func(p *v1.ProofRecord_Verdicts) { p.Execution.Uncertainties = []string{"sample unknown"} }, ActPark},
		{"failed assertion", func(p *v1.ProofRecord_Verdicts) { p.Assertion.Outcome = v1.ProofRecord_OUTCOME_FAILED }, ActFail},
		{"failed command", func(p *v1.ProofRecord_Verdicts) {
			p.Execution.Outcome = v1.ProofRecord_OUTCOME_FAILED
			p.Assertion.Outcome = v1.ProofRecord_OUTCOME_MISSING
		}, ActFail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			service := &assessedTask{
				change: func(p *v1.ProofRecord_Verdicts) { tc.change(p); p.Assertion.Reason = issue },
			}
			r := &Runner{proofStages: enginehost.NewProofStages(service)}
			task := store.ChangeTask{Seq: 1, Version: 4, Evidence: suppliedPlan().Tasks[0].Evidence,
				Build: store.TaskBuild{Stage: StageGreen, Base: "base", Revision: "tip", Attempt: 2}}
			v := View{Epic: "change", Task: task, Run: &store.EvidenceRun{
				ID:       "run",
				Epic:     "change",
				Item:     "T1",
				Spec:     task.Evidence,
				Revision: "tip",
				Phase:    StageGreen,
				Ended:    passClock(),
			}}
			if err := r.readTaskProof(t.Context(), &v, "run"); err != nil {
				t.Fatal(err)
			}
			a := Decide(v)
			if a.Kind != tc.want || !strings.Contains(a.Reason, issue) {
				t.Fatalf("want %s with exact issue, got %+v", tc.want, a)
			}
			if a.Kind == ActPark {
				if a.Next.Held != HeldParked || a.Next.Attempt != 2 || a.Next.Revision != "tip" ||
					!strings.Contains(a.Reason, "task-candidate-result") ||
					!strings.Contains(a.Reason, "retry_task") {
					t.Fatalf("park lost scope or recourse: %+v", a)
				}
				if tc.name == "doubt" && !strings.Contains(a.Reason, "sample unknown") {
					t.Fatal(a.Reason)
				}
			}
		})
	}
}
