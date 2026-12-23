package integration_test

import (
	"fmt"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"strings"
	"testing"
)

func routingSetup(t *testing.T) (*deliveryProject, *deliveryPeer) {
	t.Helper()
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	t.Cleanup(func() { wantExit(t, daemon.stop(t), 0) })
	p.agree(t)
	return p, p.next(t, "Director", "agreement")
}
func TestDeliveryRoutingCrossFinding(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "c1", "commission", orderedChange("render", "list"))
	p.next(t, "Engineer", "commission")
	d.act(t, "c2", "commission", orderedChange("data", "data"))
	old := p.next(t, "Engineer", "commission")
	old.act(t, "await", "wait", fields{"event": "device", "detail": "need device"})
	old.finish(t, "blocked", "device")
	p.returned(t, old.Session)
	d.act(t, "broken", "finding", fields{"subject": fields{"kind": "SUBJECT_KIND_CHANGE", "id": "render"}, "text": "Rendering duplicates the second item because data returns it twice"})
	d.act(t, "route", "correct", fields{"change": "data", "finding": "broken"})
	e := p.next(t, "Engineer", "correction")
	t.Log("explained in brief:", strings.Contains(e.Prompt, "duplicates the second"))
	t.Log(e.run(t, fields{"tool": "delivery_inspect", "input": fields{"designId": "list", "part": "findings", "id": "broken"}}, false))
	e.act(t, "fix", "resolve", fields{"finding": "broken", "explanation": "fixed"})
}
func TestDeliveryRoutingGrants(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	delete(a, "destinations")
	if c, b := p.request(t, "Agree", a); c != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "agreement")
	d.act(t, "c1", "commission", fields{"id": "render", "objective": "render", "owned": []string{"list"}, "blueprints": []string{"empty"}})
	d.finish(t, "done", "commissioned")
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "sub", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "ready")
	p.accept(t)
	p.until(t, func(s *v1.Design) bool { return s.Changes[0].Phase == "accepted" })
	p.control(t, "first", "grant", fields{"candidate": "fixed", "destinations": []string{p.target + "-first"}})
	sh := p.next(t, "Shipper", "accepted")
	sh.finish(t, "blocked", "unavailable")
	p.returned(t, sh.Session)
	p.control(t, "second", "grant", fields{"candidate": "fixed", "destinations": []string{p.target + "-second"}})
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	s := p.inspect(t, 0).Design
	t.Log("grants", s.History[len(s.History)-4:], s.Releases)
	if !strings.Contains(s.String(), "-first") {
		t.Error("no trace of first grant destination")
	}
}
func routingMerge(t *testing.T, e *deliveryPeer, rev string) {
	t.Helper()
	e.run(t, fields{"argv": []string{"git", "-c", "user.name=Example", "-c", "user.email=merge@example.test", "merge", "--no-edit", rev}}, true)
}
func TestDeliveryRoutingParallelRepair(t *testing.T) {
	p, d := routingSetup(t)
	a := orderedChange("render", "list")
	a["integrates"] = []string{"alpha", "beta"}
	d.act(t, "c1", "commission", a)
	lead := p.next(t, "Engineer", "commission")
	lead.commit(t, "sed -i 's/:-null/-/' list")
	for _, id := range []string{"alpha", "beta"} {
		d.act(t, "c"+id, "commission", orderedChange(id, id))
		e := p.next(t, "Engineer", "commission")
		rev := e.commit(t, "echo wrong >"+id)
		e.finish(t, "ready", "available")
		p.returned(t, e.Session)
		routingMerge(t, lead, rev)
	}
	d.finish(t, "done", "commissioned")
	lead.act(t, "sub", "submit", fields{"id": "assembled", "changes": []string{"render", "alpha", "beta"}})
	lead.finish(t, "ready", "ready")
	r := p.next(t, "Reviewer", "candidate")
	for _, id := range []string{"alpha", "beta"} {
		r.act(t, "bad"+id, "finding", fields{"text": "wrong " + id})
		r.act(t, "route"+id, "correct", fields{"change": id, "finding": "bad" + id})
	}
	r.finish(t, "changes_requested", "two defects")
	x, y := p.pair(t, "Engineer", "correction", "Subject: change alpha")
	for n, f := range []*deliveryPeer{x, y} {
		id := []string{"alpha", "beta"}[n]
		f.commit(t, "echo correct >"+id)
		f.act(t, "ok"+id, "resolve", fields{"finding": "bad" + id, "explanation": "corrected " + id})
		f.finish(t, "ready", "fixed")
		s := p.returned(t, f.Session)
		t.Log(id, s.Changes[n+1].Revision)
	}
	lead = p.next(t, "Engineer", "reassemble")
	s := p.inspect(t, 0).Design
	for n := 1; n <= 2; n++ {
		routingMerge(t, lead, s.Changes[n].Revision)
	}
	t.Log(lead.run(t, fields{"argv": []string{"cat", "alpha", "beta"}}, true))
	lead.act(t, "resub", "submit", fields{"id": "repaired", "changes": []string{"render", "alpha", "beta"}})
}
func TestDeliveryRoutingDirectorProse(t *testing.T) {
	p, d := routingSetup(t)
	msg := `{"status":"blocked","summary":"Example answer I propose for the worker"}`
	d.send(t, fields{"prose": msg})
	s := p.returned(t, d.Session)
	if i := s.Invocations[0]; i.Summary != msg {
		t.Error(fmt.Sprintf("Director prose reinterpreted as %s %q", i.Status, i.Summary))
	}
}
func TestDeliveryRoutingInvalidReturn(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(t, "a", "delegate", fields{"id": "doc", "brief": "Write example", "title": "Ex", "owned": []string{"example"}})
	i := p.next(t, "Implementer", "assignment")
	i.send(t, fields{"prose": "Here is a draft"})
	again := p.next(t, "", "summary")
	again.send(t, fields{"prose": `{"status":"done","summary":"draft"}`})
	s := p.returned(t, i.Session)
	t.Log(s.Invocations[2], s.Assignments[0])
	if s.Assignments[0].Outcome != 0 {
		t.Fatal("faulted unstructured result recorded as typed claim")
	}
}
func TestDeliveryRoutingRedirect(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "c1", "commission", orderedChange("render", "list"))
	e := p.next(t, "Engineer", "commission")
	e.act(t, "w", "wait", fields{"event": "device", "detail": "device unavailable"})
	e.finish(t, "blocked", "device")
	p.returned(t, e.Session)
	for _, id := range []string{"first", "second"} {
		d.act(t, id, "finding", fields{"text": "defect " + id})
		d.act(t, "route"+id, "correct", fields{"change": "render", "finding": id})
		if id == "first" {
			e = p.next(t, "Engineer", "correction")
			e.commit(t, "sed -i 's/:-null/-/' list")
		}
	}
	s := p.inspect(t, 0).Design
	if s.Changes[0].Engineer != e.Session {
		other := p.next(t, "Engineer", "correction")
		head := other.run(t, fields{"argv": []string{"git", "rev-parse", "HEAD"}}, true)
		t.Log("still running:", s.Invocations[2].State, "successor back at original base:", head == p.base)
		e.act(t, "closeFirst", "resolve", fields{"finding": "first", "explanation": "fixed"})
	}
}
func TestDeliveryRoutingDirectorAck(t *testing.T) {
	p, d := routingSetup(t)
	p.control(t, "msg", "message", "First request")
	d.notice(t, "owner message")
	d.finish(t, "done", "First response")
	s := p.returned(t, d.Session)
	p.control(t, "more", "message", "Also check x")
	second := p.next(t, "Director", "owner message")
	n := s.Notices[0]
	t.Log("advertised", strings.Contains(second.Prompt, "once handled"), n)
	if strings.Contains(second.Prompt, n.Id) {
		second.act(t, "ackold", "acknowledge", n.Id)
	}
}
func TestDeliveryRoutingRetainBlocked(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "c1", "commission", orderedChange("render", "list"))
	d.finish(t, "done", "await response")
	e := p.next(t, "Engineer", "commission")
	e.act(t, "device", "wait", fields{"event": "phone", "detail": "need device"})
	e.finish(t, "blocked", "waiting on phone")
	p.returned(t, e.Session)
	a := p.agreement()
	a["operationId"] = "amend"
	a["expectedGeneration"] = 1
	a["constraints"] = "clarify unrelated populated case only"
	if c, b := p.request(t, "Agree", a); c != 200 {
		t.Fatal(b)
	}
	d = p.next(t, "Director", "amendment")
	d.generation = 2
	d.act(t, "keep", "retain", fields{"subject": fields{"kind": "SUBJECT_KIND_CHANGE", "id": "render"}, "explanation": "Unaffected, still needs phone"})
	s := p.inspect(t, 0).Design
	if s.Changes[0].Engineer != e.Session {
		x := p.next(t, "Engineer", "retained")
		t.Log("wake before phone", x.Session, "waiting", s.Waits)
		t.Log("successor brief still lists dependency", strings.Contains(x.Prompt, "need device"))
	}
	if c, b := p.request(t, "Control", fields{"operationId": "connected", "designId": "list", "generation": 2, "signal": fields{"event": "phone", "detail": "connected"}}); c != 200 {
		t.Fatal(b)
	}
	s = p.inspect(t, 0).Design
	t.Log("wait", s.Waits, "notices", s.Notices)
	if s.Waits[0].Satisfied && len(s.Notices) == 0 {
		t.Fatal("signal satisfied but not delivered to active Engineer")
	}
}
func TestDeliveryRoutingMissingReady(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "sub", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.send(t, fields{"prose": "unstructured"})
	again := p.next(t, "", "summary")
	again.send(t, fields{"prose": `{"status":"ready","summary":"unstructured"}`})
	s := p.returned(t, e.Session)
	t.Log(s.Invocations[1].Fault, s.Invocations[1].Status, s.Reviews)
	if len(s.Reviews) > 0 {
		p.next(t, "Reviewer", "candidate")
		t.Fatal("review started after engine rejected the return")
	}
}
