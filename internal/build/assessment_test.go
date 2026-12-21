package build

import (
	"context"
	"errors"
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

type rejectedTask struct {
	stagedTask
	err error
}

func (s *rejectedTask) PrepareStage(
	context.Context, proof.RunAuthority, proof.ActivationSpec, proof.StageBinding,
) (proof.StageKey, error) {
	return proof.StageKey{}, s.err
}

func TestTaskAssessmentHandoff(t *testing.T) {
	t.Parallel()
	first := &enginehost.TaskAssessmentError{Stage: enginehost.TaskWitness, Request: "review",
		Observations: []string{"pre-fix"}, Issue: "first return " + strings.Repeat("detail ", store.TurnReasonMax)}
	service := &rejectedTask{}
	r := &Runner{proofStages: enginehost.NewProofStages(service)}
	task := store.ChangeTask{Seq: 1, Version: 4, Evidence: suppliedPlan().Tasks[0].Evidence,
		Build: store.TaskBuild{Stage: StageGreen, Base: "base", Revision: "tip", Attempt: 2}}
	view := View{Epic: "change", Task: task, Run: &store.EvidenceRun{ID: "run", Epic: "change", Item: "T1",
		Spec: task.Evidence, Revision: "tip", Phase: StageGreen, Ended: passClock()}}
	for _, cause := range []error{proof.ErrStale, proof.ErrForbidden, errors.New("transport")} {
		service.err = errors.Join(first, cause)
		v := view
		if err := r.readTaskProof(t.Context(), &v, "run"); !errors.Is(err, cause) || v.assessment != nil {
			t.Errorf("assessment masked %v: %v", cause, err)
		}
	}
	service.err = errors.Join(first)
	view.Task.Build.NoVerdicts = withSeen("", "earlier", "unrelated")
	if err := r.readTaskProof(t.Context(), &view, "run"); err != nil {
		t.Fatal(err)
	}
	park := Decide(view)
	if park.Kind != ActPark {
		t.Fatalf("expected planner decision, got %+v", park)
	}
	view.Task.Build = park.Next
	if name, ok := repeatOf(park.Next.NoVerdicts, "unrelated"); !ok || name != "earlier" {
		t.Fatal("discarded unrelated no-verdict")
	}
	retry := Decide(view)
	if retry.Kind != ActMove || retry.Next.Rerun != 0 {
		t.Fatalf("expected original receipt, got %+v", retry)
	}
	view.Task.Build = retry.Next
	again := *first
	again.Issue = strings.Repeat("explanation ", store.TurnReasonMax) + "different wording"
	service.err = &again
	view.assessment = nil
	if err := r.readTaskProof(t.Context(), &view, "run"); err != nil {
		t.Fatal(err)
	}
	repeat := Decide(view)
	if repeat.Kind != ActPark || !strings.Contains(repeat.Reason, first.Issue) ||
		!strings.Contains(repeat.Reason, again.Issue) || repeat.Next.Rerun != 0 {
		t.Error("need prior and current issue on same unchanged observation")
	}
	text := store.CapTurnText(repeat.Reason)
	if !strings.Contains(text, "different wording") || !strings.Contains(text, "retry_task") ||
		!strings.Contains(text, "pre-fix") {
		t.Errorf("planner lost the current rejection or action after capping the park: %s", text)
	}
}
