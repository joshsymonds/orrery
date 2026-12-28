package integration_test

import (
	"path/filepath"

	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestDeliveryCurrentStop(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "a", "commission", orderedChange("render", "list"))
	e := p.next(t, "Engineer", "commission")
	e.act(t, "b", "delegate", fields{"id": "patch", "title": "Output", "brief": "Fix it", "owned": []string{"list"}})
	i := p.next(t, "Implementer", "assignment")
	p.control(t, "halt", "stop", e.Session)
	s := p.returned(t, e.Session)
	t.Log("stopped", s.Invocations[0].Fault, s.Changes[0].Phase)
	i.finish(t, "blocked", "I need help.")
	s = p.returned(t, i.Session)
	if s.Changes[0].Engineer != e.Session {
		next := p.next(t, "Engineer", "assignment returned")
		t.Errorf("new Engineer launched %s without retry or reassignment, phase=%s", next.Session, s.Changes[0].Phase)
	}
}

func TestDeliveryCurrentProfile(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "a", "commission", orderedChange("render", "list"))
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	e.act(t, "sub", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "See fixed")
	s := p.returned(t, e.Session)
	t.Log("review", s.Invocations[1].State)
	a := p.agreement()
	stepReadoptWrite(
		t,
		filepath.Join(p.root, "config", "orrery", "role-definitions.toml"),
		"[example-peer]\nharness = \"claude\"\n\n[example-other]\nharness = \"claude\"\n",
	)
	a["operationId"], a["expectedGeneration"] = "settings", 1
	reviewProfile(t, a, "example-other")
	if c, b := p.request(t, "Agree", a); c != 200 {
		t.Fatal(b)
	}
	p.control(t, "unpause", "execution", "EXECUTION_INTENT_ACTIVE")
	p.next(t, "Reviewer", "candidate")
	s = p.inspect(t, 0).Design
	if s.Invocations[1].Profile != "example-other" {
		t.Errorf("running profile %s, agreement %s", s.Invocations[1].Profile, s.Agreements[0].Profiles["Reviewer"])
	}
}

func TestDeliveryCurrentArtifact(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	a["artifact"] = "./list"
	if c, b := p.request(t, "Agree", a); c != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "agreement")
	ch := orderedChange("render", "list")
	delete(ch, "target")
	d.act(t, "a", "commission", ch)
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "send", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Fixed")
	p.accept(t)
	sh := p.next(t, "Shipper", "accepted")
	r := sh.act(t, "put", "publish", p.target)
	if !r.GetEffect().GetConfirmed() {
		t.Errorf(
			"accepted ./list through grant, Review and Shipper launch, refused at installation: %s",
			r.GetEffect().GetUncertainty(),
		)
	}
}

func TestDeliveryCurrentWaitAfterRetain(t *testing.T) {
	retainedWait(t, false)
}

func TestDeliveryMilestoneRetainedSignal(t *testing.T) {
	retainedWait(t, true)
}

func retainedWait(t *testing.T, beforeRetention bool) {
	t.Helper()
	p, d := routingSetup(t)
	d.act(t, "one", "commission", orderedChange("render", "list"))
	e := p.next(t, "Engineer", "commission")
	e.act(t, "b", "delegate", fields{"id": "patch", "title": "Output", "brief": "Fix it", "owned": []string{"list"}})
	i := p.next(t, "Implementer", "assignment")
	i.act(t, "wait", "wait", fields{"event": "phone", "detail": "Need phone"})
	i.finish(t, "blocked", "Phone unavailable")
	p.returned(t, i.Session)
	e.notice(t, "patch")
	d.finish(t, "done", "Waiting on device")
	p.returned(t, d.Session)
	a := p.agreement()
	a["constraints"], a["expectedGeneration"], a["operationId"] = "Leave docs alone", 1, "amend"
	if c, b := p.request(t, "Agree", a); c != 200 {
		t.Fatal(b)
	}
	d2 := p.next(t, "Director", "amendment")
	d2.generation = 2
	signal := func() {
		t.Helper()
		if c, b := p.request(
			t,
			"Control",
			fields{
				"designId":    "list",
				"operationId": "found",
				"generation":  2,
				"signal":      fields{"event": "phone", "detail": "Available"},
			},
		); c != 200 {
			t.Fatal(b)
		}
	}
	if beforeRetention {
		signal()
	}
	d2.act(
		t,
		"keep",
		"retain",
		fields{
			"subject":     fields{"kind": "SUBJECT_KIND_CHANGE", "id": "render"},
			"explanation": "Same work and device needed",
		},
	)
	e.notice(t, "retained")
	if !beforeRetention {
		signal()
	}
	s := p.inspect(t, 0).Design
	t.Log(s.Waits[0], s.Assignments[0].Execution, len(s.Invocations), s.Notices)
	if !s.Waits[0].Satisfied || s.Assignments[0].Execution == i.Session {
		t.Errorf("consumed event with no recipient")
	}
}

