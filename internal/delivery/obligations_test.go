package delivery

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/protocol"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func sampleState() *state {
	return &state{
		Design: &v1.Design{
			Generation: 1,
			Agreements: []*v1.AgreeRequest{{DesignId: "d", Base: "base"}},
			Execution:  active,
		},
		id: "d",
	}
}

func TestReplacementRetiresQueuedResponsibility(t *testing.T) {
	s := sampleState()
	ch := &v1.Change{Commission: &v1.Commission{Id: "render"}, Generation: 1}
	s.Changes = []*v1.Change{ch}
	s.assign(ch, "commission")
	first := s.invocation(ch.Engineer)
	s.assign(ch, "replacement")
	if first.State == queued {
		t.Fatal("superseded work still pending")
	}
}

func TestAnsweredWaitCannotReplaceTheRetry(t *testing.T) {
	s := sampleState()
	i := s.enqueue(implementer, "assignment", "base", subject(assignmentKind, "test"))
	a := &v1.Assignment{Brief: &v1.Delegate{Id: "test"}, Change: "render", Execution: i.Id}
	s.Assignments = []*v1.Assignment{a}
	if s.authorized(i) {
		t.Fatal("unattached Assignment has authority")
	}
	s.Changes = []*v1.Change{{Commission: &v1.Commission{Id: "render"}, Generation: 1}}
	if err := s.wait(i, &v1.Signal{Event: "device", Detail: "needed"}, false, new(v1.ActResponse)); err != nil {
		t.Fatal(err)
	}
	i.State = ended
	i.Status = blocked
	if err := s.retry(i.Id); err != nil {
		t.Fatal(err)
	}
	current := a.Execution
	if err := s.signal(&v1.Signal{Event: "device", Detail: "ready"}); err != nil {
		t.Fatal(err)
	}
	if a.Execution != current || len(s.Invocations) != 2 {
		t.Fatal("wait duplicated authority")
	}
}

func TestEveryRoutedCorrectionReachesItsEngineer(t *testing.T) {
	for _, status := range []string{"accepted", "changes_requested"} {
		t.Run(status, func(t *testing.T) {
			s := sampleState()
			s.Agreements[0].Destinations = []string{"/destination"}
			k := &v1.Candidate{
				Submission: &v1.Submission{Id: "combination", Changes: []string{"one", "two"}},
				Revision:   "candidate",
				Generation: 1,
			}
			s.Candidates = []*v1.Candidate{k}
			r := s.enqueue(reviewer, "candidate", k.Revision, subject(candidateKind, k.Submission.Id))
			for _, id := range k.Submission.Changes {
				ch := &v1.Change{Generation: 1, Commission: &v1.Commission{Id: id}, Candidate: k.Submission.Id}
				s.Changes = append(s.Changes, ch)
				s.assign(ch, "commission")
				s.invocation(ch.Engineer).State = ended
				s.Findings = append(s.Findings, &v1.Finding{Id: id, Actor: r.Id, Generation: 1})
				if err := s.correct(r, &v1.Correction{Change: id, Finding: id}); err != nil {
					t.Fatal(err)
				}
			}
			r.Status = status
			s.Reviews = []*v1.Review{{Generation: 1, Execution: r.Id, Candidate: k.Submission.Id}}
			s.recordOutcome(r)
			s.reviewed(r)
			if len(s.Releases) != 0 {
				t.Error("published over explicit corrections")
			}
			for _, ch := range s.Changes {
				if s.invocation(ch.Engineer).State != queued || ch.Candidate != "" {
					t.Error("missing correction", ch.Commission.Id)
				}
			}
		})
	}
}

func TestReviewCauseDoesNotSelectTools(t *testing.T) {
	s := sampleState()
	i := s.enqueue(reviewer, "specialist", "base", subject(candidateKind, "fixed"))
	if protocol.DeliveryRoleHint(i.Id) != reviewer {
		t.Fatalf("lead Reviewer has %s tools", protocol.DeliveryRoleHint(i.Id))
	}
}

func TestRetainUsesLateCommit(t *testing.T) {
	s := sampleState()
	ch := &v1.Change{Commission: &v1.Commission{Id: "render"}, Generation: 1}
	s.Changes = []*v1.Change{ch}
	s.assign(ch, "commission")
	i := s.invocation(ch.Engineer)
	s.Agreements = append(s.Agreements, s.agreement())
	s.Generation++
	i.State, i.Status, i.Revision = ended, ready, "late"
	if err := s.retainChange(&v1.Accounting{Subject: i.Subject, Explanation: "still relevant"}); err != nil {
		t.Fatal(err)
	}
	if next := s.invocation(ch.Engineer); next.Base != "late" {
		t.Fatal("lost retained base", next.Base)
	}
}
