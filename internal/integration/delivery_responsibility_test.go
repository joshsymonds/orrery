package integration_test

import (
	"strings"
	"testing"
)

func TestDeliveryJ9Consumed(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	p.control(t, "signal", "signal", fields{"event": "demo", "detail": "available"})
	if d.act(t, "wait", "wait", fields{"event": "demo", "detail": "need demo"}).Answer == nil {
		t.Fatal("early signal lost")
	}
	d.act(t, "used", "note", "I used the answer and am waiting for approval")
	d.act(t, "pending", "wait", fields{"event": "approval", "detail": "need approval"})
	d.finish(t, "done", "Await approval")
	s := p.returned(t, d.Session)

	if len(s.Invocations) != 0 || !s.Waits[0].Satisfied || s.Waits[1].Satisfied {
		t.Fatal("consumed answer bought a turn", s.Waits)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ9SeparateCauses(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(
		t,
		"start",
		"commission",
		fields{"id": "render", "objective": "empty list", "blueprints": []string{"empty"}, "owned": []string{"list"}},
	)
	d.act(t, "phone", "wait", fields{"event": "device", "detail": "inspect device once it becomes available"})
	d.finish(t, "done", "Waiting for device")
	p.returned(t, d.Session)
	e := p.next(t, "Engineer", "commission")
	e.act(t, "ask", "ask", fields{"event": "format", "detail": "Need Director decision"})
	e.finish(t, "blocked", "Need answer")
	p.returned(t, e.Session)
	later := p.next(t, "Director", "question")
	later.act(t, "reply", "answer", fields{"event": "format", "detail": "JSON"})
	later.finish(t, "done", "Resolved question. Original device wait still outstanding")
	p.returned(t, later.Session)
	next := p.next(t, "Engineer", "format")
	next.act(t, "hold", "wait", fields{"event": "input", "detail": "need fixture"})
	next.finish(t, "blocked", "Waiting for input")
	before := p.returned(t, next.Session)
	p.control(t, "available", "signal", fields{"event": "device", "detail": "ready"})
	s := p.inspect(t, 0).Design

	if len(s.Invocations) != len(before.Invocations) || len(s.Notices) != len(before.Notices)+1 ||
		!directorNotified(s) {
		t.Fatal("device observation lost after unrelated question")
	}
	d = p.next(t, "Director", "device")
	if !strings.Contains(d.Prompt, "ready") {
		t.Fatal(d.Prompt)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ9QuestionIdentity(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(
		t,
		"render",
		"commission",
		fields{"id": "render", "objective": "empty list", "blueprints": []string{"empty"}, "owned": []string{"list"}},
	)
	e := p.next(t, "Engineer", "commission")
	d.act(t, "clarify", "ask", fields{"event": "format", "detail": "Owner, should the new export support CSV?"})
	e.act(t, "ask", "ask", fields{"event": "format", "detail": "Director, how to format empty output?"})
	d.notice(t, "format")
	d.act(t, "reply", "answer", fields{"event": "format", "detail": "Empty JSON array"})
	s := p.inspect(t, 0).Design

	if s.Waits[0].Satisfied || !s.Waits[1].Satisfied {
		t.Fatal("answer also settled an owner question")
	}
	e.notice(t, "format", "Empty JSON array")
	p.control(t, "csv", "signal", fields{"event": "format", "detail": "Include CSV"})
	d.notice(t, "format", "Include CSV")
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ1CurrentDirector(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(
		t,
		"start",
		"commission",
		fields{"id": "render", "objective": "empty list", "blueprints": []string{"empty"}, "owned": []string{"list"}},
	)
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "sub", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "ready")
	p.next(t, "Reviewer", "candidate").finish(t, "accepted", "Checked")

	sh := p.next(t, "Shipper", "accepted")
	sh.act(t, "install", "publish", p.target)
	sh.finish(t, "released", "Installed")
	s := p.returned(t, sh.Session)
	if len(s.Invocations) != 3 {
		t.Fatal("second Director for the same Design")
	}
	d.notice(t, "released")
	o := d.act(t, "live", "capture", fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}})
	d.act(
		t,
		"close",
		"fulfill",
		fields{"releases": []string{"fixed"}, "observations": []string{o.Id}, "explanation": "Verified"},
	)
	d.finish(t, "done", "Delivered")
	if p.returned(t, d.Session).Delivered == nil {
		t.Fatal("missing judgment")
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ8IntentHistory(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(
		t,
		"render",
		"commission",
		fields{"id": "render", "objective": "empty list", "blueprints": []string{"empty"}, "owned": []string{"list"}},
	)
	e := p.next(t, "Engineer", "commission")
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	p.control(t, "resume", "execution", "EXECUTION_INTENT_ACTIVE")

	p.control(t, "replace", "replaceEngineer", "render")
	h := p.inspect(t, 0).Design.History
	var changes []string
	for _, entry := range h {
		switch entry.OperationId {
		case "pause", "resume", "replace":
			changes = append(changes, entry.Detail)
		}
	}
	if len(changes) != 3 || changes[0] == changes[1] || changes[2] != "render" {
		t.Fatal("lost control history", changes)
	}
	e.finish(t, "blocked", "Replaced")
	wantExit(t, daemon.stop(t), 0)
}
