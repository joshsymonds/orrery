package integration_test

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestDeliveryClosureStaleDirector(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	first := p.ship(t)
	first.act(
		t,
		"installed",
		"capture",
		fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}},
	)
	a := p.agreement()
	a["operationId"] = "amend"
	a["expectedGeneration"] = 1
	a["constraints"] = "Preserve list 3"
	if c, b := p.request(t, "Agree", a); c != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "amendment")
	d.generation = 2
	d.act(
		t,
		"keep",
		"retain",
		fields{"subject": fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"}, "explanation": "Already covered"},
	)
	d.act(
		t,
		"delivered",
		"fulfill",
		fields{
			"releases":     []string{"fixed"},
			"observations": []string{"installed", "preserved"},
			"explanation":  "CLI meets both",
		},
	)
	d.send(t, fields{"prose": "Delivered"})
	p.returned(t, d.Session)
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	_, list := p.request(t, "Inspect", fields{})
	s := p.inspect(t, 0).Design
	for _, i := range s.Invocations {
		if i.Id == first.Session && i.State == "running" {
			text := first.run(t, fields{"argv": []string{"echo", "still running"}}, true)
			t.Errorf("Delivered=%v old Director %s after restart, open list=%s", s.Delivered != nil, text, list)
		}
	}
}

func TestDeliveryClosureStopRoute(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	p.until(t, func(s *v1.Design) bool { return len(s.Candidates[0].Checks) > 0 })
	r.act(t, "defect", "finding", fields{"text": "negative output incorrect"})
	r.act(t, "route", "correct", fields{"change": "render", "finding": "defect"})
	p.control(t, "stop", "stop", r.Session)
	s := p.returned(t, r.Session)
	if len(s.Notices) == 0 || s.Changes[0].Candidate != "" || len(s.Releases) != 0 {
		t.Fatal("recorded correction lost", s.Findings)
	}
	next := p.next(t, "Engineer", "correction")
	if !strings.Contains(next.Prompt, "negative output incorrect") {
		t.Fatal("missing correction")
	}
}

func acceptedCombination(t *testing.T) (*deliveryProject, *deliveryPeer, *deliveryPeer) {
	t.Helper()
	p, d := routingSetup(t)
	w := orderedChange("wire", "wire")
	w["objective"] = "Supply wire marker"
	d.act(t, "wire", "commission", w)
	wire := p.next(t, "Engineer", "commission")
	a := orderedChange("render", "list")
	a["integrates"] = []string{"wire"}
	d.act(t, "render", "commission", a)
	render := p.next(t, "Engineer", "commission")
	rev := wire.commit(t, "echo bad >wire")
	wire.finish(t, "ready", "ready")
	p.returned(t, wire.Session)
	routingMerge(t, render, rev)
	render.commit(t, "sed -i 's/:-null/-/' list")
	render.act(t, "sub", "submit", fields{"id": "fixed", "changes": []string{"wire", "render"}})
	render.finish(t, "ready", "assembled")
	p.accept(t)
	p.until(t, func(s *v1.Design) bool { return s.Changes[1].Phase == "accepted" })
	return p, d, render
}
func TestDeliveryClosureDuplicate(t *testing.T) {
	p, d, _ := acceptedCombination(t)
	d.notice(t, "accepted", "fixed")
	s := p.inspect(t, 0).Design
	if len(s.Notices) > 1 {
		d.notice(t, "accepted", "fixed")
		t.Errorf("two notices for same candidate delivered: %v", s.Notices)
	}
}
func TestDeliveryClosureRetainedCorrection(t *testing.T) {
	p, d, assembler := acceptedCombination(t)
	for _, n := range p.inspect(t, 0).Design.Notices {
		if n.Recipient == d.Session && n.Cause == "accepted" {
			d.notice(t, "accepted", "fixed")
		}
	}
	d.send(t, fields{"prose": "Agree on CLI behavior"})
	p.returned(t, d.Session)
	a := p.agreement()
	a["operationId"] = "amend"
	a["expectedGeneration"] = 1
	a["constraints"] = "Also preserve list 3"
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	d = p.next(t, "Director", "amendment")
	d.generation = 2
	d.act(
		t,
		"keep",
		"retain",
		fields{"subject": fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"}, "explanation": "Unchanged examples"},
	)
	for _, n := range p.inspect(t, 0).Design.Notices {
		if n.Recipient == d.Session && n.Cause == "accepted" {
			d.notice(t, "accepted", "fixed")
		}
	}
	d.act(
		t,
		"bad",
		"finding",
		fields{"text": "wire says bad", "subject": fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"}},
	)
	d.act(t, "back", "correct", fields{"change": "wire", "finding": "bad"})
	d.send(t, fields{"prose": "Return wire to the responsible Engineer"})
	p.returned(t, d.Session)
	wire := p.next(t, "Engineer", "correction")
	wire.generation = 2
	wire.commit(t, "echo good >wire")
	wire.act(t, "resolve", "resolve", fields{"finding": "bad", "explanation": "fixed wire"})
	wire.finish(t, "ready", "for reassembly")
	s := p.returned(t, wire.Session)
	if s.Changes[1].Engineer == assembler.Session {
		t.Fatal("assembler never received correction")
	}
	p.next(t, "Engineer", "reassemble")
}

func TestDeliveryClosureSummaryOnly(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	defect := "The tab escape in list output is broken"
	r.finish(t, "changes_requested", defect)
	e := p.next(t, "Engineer", "correction")
	s := p.inspect(t, 0).Design
	work := e.run(
		t,
		fields{"tool": "delivery_inspect", "input": fields{"designId": "list", "part": "work", "id": "fixed"}},
		true,
	)
	review := e.run(
		t,
		fields{"tool": "delivery_inspect", "input": fields{"designId": "list", "part": "work", "id": r.Session}},
		true,
	)
	if !strings.Contains(review, defect) {
		t.Fatal("summary missing even by execution")
	}
	if !strings.Contains(e.Prompt, defect) {
		t.Errorf(
			"no Reviewer summary in handoff. notice=%v, work[fixed] includes summary=%v, prompt includes review ID=%v",
			s.Notices,
			strings.Contains(work, defect),
			strings.Contains(e.Prompt, r.Session),
		)
	}
}
