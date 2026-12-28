package integration_test

import (
	"strings"
	"testing"
)

func TestDeliveryRetirementFulfillWithRunningSpecialist(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	r.act(t, "focus", "consult", "Check negative numbers")
	sp := p.next(t, "Reviewer", "specialist")
	r.finish(t, "accepted", "Conforms; specialist advice no longer needed")
	d := p.ship(t)
	obs := d.act(t, "live", "capture", fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}})
	decision := fields{
		"releases": []string{"fixed"}, "observations": []string{obs.Observation.Id},
		"explanation": "Installed CLI meets the agreement",
	}
	d.act(t, "delivered", "fulfill", decision)
	s := p.returned(t, sp.Session)
	if s.Delivered == nil || len(s.Delivered.Releases) != 1 {
		t.Fatal(s.Delivered)
	}
}
func TestDeliveryRetirementFulfillWithRunningImplementer(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(t, "work", "delegate",
		fields{"id": "doc", "title": "Example", "brief": "Investigate example", "owned": []string{"example"}})
	i := p.next(t, "Implementer", "assignment")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "send", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Built without the optional example")
	p.accept(t)
	d := p.ship(t)
	obs := d.act(t, "live", "capture", fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}})
	decision := fields{
		"releases": []string{"fixed"}, "observations": []string{obs.Observation.Id},
		"explanation": "Installed CLI meets the agreement",
	}
	decision["accounted"] = []fields{
		{"subject": fields{"kind": "SUBJECT_KIND_ASSIGNMENT", "id": "doc"}, "explanation": "Example no longer needed"},
	}
	d.act(t, "delivered", "fulfill", decision)
	s := p.returned(t, i.Session)
	if s.Delivered == nil || len(s.Delivered.Releases) != 1 {
		t.Fatal(s.Delivered)
	}
}
func TestDeliveryRetirementFulfillWithSupersededReviewer(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	// Replacing the Engineer supersedes the first Candidate while Review is running.
	e.commit(t, `printf '#!/bin/sh\necho "[]"\n' >list`)
	e.act(t, "submit", "submit", fields{"id": "first", "changes": []string{"render"}})
	e.finish(t, "ready", "Offered")
	slow := p.next(t, "Reviewer", "candidate")
	p.control(t, "replace", "replaceEngineer", "render")
	fix := p.next(t, "Engineer", "replacement")
	fix.commit(t, `printf '#!/bin/sh\necho "[${1-}]"\n' >list`)
	fix.act(t, "submit2", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	fix.finish(t, "ready", "Corrected")
	p.accept(t)
	d := p.ship(t)
	obs := d.act(t, "live", "capture", fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}})
	decision := fields{
		"releases": []string{"fixed"}, "observations": []string{obs.Observation.Id},
		"explanation": "Installed CLI meets the agreement",
	}
	d.act(t, "delivered", "fulfill", decision)
	s := p.returned(t, slow.Session)
	if s.Delivered == nil || len(s.Delivered.Releases) != 1 {
		t.Fatal(s.Delivered)
	}
}
func TestDeliveryRetirementShipperScratchFile(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	sh := p.next(t, "Shipper", "accepted")
	receipt := sh.act(t, "install", "publish", p.target)
	t.Logf("effect confirmed=%v", receipt.GetEffect().GetConfirmed())
	sh.run(t, fields{"argv": []string{"sh", "-ec", "echo notes >shipping-notes.txt"}}, true)
	sh.finish(t, "released", "Installed CLI")
	s := p.returned(t, sh.Session)
	if !s.Releases[0].Released || len(s.Invocations) != 3 || !directorNotified(s) {
		t.Fatal(s.Invocations, s.Releases)
	}
}
func TestDeliveryRetirementDirectorScratchFile(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(t, "commission", "commission", fields{
		"id": "render", "objective": "Repair empty list", "blueprints": []string{"empty", "populated"},
		"owned": []string{"list", "example"},
	})
	d.run(t, fields{"argv": []string{"sh", "-ec", "echo plan >plan.txt"}}, true)
	d.send(t, fields{"prose": "Commissioned render."})
	s := p.returned(t, d.Session)
	if len(s.Notices) != 1 || s.DirectorSession != d.Session || len(s.Invocations) != 1 ||
		s.Invocations[0].Role != "Engineer" {
		t.Fatal(s.Notices, s.Invocations)
	}
}
func TestDeliveryRetirementWaitThenReady(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "dev", "wait", fields{"event": "device-ready", "detail": "Phone needed to exercise reconnect"})
	e.act(t, "send", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Candidate offered; device exercise still owed")
	p.next(t, "Reviewer", "candidate")
	p.control(t, "sig", "signal", fields{"event": "device-ready", "detail": "Phone is on the desk"})
	s := p.inspect(t, 0).Design
	if len(s.Invocations) != 3 || s.Changes[0].Engineer == e.Session {
		t.Fatal("missing wake", s.Invocations, s.Waits)
	}
	next := p.next(t, "Engineer", "device-ready")
	if !strings.Contains(next.Prompt, "Phone is on the desk") {
		t.Fatal(next.Prompt)
	}
}
func TestDeliveryRetirementAwaitSpecialist(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	id := r.act(t, "focus", "consult", "Check negative numbers").Id
	sp := p.next(t, "Reviewer", "specialist")
	r.act(t, "await", "wait", fields{"event": id, "detail": "Awaiting specialist advice"})
	r.finish(t, "inconclusive", "Need advice")
	p.returned(t, r.Session)
	sp.act(t, "negative", "note", "Signed input passed")
	sp.finish(t, "accepted", "Signed input passed")
	s := p.returned(t, sp.Session)
	if !s.Waits[0].Satisfied || len(s.Reviews) != 2 || len(s.Releases) != 0 {
		t.Fatal(s.Waits, s.Reviews)
	}
	next := p.next(t, "Reviewer", id)
	if !strings.Contains(next.Prompt, "Signed input passed") {
		t.Fatal(next.Prompt)
	}
	next.finish(t, "accepted", "Now verified")
	p.next(t, "Shipper", "accepted")
}
