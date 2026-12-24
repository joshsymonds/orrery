package integration_test

import (
	"os"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// A Director can answer a scheduling question before the check is repaired.
// Even an optimistic event name cannot establish that the retry passed.
func TestDeliveryReviewerSchedulingAnswer(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	a["checks"] = []string{"test -e " + p.root + "/available"}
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
	repair := p.next(t, "Engineer", "mandatory check failed")
	const event = "test-check-passed"
	r.act(t, "schedule", "ask", fields{"event": event, "detail": "Should we retry in the quiet window?"})
	d = p.next(t, "Director", "question")
	r.finish(t, "inconclusive", "Awaiting a passing mandatory check")
	p.returned(t, r.Session)
	d.act(t, "decision", "answer", fields{"event": event, "detail": "Yes. The check is still failed."})
	d.finish(t, "done", "Scheduled")
	s := p.returned(t, d.Session)
	if !s.Waits[0].Satisfied || len(s.Reviews) != 1 {
		t.Fatalf(
			"expected a settled question and one Review, satisfied=%t reviews=%d",
			s.Waits[0].Satisfied,
			len(s.Reviews),
		)
	}
	if err := os.WriteFile(p.root+"/available", []byte("ready"), 0600); err != nil {
		t.Fatal(err)
	}
	repair.act(t, "retry", "retryCheck", "check/fixed/0")
	resumed := p.next(t, "Reviewer", event)
	s = p.inspect(t, 0).Design
	if len(s.Reviews) != 2 || checkStarts(s) != 2 ||
		observed(t, s, s.Candidates[0].Checks[0]).GetExitCode() != 0 {
		t.Fatal("expected exactly one continuation after a passing retry", s.Reviews, s.Candidates[0])
	}
	resumed.finish(t, "accepted", "Check evidence confirmed")
	p.until(t, func(s *v1.Design) bool { return s.Reviews[1].Conclusion == v1.Conclusion_CONCLUSION_ACCEPTED })
	repair.finish(t, "ready", "Retry passed")
	p.returned(t, repair.Session)
}
