package integration_test

import (
	"strings"
	"testing"
)

func TestDeliveryWakeIndependentQuestions(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a, b := p.independentWork(t)
	for _, x := range []struct {
		e    *deliveryPeer
		file string
	}{{a, "list"}, {b, "wire"}} {
		x.e.act(
			t,
			"delegate-"+x.file,
			"delegate",
			fields{"id": "write-" + x.file, "title": "patch", "brief": "fix " + x.file, "owned": []string{x.file}},
		)
	}
	left, right := p.pair(t, "Implementer", "assignment", "write-list")
	right.act(t, "ask-wire", "ask", fields{"event": "format", "detail": "Wire-only question about encoding"})
	b.notice(t, "format")
	a.finish(t, "blocked", "Awaiting writer")
	p.returned(t, a.Session)
	left.act(t, "ask-list", "ask", fields{"event": "format", "detail": "List-only question about whitespace"})
	next := p.next(t, "Engineer", "question")
	work := next.run(t, fields{"tool": "delivery_inspect", "input": fields{"designId": "list", "part": "work"}}, true)
	if strings.Contains(next.Prompt, "Wire-only") || strings.Contains(work, "Wire-only") ||
		!strings.Contains(next.Prompt, "List-only") {
		t.Error("Engineer needs only its own Assignment question")
	}
}

func TestDeliveryWakeRetainedRebuild(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	d.send(t, fields{"prose": "Installed, awaiting confirmation"})
	p.returned(t, d.Session)
	p.extra = p.target + "-second"
	a := p.agreement()
	a["operationId"] = "add"
	a["expectedGeneration"] = 1
	a["intent"] = "Use this CLI on both machines"
	if c, b := p.request(t, "Agree", a); c != 200 {
		t.Fatal(b)
	}
	d = p.next(t, "Director", "amendment")
	d.generation = 2
	d.act(
		t,
		"keep",
		"retain",
		fields{
			"subject":     fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"},
			"explanation": "Same executable and checks, install also on second target",
		},
	)
	c, b := p.request(
		t,
		"Control",
		fields{
			"designId":    "list",
			"generation":  2,
			"operationId": "addtarget",
			"grant":       fields{"candidate": "fixed", "destinations": []string{p.extra}},
		},
	)
	if c != 200 {
		t.Fatal(b)
	}
	pending := p.inspect(t, 0).Design
	if pending.Releases[0].Released || pending.Changes[0].Phase == "released" {
		t.Error("additional installation is pending")
	}
	sh := p.next(t, "Shipper", "accepted")
	sh.generation = 2
	if !sh.act(t, "add-install", "publish", p.extra).GetEffect().GetConfirmed() {
		t.Error("second destination missing")
	}
	sh.finish(t, "released", "installed on second machine")
	s := p.returned(t, sh.Session)
	if len(s.Reviews) != 1 || len(s.Candidates) != 1 || checkStarts(s) != 1 || len(s.Releases) != 1 {
		t.Fatal("unchanged software needs no new engineering or Review")
	}
	release := s.Releases[0]
	if !release.Released || len(release.Attempts) != 2 || release.Attempts[0].Destination != p.target ||
		!release.Attempts[0].Confirmed || release.Attempts[1].Destination != p.extra {
		t.Fatal(release)
	}
}

func TestDeliveryWakeSignalIdentity(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(t, "need", "wait", fields{"event": "device", "detail": "Need an attachment to test"})
	e.finish(t, "blocked", "waiting")
	p.returned(t, e.Session)
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	p.control(t, "first", "signal", fields{"event": "device", "detail": "phone-one"})
	p.control(t, "second", "signal", fields{"event": "device", "detail": "phone-two"})
	p.control(t, "unpause", "execution", "EXECUTION_INTENT_ACTIVE")
	next := p.next(t, "Engineer", "device")
	if !strings.Contains(next.Prompt, "phone-one") || strings.Contains(next.Prompt, "phone-two") {
		t.Error("wake must deliver the first device")
	}
	answer := next.act(t, "needanother", "wait", fields{"event": "device", "detail": "Need second attachment"})
	if answer.GetAnswer().GetDetail() != "phone-two" {
		t.Error("second attachment lost")
	}
}

func TestDeliveryWakeSignalDuringPause(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(
		t,
		"assign",
		"delegate",
		fields{"id": "writer", "title": "example", "brief": "write example", "owned": []string{"example"}},
	)
	i := p.next(t, "Implementer", "assignment")
	i.act(t, "need", "wait", fields{"event": "device", "detail": "Need attachment for writing example"})
	i.finish(t, "blocked", "wait for device")
	p.returned(t, i.Session)
	e.notice(t, "assignment returned")
	e.act(t, "need-engineer", "wait", fields{"event": "schema", "detail": "Need schema for my part"})
	e.finish(t, "blocked", "waiting on schema and example")
	p.returned(t, e.Session)
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	p.control(t, "here", "signal", fields{"event": "device", "detail": "ready now"})
	a := p.agreement()
	a["expectedGeneration"] = 1
	a["operationId"] = "amend"
	a["constraints"] = "Preserve populated behavior"
	if c, b := p.request(t, "Agree", a); c != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "amendment")
	d.generation = 2
	d.act(
		t,
		"keep",
		"retain",
		fields{
			"subject":     fields{"kind": "SUBJECT_KIND_CHANGE", "id": "render"},
			"explanation": "No change to work or assignment, proceed",
		},
	)
	d.send(t, fields{"prose": "Carry on"})
	p.returned(t, d.Session)
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	s := p.inspect(t, 0).Design
	if !s.Waits[0].Satisfied || s.Waits[1].Satisfied || s.Invocations[3].State == "retired" {
		t.Fatal("retention lost the writer's device event", s.Waits, s.Invocations)
	}
	if !strings.Contains(p.next(t, "Implementer", "device").Prompt, "ready now") {
		t.Error("writer missing device")
	}
}
