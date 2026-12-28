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
	t.Log(s.Releases[0], s.Invocations[2].Fault)
	p.next(t, "Director", "released")
	c, b := p.request(
		t,
		"Control",
		fields{"designId": "list", "generation": 1, "operationId": "try", "retry": sh.Session},
	)
	if c == 200 || !strings.Contains(b, "released") {
		t.Fatal(c, b)
	}
	s = p.inspect(t, 0).Design
	if s.Releases[0].Execution != sh.Session || len(s.Releases[0].Attempts) != 1 {
		t.Fatal(s.Releases[0])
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
	r.act(t, "historical", "finding", fields{"text": "Reproduced an issue with signed input on fixed"})
	r.finish(t, "changes_requested", "Signed input")
	s := p.returned(t, r.Session)
	if len(s.Findings) != 1 || s.Findings[0].Revision != s.Candidates[0].Revision || s.Findings[0].Actor != r.Session {
		t.Fatal(s.Findings)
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
	p.repo += "/"
	p.repair(t)
	p.accept(t)
	sh := p.next(t, "Shipper", "accepted")
	effect := sh.act(t, "install", "publish", p.target).Effect
	if !effect.Confirmed {
		t.Fatal(effect)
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
	answer := d.act(t, "wait-accept", "wait", fields{"change": "render", "event": "render-accepted", "detail": "judge once accepted", "requireAcceptance": true}).
		GetAnswer()
	t.Log("first", first, "second", second, "returned", answer, "phase", s.Changes[0].Phase)
	if answer.GetDetail() != first {
		t.Errorf("acceptance wait cites blocked unsubmitted revision")
	}
}

func TestDeliveryMilestoneRetarget(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.target = ""
	e := p.direct(t, "")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "offer", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Ready for Review")
	p.accept(t)
	p.until(t, func(s *v1.Design) bool { return s.Changes[0].Phase == "accepted" })
	p.control(t, "say", "message", "Acceptance completes this Design.")
	d := p.next(t, "Director", "owner message")
	d.act(t, "amend-target", "commission", fields{"id": "render", "target": "Accepted"})
	s := p.inspect(t, 0).Design
	if s.Changes[0].Candidate != "fixed" || len(s.Invocations) != 2 || !directorNotified(s) {
		t.Fatal("retarget discarded acceptance", s.Changes)
	}
	d.act(t, "done", "fulfill", fields{"observations": []string{"challenge"}, "explanation": "Accepted as requested"})
}

func TestDeliveryMilestoneMinimalAgreement(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	delete(a, "artifact")
	delete(a, "destinations")
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "agreement")
	m := orderedChange("render", "list")
	delete(m, "target")
	d.act(t, "work", "commission", m)
	d.finish(t, "done", "Commissioned")
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "send", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Fixed")
	p.accept(t)
	s := p.until(t, func(s *v1.Design) bool { return s.Changes[0].Phase == "accepted" })
	if len(s.Invocations) != 2 || !directorNotified(s) || len(s.Releases) > 0 {
		t.Fatal("accepted and stranded", s.Notices)
	}
	d = p.next(t, "Director", "accepted")
	d.act(t, "done", "fulfill", fields{"observations": []string{"challenge"}, "explanation": "Agreed work accepted"})
}

func TestDeliveryMilestoneRetryFailedReview(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	r.send(t, fields{"die": true})
	p.returned(t, r.Session)
	p.control(t, "status", "message", "Continue the review")
	d := p.next(t, "Director", "owner message")
	d.act(t, "again", "retryReview", "fixed")
	r = p.next(t, "Reviewer", "retry")
	r.finish(t, "accepted", "Verified")
	p.next(t, "Shipper", "accepted")
}
