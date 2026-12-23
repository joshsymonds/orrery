package integration_test

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestDeliveryMilestoneReadyRace(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "commission", "commission", orderedChange("render", "list"))
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "device", "wait", fields{"event": "phone", "detail": "exercise on phone when available"})
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	p.control(t, "available", "signal", fields{"event": "phone", "detail": "Device available"})
	e.finish(t, "ready", "Review now, still owe the phone exercise")
	p.returned(t, e.Session)
	p.control(t, "resume", "execution", "EXECUTION_INTENT_ACTIVE")
	s := p.inspect(t, 0).Design
	if s.Changes[0].Engineer == e.Session || !s.Waits[0].Satisfied {
		t.Fatal("lost wake after ready", s.Waits, s.Notices)
	}
}

func TestDeliveryMilestoneReleaseRetry(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	sh := p.next(t, "Shipper", "accepted")
	sh.act(t, "install", "publish", p.target)
	sh.run(t, fields{"argv": []string{"sh", "-c", "echo notes >scratch"}}, true)
	sh.finish(t, "released", "Installed")
	s := p.returned(t, sh.Session)
	t.Log(s.Releases[0], s.Invocations[3].Fault)
	p.next(t, "Director", "released")
	c, b := p.request(
		t,
		"Control",
		fields{"designId": "list", "generation": 1, "operationId": "try", "retry": sh.Session},
	)
	if c == 200 {
		next := p.next(t, "Shipper", "retry")
		next.act(t, "confirm", "publish", p.target)
		s = p.inspect(t, 0).Design
		t.Errorf(
			"already Released retried, new execution %s vs %s attempts %d released %v",
			s.Releases[0].Execution,
			sh.Session,
			len(s.Releases[0].Attempts),
			s.Releases[0].Released,
		)
	} else {
		if !strings.Contains(b, "released") {
			t.Fatal(c, b)
		}
	}
}

func TestDeliveryMilestoneStaleSubject(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "commission", "commission", orderedChange("render", "list"))
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Fixed")
	r := p.next(t, "Reviewer", "candidate")
	d.act(t, "revise", "commission", orderedChange("render", "example"))
	p.next(t, "Engineer", "commission")
	r.send(
		t,
		fields{
			"tool": "delivery_act",
			"input": fields{
				"designId":    "list",
				"operationId": "historical",
				"generation":  1,
				"finding":     fields{"text": "Reproduced an issue with signed input on fixed"},
			},
		},
	)
	var rep struct {
		Code   int
		Output string
	}
	if err := r.in.Decode(&rep); err != nil {
		t.Fatal(err)
	}
	t.Log(rep)
	r.finish(t, "changes_requested", "Signed input")
	s := p.returned(t, r.Session)
	if rep.Code != 0 && len(s.Findings) == 0 {
		t.Errorf("previous Candidate finding rejected (historical verdict %v)", s.Reviews[0].Conclusion)
	}
}

func TestDeliveryMilestoneReadyBeforeReview(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "commission", "commission", orderedChange("render", "list"))
	e := p.next(t, "Engineer", "commission")
	d.act(
		t,
		"need",
		"wait",
		fields{
			"event":  "render-ready",
			"change": "render",
			"detail": "Need the commit to set up an independent experiment before Review",
		},
	)
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Ready")
	r := p.next(t, "Reviewer", "candidate")
	r.finish(t, "inconclusive", "I need information about the experiment")
	s := p.returned(t, r.Session)
	if !s.Waits[0].Satisfied {
		t.Errorf("requested retained contribution ready at %v, wait %v", s.Changes[0].Revision, s.Waits[0])
	}
}

func TestDeliveryMilestonePath(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	repo := p.repo
	p.repo += "/"
	p.repair(t)
	p.accept(t)
	sh := p.next(t, "Shipper", "accepted")
	effect := sh.act(t, "install", "publish", p.target).Effect
	t.Log(effect)
	if !effect.Confirmed {
		a := p.agreement()
		a["repository"], a["expectedGeneration"], a["operationId"] = repo, 1, "clean"
		code, msg := p.request(t, "Agree", a)
		t.Errorf("unpublishable after successful acceptance, amend %d %s", code, msg)
	}
}

func TestDeliveryMilestoneRetainedSignal(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "one", "commission", orderedChange("render", "list"))
	e := p.next(t, "Engineer", "commission")
	e.act(t, "b", "delegate", fields{"id": "patch", "title": "Output", "brief": "Fix it", "owned": []string{"list"}})
	i := p.next(t, "Implementer", "assignment")
	i.act(t, "wait", "wait", fields{"event": "phone", "detail": "Need phone"})
	i.finish(t, "blocked", "Phone unavailable")
	p.returned(t, i.Session)
	e.notice(t, "patch")
	a := p.agreement()
	a["constraints"], a["expectedGeneration"], a["operationId"] = "Leave docs alone", 1, "amend"
	if c, b := p.request(t, "Agree", a); c != 200 {
		t.Fatal(b)
	}
	d2 := p.next(t, "Director", "amendment")
	d2.generation = 2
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
	s := p.inspect(t, 0).Design
	t.Log(s.Waits[0], s.Assignments[0].Execution, len(s.Invocations), s.Notices)
	if !s.Waits[0].Satisfied || s.Assignments[0].Execution == i.Session {
		c, b := p.request(
			t,
			"Control",
			fields{"designId": "list", "operationId": "retry", "generation": 2, "retry": i.Session},
		)
		t.Errorf("retained assignment lost event. retry %d %s", c, b)
	}
}

func TestDeliveryMilestoneAcceptanceRevision(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "one", "commission", orderedChange("render", "list"))
	e := p.next(t, "Engineer", "commission")
	first := e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "offer", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Submitted")
	p.accept(t)
	p.until(t, func(s *v1.Design) bool { return s.Changes[0].Phase == "accepted" })
	p.control(t, "new", "replaceEngineer", "render")
	follow := p.next(t, "Engineer", "replacement")
	second := follow.commit(t, "echo 'echo wrong' >>list")
	follow.finish(t, "blocked", "Partial experiment only. This version is broken.")
	s := p.returned(t, follow.Session)
	answer := d.act(t, "wait-accept", "wait", fields{"change": "render", "event": "render-accepted", "detail": "judge once accepted"}).
		GetAnswer()
	t.Log("first", first, "second", second, "returned", answer, "phase", s.Changes[0].Phase)
	if answer.GetDetail() != first {
		t.Errorf("acceptance wait cites blocked unsubmitted revision")
	}
}
