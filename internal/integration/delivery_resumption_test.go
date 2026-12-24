package integration_test

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestDeliveryResumptionAcceptance(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "c1", "commission", orderedChange("render", "list"))
	b := p.next(t, "Engineer", "commission")
	a := orderedChange("example", "example")
	a["integrates"] = []string{"render"}
	d.act(t, "c2", "commission", a)
	lead := p.next(t, "Engineer", "commission")
	d.send(t, fields{"prose": "commissioned"})
	p.returned(t, d.Session)
	lead.act(
		t,
		"dependency",
		"wait",
		fields{"event": "approved", "detail": "need accepted renderer", "change": "render", "requireAcceptance": true},
	)
	lead.finish(t, "blocked", "Waiting for accepted render")
	p.returned(t, lead.Session)
	b.commit(t, "sed -i 's/:-null/-/' list")
	b.act(t, "sub", "submit", fields{"id": "fixed"})
	b.finish(t, "ready", "fixed")
	r := p.next(t, "Reviewer", "candidate")
	p.until(t, func(s *v1.Design) bool { return len(s.Candidates[0].Checks) == 1 })
	d = withdrawDestinations(t, p)
	r.finish(t, "accepted", "works")
	p.returned(t, r.Session)
	d.notice(t, "prior Review")
	d.act(
		t,
		"keep-fixed",
		"retain",
		fields{
			"subject":     fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"},
			"explanation": "publication grant only changed",
		},
	)
	d.act(
		t,
		"keep-example",
		"retain",
		fields{
			"subject":     fields{"kind": "SUBJECT_KIND_CHANGE", "id": "example"},
			"explanation": "still need example on accepted version",
		},
	)
	if !p.inspect(t, 0).Design.Waits[0].Satisfied {
		t.Fatal("retained Engineer missed the accepted renderer")
	}
	p.next(t, "Engineer", "approved")
}

func TestDeliveryResumptionDoneQuestion(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(
		t,
		"delegate",
		"delegate",
		fields{"id": "doc", "title": "Example", "brief": "Write sample", "owned": []string{"example"}},
	)
	i := p.next(t, "Implementer", "assignment")
	i.act(t, "ask", "ask", fields{"event": "format", "detail": "Does this need a second example?"})
	e.notice(t, "format")
	i.commit(t, "echo demo >example")
	i.finish(t, "done", "Example complete. Should there be two?")
	p.returned(t, i.Session)
	e.notice(t, "assignment returned")
	e.act(t, "reply", "answer", fields{"event": "format", "detail": "One is enough"})
	s := p.inspect(t, 0).Design
	if len(s.Invocations) != 3 || !s.Waits[0].Satisfied {
		t.Fatal("answer should remain local", s.Invocations, s.Waits)
	}
}

func TestDeliveryResumptionMessages(t *testing.T) {
	p, d := routingSetup(t)
	d.send(t, fields{"prose": "I will await instructions"})
	p.returned(t, d.Session)
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	p.control(t, "msg-archive-221", "message", "Leave the archive untouched.")
	p.control(t, "request", "message", "Please proceed with the examples.")
	p.control(t, "resume", "execution", "EXECUTION_INTENT_ACTIVE")
	d = p.next(t, "Director", "owner message")
	if !strings.Contains(d.Prompt, "archive untouched") || !strings.Contains(d.Prompt, "proceed with the examples") {
		t.Error("Director missed queued owner instructions")
	}
}

func TestDeliveryResumptionRetarget(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	sh := p.next(t, "Shipper", "accepted")
	sh.act(t, "device", "wait", fields{"event": "connected", "detail": "destination available"})
	sh.finish(t, "blocked", "waiting for destination")
	p.returned(t, sh.Session)
	p.control(t, "accept-only", "message", "stop at acceptance")
	d := p.next(t, "Director", "owner message")
	d.act(t, "target", "commission", fields{"id": "render", "target": "Accepted"})
	p.control(t, "connect", "signal", fields{"event": "connected", "detail": "device ready"})
	s := p.inspect(t, 0).Design
	if len(s.Invocations) != 5 || !s.Waits[0].Satisfied {
		t.Fatal("device signal should not revive publication", s.Invocations, s.Waits)
	}
}
