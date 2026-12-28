package delivery

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/knowledge"
	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func originWait(t *testing.T, s *state, id string, reason *v1.Signal) *v1.Signal {
	t.Helper()
	out := &v1.ActResponse{Id: id}
	d := s.invocation(s.DirectorSession)
	if err := s.wait(d, reason, false, out); err != nil {
		t.Fatal(err)
	}
	if reason.QuestionId != "" {
		s.ask(d, reason)
	}
	return out.Answer
}

func amendOrigin(t *testing.T, c *Controller, s *state) {
	t.Helper()
	a := proto.CloneOf(s.agreement())
	a.ExpectedGeneration, a.OperationId, a.Intent = s.Generation, "amend", "Only the new device"
	c.recordAgreement(s, a, "amendment")
	data, err := marshalSnapshot(s.record)
	if err != nil {
		t.Fatal(err)
	}
	s.record = new(v1.DeliveryRecord)
	if err := proto.Unmarshal(data, s.record); err != nil {
		t.Fatal(err)
	}
	s.Design = s.record.Design
}

func TestOriginAmendmentWaits(t *testing.T) {
	c, s, _ := idleDesign()
	s.DirectorSession = "origin"
	q := &v1.Signal{Event: "device", Detail: "Use the original device?", QuestionId: "first"}
	originWait(t, s, q.QuestionId, q)
	originWait(t, s, "watch", &v1.Signal{Event: "ready", Detail: "original device"})
	s.direct("worker", "earlier result", s.agreement().Base)
	amendOrigin(t, c, s)

	if err := s.reconciled(new(v1.Fulfillment)); err != nil {
		t.Error(err)
	}
	index, err := knowledge.View(s.Design, nil, "index", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(index.Waits) != 0 || len(index.Notices) != 1 || index.Notices[0].Cause != "amendment" {
		t.Error("obsolete work in index", index.Waits, index.Notices)
	}
	s.gate = &lock{}
	var sent []string
	c.DirectorEvent = func(_ context.Context, r enginehost.DeliverRequest) error {
		sent = append(sent, r.Text)
		return enginehost.ErrSessionBusy
	}
	if err := c.deliver(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	c.Wait()
	if len(sent) != 1 || !strings.Contains(sent[0], "amendment") {
		t.Error("expected only the amendment", sent)
	}

	originWait(t, s, "current", &v1.Signal{Event: "device", Detail: "new device"})
	if err := s.reconciled(new(v1.Fulfillment)); err == nil {
		t.Error("ignored current wait")
	}
	if err := s.signal(&v1.Signal{Event: "device", QuestionId: "first"}); err == nil {
		t.Error("accepted explicit answer to obsolete question")
	}
	for _, event := range []string{"device", "ready"} {
		if err := s.signal(&v1.Signal{Event: event, Detail: "observed"}); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.Waits) != 3 || s.Waits[0].Satisfied || s.Waits[1].Satisfied || !s.Waits[2].Satisfied ||
		s.Signals[0].QuestionId != "" || !proto.Equal(s.Waits[0].Reason, q) {
		t.Error("obsolete request consumed a current signal or history lost", s.Waits, s.Signals)
	}
}

func TestOriginAmendmentSignals(t *testing.T) {
	c, s, _ := idleDesign()
	s.DirectorSession = "origin"
	for _, event := range []string{"device", "early"} {
		if err := s.signal(&v1.Signal{Event: event, Detail: "original"}); err != nil {
			t.Fatal(err)
		}
	}
	amendOrigin(t, c, s)
	if err := s.signal(&v1.Signal{Event: "early", Detail: "current"}); err != nil {
		t.Fatal(err)
	}
	if got := originWait(t, s, "new", &v1.Signal{Event: "device", Detail: "Ready?", QuestionId: "new"}); got != nil {
		t.Error("question took a previous signal", got)
	}
	early := &v1.Signal{Event: "early", Detail: "Ready?", QuestionId: "early"}
	if got := originWait(t, s, early.QuestionId, early); got.GetDetail() != "current" {
		t.Error("lost a current signal that preceded the question", got)
	}
	if len(s.Signals) != 3 || s.Waits[1].SignalPosition != 3 {
		t.Fatal("signal history changed", s.Signals, s.Waits)
	}
}

func TestOriginAmendmentNotices(t *testing.T) {
	c, s, _ := idleDesign()
	s.DirectorSession = "origin"
	q := &v1.Signal{Event: "format", Detail: "Which format?", QuestionId: "format"}
	originWait(t, s, q.QuestionId, q)
	if err := s.signal(&v1.Signal{Event: q.Event, Detail: "text"}); err != nil {
		t.Fatal(err)
	}
	s.Releases = []*v1.Release{{Candidate: "candidate", Host: "batch"}}
	s.forwardQuestion("batch", q, new(*v1.Signal))
	amendOrigin(t, c, s)
	if s.waitingForAnswer("origin") {
		t.Error("previous answer awaiting delivery kept the Director waiting")
	}
	if err := s.answer(s.invocation("origin"), &v1.Signal{QuestionId: "batch/format", Event: q.Event}); err == nil {
		t.Error("answered superseded relay")
	}
	if len(s.Notices) != 4 || s.Notices[1].SignalPosition != 1 || s.Notices[1].DeliveredTo != "" ||
		s.Notices[1].Acknowledged || s.Notices[1].SupersededBy != 2 || s.Notices[2].SignalPosition != 0 {
		t.Error("notice history lost", s.Notices)
	}
}

func TestOriginAmendmentRetainedChange(t *testing.T) {
	c, s, _ := idleDesign()
	s.DirectorSession = "origin"
	ch := &v1.Change{Generation: 1, Commission: &v1.Commission{Id: "list"}}
	s.Changes = []*v1.Change{ch}
	s.assign(ch, "commission")
	e := s.invocation(ch.Engineer)
	e.State = running
	originWait(t, s, "watch", &v1.Signal{Event: "result", Change: "list", Detail: "need work"})
	device := &v1.Signal{Event: "device", Detail: "need device"}
	if err := s.wait(e, device, false, &v1.ActResponse{Id: "device"}); err != nil {
		t.Fatal(err)
	}
	amendOrigin(t, c, s)
	if err := s.retainChange(&v1.Accounting{Subject: e.Subject, Explanation: "same work"}); err != nil {
		t.Fatal(err)
	}
	if err := s.signal(&v1.Signal{Event: "device", Detail: "available"}); err != nil {
		t.Fatal(err)
	}
	ch = s.change("list")
	e = s.invocation(ch.Engineer)
	e.State, e.Status, e.Revision, ch.Revision = ended, ready, "commit", "commit"
	if !s.Waits[1].Satisfied || s.contribution(ch) || len(s.Signals) != 1 {
		t.Fatal("lost retained Engineer wait or offered work to the previous Director", s.Waits, s.Signals)
	}
}

func TestOriginAmendmentBeforeTransfer(t *testing.T) {
	c, s, _ := idleDesign()
	s.record.Conversation = "origin"
	if err := s.signal(&v1.Signal{Event: "earlier", Detail: "previous"}); err != nil {
		t.Fatal(err)
	}
	amendOrigin(t, c, s)
	if err := s.signal(&v1.Signal{Event: "device", Detail: "current"}); err != nil {
		t.Fatal(err)
	}
	if err := s.transferDirector("origin"); err != nil {
		t.Fatal(err)
	}
	if got := s.invocation("origin").PriorSignals; got != 1 {
		t.Fatalf("transfer moved the signal boundary to %d, want 1", got)
	}
}
