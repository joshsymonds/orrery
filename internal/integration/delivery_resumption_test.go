package integration_test

import (
	"path/filepath"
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

func TestDeliveryResumptionContribution(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "one", "commission", orderedChange("render", "list"))
	e := p.next(t, "Engineer", "commission")
	m := orderedChange("combo", "example")
	m["integrates"] = []string{"render"}
	d.act(t, "two", "commission", m)
	a := p.next(t, "Engineer", "commission")
	d.send(t, fields{"prose": "Combine both changes"})
	p.returned(t, d.Session)
	rev := e.commit(t, "sed -i 's/:-null/-/' list")
	e.finish(t, "ready", "Here is the render contribution for assembly")
	p.returned(t, e.Session)
	if got := a.act(
		t,
		"base-wait",
		"wait",
		fields{"change": "render", "event": "render-ready", "detail": "ready for assembly"},
	); got.GetAnswer().
		GetDetail() !=
		rev {
		t.Fatal("control did not find renderer")
	}
	d = withdrawDestinations(t, p)
	d.act(
		t,
		"keep",
		"retain",
		fields{
			"subject":     fields{"kind": "SUBJECT_KIND_CHANGE", "id": "render"},
			"explanation": "Keep completed renderer for assembly, unchanged. Only publication changed.",
		},
	)
	s := p.inspect(t, 0).Design
	got := d.act(
		t,
		"give",
		"wait",
		fields{"change": "render", "event": "source", "detail": "need retained contribution to combine"},
	)
	if got.GetAnswer().GetDetail() != rev {
		t.Errorf("ready revision unavailable after retention: %v", got)
	}
	if s.Changes[0].Engineer != e.Session {
		t.Error("started another Engineer for completed work")
	}
	a.finish(t, "blocked", "amended")
}
func TestDeliveryResumptionReviewWait(t *testing.T) {
	p := newDeliveryProject(t)
	marker := filepath.Join(p.root, "seen")
	stepReadoptWrite(
		t,
		filepath.Join(p.repo, "check"),
		"#!"+p.shell+"\nif [ ! -e "+marker+" ]; then touch "+marker+"; exit 1; fi\n",
	)
	p.git(t, "commit", "-qam", "Transient check")
	p.base = p.git(t, "rev-parse", "HEAD")
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "s", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "for review")
	r := p.next(t, "Reviewer", "candidate")
	r.act(t, "w", "wait", fields{"event": "phone", "detail": "device unavailable"})
	r.finish(t, "inconclusive", "Waiting for phone")
	p.returned(t, r.Session)
	e = p.next(t, "Engineer", "mandatory check failed")
	e.act(t, "again", "retryCheck", "check/fixed/0")
	p.until(t, func(s *v1.Design) bool { return len(s.Observations) == 2 })
	e.finish(t, "ready", "Check retry passed. Waiting for independent device review")
	s := p.returned(t, e.Session)
	if len(s.Invocations) != 4 || s.Observations[1].GetExitCode() != 0 {
		t.Fatal("unexpected escalation after retry", s.Invocations)
	}
	p.control(t, "device", "signal", fields{"event": "phone", "detail": "available"})
	p.next(t, "Reviewer", "phone")
}

func TestDeliveryResumptionObsoleteQuestion(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(t, "old", "ask", fields{"event": "phone", "detail": "Is the original phone required?"})
	d.send(t, fields{"prose": "await answer"})
	p.returned(t, d.Session)
	d = withdrawDestinations(t, p)
	d.act(t, "need", "wait", fields{"event": "phone", "detail": "waiting for phone observation"})
	d.send(t, fields{"prose": "wait for phone feedback"})
	p.returned(t, d.Session)
	c, b := p.request(
		t,
		"Control",
		fields{
			"designId":    "list",
			"operationId": "phone-now",
			"generation":  2,
			"signal":      fields{"event": "phone", "detail": "phone shows []"},
		},
	)
	if c != 200 {
		t.Fatal(b)
	}
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	c, b = p.request(
		t,
		"Control",
		fields{
			"designId":    "list",
			"operationId": "phone-now",
			"generation":  2,
			"signal":      fields{"event": "phone", "detail": "phone shows []"},
		},
	)
	if c != 200 {
		t.Fatal(b)
	}
	s := p.inspect(t, 0).Design
	if s.Waits[0].Satisfied || !s.Waits[1].Satisfied || len(s.Invocations) != 3 {
		t.Fatal("obsolete question consumed current signal", s.Waits)
	}
}

