package integration_test

import (
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestDeliveryReviewerSchedulingAnswer(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()

	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "agreement")
	d.act(t, "work", "commission", orderedChange("render", "list"))
	d.finish(t, "done", "Deliver once accepted")
	p.returned(t, d.Session)
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "submit", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Ready for Review")
	r := p.next(t, "Reviewer", "candidate")

	const event = "review-window"
	r.act(t, "schedule", "ask", fields{"event": event, "detail": "Is the new rendering in scope?"})
	d = p.next(t, "Director", "question")
	r.finish(t, "inconclusive", "Awaiting a scope decision")
	p.returned(t, r.Session)
	d.act(t, "decision", "answer", fields{"event": event, "detail": "Yes, include the new rendering."})
	d.finish(t, "done", "Scheduled")
	p.returned(t, d.Session)
	resumed := p.next(t, "Reviewer", event)
	s := p.inspect(t, 0).Design
	if !s.Waits[0].Satisfied || len(s.Reviews) != 2 || checkStarts(s) != 0 {
		t.Fatal(s.Reviews)
	}
	resumed.finish(t, "accepted", "Static inspection complete")
	p.until(t, func(s *v1.Design) bool { return s.Reviews[1].Conclusion == v1.Conclusion_CONCLUSION_ACCEPTED })
}