func TestDeliveryCurrentHistory(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "one", "commission", orderedChange("render", "list"))
	e := p.next(t, "Engineer", "commission")
	e.act(t, "seen", "observe", fields{"text": "Empty prints null"})
	e.act(t, "gap", "finding", fields{"text": "Undesired output", "observations": []string{"seen"}})
	d.act(t, "req", "correct", fields{"finding": "gap", "change": "render"})
	e.notice(t, "correction")
	e.act(t, "agree", "resolve", fields{"finding": "gap", "explanation": "corrected"})
	d.act(t, "second", "commission", orderedChange("docs", "example"))
	p.next(t, "Engineer", "commission")
	d.act(t, "req2", "correct", fields{"finding": "gap", "change": "docs"})
	s := p.inspect(t, 0).Design
	routes := map[string]string{}
	for _, h := range s.History {
		if h.Cause == "correct" && h.Subject.GetKind() == v1.SubjectKind_SUBJECT_KIND_CHANGE && h.Detail == "gap" {
			routes[h.OperationId] = h.Subject.Id
		}
	}
	if routes["req"] != "render" || routes["req2"] != "docs" || s.Findings[0].CorrectionChange != "docs" {
		t.Fatal(routes, s.Findings)
	}
}

func TestDeliveryCurrentCrossCorrection(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	delete(a, "checks")
	if c, b := p.request(t, "Agree", a); c != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "agreement")
	render := orderedChange("render", "list")
	delete(render, "target")
	d.act(t, "one", "commission", render)
	e := p.next(t, "Engineer", "commission")
	d.act(t, "two", "commission", orderedChange("docs", "example"))
	b := p.next(t, "Engineer", "commission")
	k := e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "send", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Fixed")
	r := p.next(t, "Reviewer", "candidate")
	r.act(t, "docgap", "finding", fields{"text": "Manual should cover []"})
	d.act(t, "route", "correct", fields{"change": "docs", "finding": "docgap"})
	b.notice(t, "correction")
	doc := b.commit(t, "echo 'empty: []' >example")
	b.act(t, "docsend", "submit", fields{"id": "newdoc", "changes": []string{"docs"}})
	before := p.inspect(t, 0).Design
	t.Log("before", before.Changes[1], len(before.Notices))
	r.finish(t, "accepted", "CLI correct, note for docs")
	s := p.returned(t, r.Session)
	t.Log("after", s.Changes[1], s.Notices, "render", s.Changes[0].Phase, len(s.Releases))
	if s.Changes[1].Candidate != "newdoc" || s.Changes[1].Revision != doc || len(s.Releases) != 1 ||
		len(before.Notices) != len(s.Notices) {
		t.Errorf("unrelated Review erased new submission, set docs head to render=%v", s.Changes[1].Revision == k)
	}
}

func TestDeliveryCurrentScratch(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "one", "commission", orderedChange("render", "list"))
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.run(t, fields{"argv": []string{"sh", "-c", "./list >probe.txt"}}, true)
	e.act(t, "send", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Check commit only")
	p.next(t, "Reviewer", "candidate")
}

func TestDeliveryCurrentReadyWait(t *testing.T) {
	p, d := routingSetup(t)
	ch := orderedChange("render", "list")
	delete(ch, "target")
	d.act(t, "one", "commission", ch)
	e := p.next(t, "Engineer", "commission")
	d.act(
		t,
		"watch",
		"wait",
		fields{"event": "render-ready", "change": "render", "detail": "Tell me when the corrected commit is available"},
	)
	rev := e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "send", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.run(t, fields{"argv": []string{"sh", "-c", "./list >probe.txt"}}, true)
	e.finish(t, "ready", "Fixed")
	p.accept(t)
	p.next(t, "Shipper", "accepted")
	later := d.act(
		t,
		"again",
		"wait",
		fields{"event": "render-ready", "change": "render", "detail": "Tell me when the corrected commit is available"},
	)
	s := p.inspect(t, 0).Design
	t.Log("first", s.Waits[0], "second", s.Waits[1], "offer", later.Answer)
	if later.GetAnswer().GetDetail() != rev || !s.Waits[0].Satisfied {
		t.Errorf("early wait still pending at acceptance and fresh wait returns inline")
	}
}