func TestDeliveryResumptionLateContribution(t *testing.T) {
	p, d := routingSetup(t)
	w := orderedChange("wire", "wire")
	w["owned"] = []string{"wire", "example"}
	d.act(t, "cw", "commission", w)
	b := p.next(t, "Engineer", "commission")
	m := orderedChange("render", "list")
	m["integrates"] = []string{"wire"}
	d.act(t, "ca", "commission", m)
	a := p.next(t, "Engineer", "commission")
	d.send(t, fields{"prose": "Assemble both"})
	p.returned(t, d.Session)
	b.act(
		t,
		"delegate",
		"delegate",
		fields{"id": "doc", "title": "Example", "brief": "check wire", "owned": []string{"example"}},
	)
	i := p.next(t, "Implementer", "assignment")
	rev := b.commit(t, "echo v1 >wire")
	b.finish(t, "ready", "wire contribution")
	p.returned(t, b.Session)
	routingMerge(t, a, rev)
	original := a.commit(t, "sed -i 's/:-null/-/' list")
	a.act(t, "combine", "submit", fields{"id": "combined", "changes": []string{"render", "wire"}})
	a.finish(t, "ready", "assembled")
	r := p.next(t, "Reviewer", "candidate")
	i.finish(t, "done", "Found another required case")
	next := p.next(t, "Engineer", "assignment returned")
	revised := next.commit(t, "echo v2 >wire")
	next.finish(t, "ready", "revised wire for assembly")
	s := p.returned(t, next.Session)
	if s.Changes[0].Revision != revised || s.Candidates[0].Revision != original {
		t.Fatal("lost contribution or moved Candidate", s.Changes, s.Candidates)
	}
	lead := p.next(t, "Engineer", "reassemble")
	routingMerge(t, lead, revised)
	lead.act(t, "combine2", "submit", fields{"id": "combined2", "changes": []string{"render", "wire"}})
	r.finish(t, "accepted", "original reviewed")
	s = p.returned(t, r.Session)
	if s.Changes[0].Candidate != "combined2" || len(s.Releases) > 0 {
		t.Fatal("stale Review advanced new Candidate")
	}
}

func TestDeliveryResumptionRetainAtReturn(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "cw", "commission", orderedChange("wire", "wire"))
	b := p.next(t, "Engineer", "commission")
	m := orderedChange("render", "list")
	m["integrates"] = []string{"wire"}
	d.act(t, "ca", "commission", m)
	a := p.next(t, "Engineer", "commission")
	a.act(t, "need", "wait", fields{"event": "wire-ready", "detail": "combine the two", "change": "wire"})
	a.finish(t, "blocked", "await wire")
	p.returned(t, a.Session)
	d.send(t, fields{"prose": "Assemble both"})
	p.returned(t, d.Session)
	rev := b.commit(t, "echo v1 >wire")
	d = withdrawDestinations(t, p)
	b.finish(t, "ready", "wire contribution")
	p.returned(t, b.Session)
	for _, id := range []string{"render", "wire"} {
		d.act(
			t,
			"keep-"+id,
			"retain",
			fields{
				"subject":     fields{"kind": "SUBJECT_KIND_CHANGE", "id": id},
				"explanation": "only removed publication, preserve engineering",
			},
		)
	}
	s := p.inspect(t, 0).Design
	if s.Changes[0].Engineer != b.Session || !s.Waits[0].Satisfied || s.Changes[0].Revision != rev {
		t.Fatal("retention should wake the assembler", s.Changes, s.Waits)
	}
	p.next(t, "Engineer", "wire-ready")
}
