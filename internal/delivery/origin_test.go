package delivery

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestTransferDirector(t *testing.T) {
	c, s, d := idleDesign()
	s.record.Conversation = "origin"
	s.notify(d.Id, "worker", "question format")
	s.Waits = []*v1.Dependency{{Recipient: d.Id, Reason: &v1.Signal{Event: "device"}}}
	worker := s.enqueue(engineer, "commission", d.Base, subject(changeKind, "list"))
	worker.State = running
	s.Changes = []*v1.Change{
		{Commission: &v1.Commission{Id: "list", Target: targetAccepted}, Engineer: worker.Id, Generation: 1},
	}
	d.State = running
	if s.transferDirector("foreign") == nil || s.transferDirector("origin") == nil || s.invocation("origin") != nil {
		t.Fatal("stole the role during a live turn")
	}
	d.State = ended
	next := s.direct("worker", "blocked", d.Base)
	if err := s.transferDirector("origin"); err != nil {
		t.Fatal(err)
	}
	if s.Generation != 1 || worker.State != running || next.State != retired {
		t.Fatal("changed ongoing work or left a Director queued", s.Design)
	}
	if s.responsible(d) || s.responsible(next) || !s.authorized(s.invocation("origin")) {
		t.Fatal("Director authority was not exclusive")
	}
	if s.Notices[0].Recipient != "origin" || s.Waits[0].Recipient != "origin" {
		t.Fatal("lost pending work", s.Design)
	}
	var sent []enginehost.DeliverRequest
	c.DirectorEvent = func(_ context.Context, r enginehost.DeliverRequest) error {
		sent = append(sent, r)
		return enginehost.ErrSessionBusy
	}
	if err := c.deliver(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if len(sent) == 0 || sent[0].ID != "origin" || s.Notices[0].DeliveredTo != "" {
		t.Fatal("lost pending events", sent)
	}
}

func TestConversationReviewHandoff(t *testing.T) {
	c, s, _ := idleDesign()
	s.DirectorSession = "origin"
	ch := &v1.Change{Commission: &v1.Commission{Id: "list", Target: targetAccepted}, Candidate: "fixed", Generation: 1}
	s.Changes = []*v1.Change{ch}
	worker := s.enqueue(engineer, "commission", "base", subject(changeKind, "list"))
	ch.Engineer = worker.Id
	worker.State = ended
	k := &v1.Candidate{Submission: &v1.Submission{Id: "fixed", Changes: []string{"list"}}, Generation: 1}
	s.Candidates = []*v1.Candidate{k}
	s.incomplete(&v1.Review{Generation: 1, Candidate: "fixed"}, "unresolved evidence", c.now())
	s.handoff(k)
	if len(s.Notices) != 2 || s.Notices[0].Cause != "Review incomplete" || s.Notices[1].Cause != "accepted" {
		t.Fatal(s.Notices)
	}
	for _, n := range s.Notices {
		if n.Recipient != "origin" {
			t.Fatal(n)
		}
	}
}
