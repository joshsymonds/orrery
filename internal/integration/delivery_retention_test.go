package integration_test

import (
	"strings"
	"testing"
)

func TestDeliveryRetentionStale(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "c1", "commission", orderedChange("render", "example"))
	first := p.next(t, "Engineer", "commission")
	first.act(
		t,
		"work",
		"delegate",
		fields{"id": "patch", "title": "example", "brief": "Test example", "owned": []string{"example"}},
	)
	i := p.next(t, "Implementer", "assignment")
	first.finish(t, "blocked", "Wait for example")
	p.returned(t, first.Session)
	c := orderedChange("render", "list")
	c["objective"] = "Only repair list. Drop the example"
	d.act(t, "c2", "commission", c)
	d.send(t, fields{"prose": "Revised scope"})
	p.returned(t, d.Session)
	e := p.next(t, "Engineer", "commission")
	e.finish(t, "blocked", "Agreement conflicts, I cannot proceed.")
	s := p.returned(t, e.Session)
	if len(s.Invocations) != 5 || s.Invocations[4].Role != "Director" {
		t.Errorf("current blocked Engineer with no current Assignment or wait has no Director handoff")
	}
	i.finish(t, "blocked", "obsolete")
	s = p.returned(t, i.Session)
	if s.Changes[0].Engineer != e.Session {
		t.Error("obsolete worker resumed Engineer")
	}
}

func TestDeliveryRetentionRetainedAccepted(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	d.send(t, fields{"prose": "Awaiting owner amendment"})
	p.returned(t, d.Session)
	a := p.agreement()
	a["operationId"] = "revision"
	a["expectedGeneration"] = 1
	a["constraints"] = "Document installation"
	if c, b := p.request(t, "Agree", a); c != 200 {
		t.Fatal(b)
	}
	d = p.next(t, "Director", "amendment")
	d.generation = 2
	d.act(t, "doc", "commission", orderedChange("doc", "example"))
	e := p.next(t, "Engineer", "commission")
	e.generation = 2
	wait := fields{
		"event":             "source",
		"detail":            "Need the accepted implementation to document it",
		"change":            "render",
		"requireAcceptance": true,
	}
	e.act(t, "need", "wait", wait)
	e.finish(t, "blocked", "Need accepted revision")
	p.returned(t, e.Session)
	d.act(
		t,
		"keep",
		"retain",
		fields{
			"subject":     fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"},
			"explanation": "Render unaffected. Use it for documentation",
		},
	)
	t.Log("new identical wait", d.act(t, "again", "wait", wait).Answer)
	d.send(t, fields{"prose": "Continue once accepted"})
	p.returned(t, d.Session)
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	s := p.inspect(t, 0).Design
	if !s.Waits[0].Satisfied || !s.Waits[1].Satisfied || s.Changes[1].Engineer == e.Session {
		t.Errorf("only the later wait on the same accepted Change was satisfied")
	}
	t.Log(
		"candidate retained",
		s.Candidates[0].RetainedGeneration,
		"waits",
		s.Waits,
		"phase",
		s.Changes[1].Phase,
		"invocations",
		len(s.Invocations),
	)
}

func TestDeliveryRetentionAcceptanceNoCheck(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	delete(a, "checks")
	delete(a, "destinations")
	delete(a, "artifact")
	if c, b := p.request(t, "Agree", a); c != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "agreement")
	d.act(t, "start", "commission", orderedChange("render", "list"))
	d.send(t, fields{"prose": "Commissioned"})
	p.returned(t, d.Session)
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "sub", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "CLI fixed")
	r := p.next(t, "Reviewer", "candidate")
	r.act(t, "finding", "finding", fields{"text": "Only default for empty changed. CLI prints [] and [3]."})
	r.finish(t, "accepted", "Checked both outputs in terminal")
	d = p.next(t, "Director", "accepted")
	m := fields{"explanation": "Agreement asked for acceptance, reached on fixed per independent Review and finding."}
	d.act(t, "done", "fulfill", m)
	if p.inspect(t, 0).Design.Delivered == nil {
		t.Fatal("missing decision")
	}
}

func TestDeliveryRetentionRetainNotice(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "c1", "commission", orderedChange("render", "list"))
	d.send(t, fields{"prose": "Commissioned"})
	p.returned(t, d.Session)
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "send", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Submitted")
	p.accept(t)
	d = p.next(t, "Director", "accepted")
	d.send(t, fields{"prose": "Awaiting amendment"})
	p.returned(t, d.Session)
	d = withdrawDestinations(t, p)
	keep := fields{
		"subject":     fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"},
		"explanation": "Same agreement for list",
	}
	d.act(t, "keep", "retain", keep)
	s := p.inspect(t, 0).Design
	for _, notice := range s.Notices {
		if notice.Recipient == d.Session && notice.Source == "fixed" && notice.Cause == "accepted" {
			d.notice(t, "accepted")
			t.Errorf("received another provider prompt reporting own retention decision: %v", notice)
		}
	}
}

func TestDeliveryRetentionEffect(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	sh := p.next(t, "Shipper", "accepted")
	a := sh.act(t, "first", "publish", p.target)
	b := sh.act(t, "reconcile", "publish", p.target)
	if !a.Effect.Confirmed || !b.Effect.Confirmed {
		t.Fatal(a, b)
	}
	sh.finish(t, "released", "confirmed")
	s := p.returned(t, sh.Session)
	effects := s.Releases[0].Attempts
	if !strings.Contains(effects[0].String(), "changed:true") || strings.Contains(effects[1].String(), "changed:true") {
		t.Fatal(effects)
	}
}
