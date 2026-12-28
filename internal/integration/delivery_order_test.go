package integration_test

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func orderedChange(id, owned string) fields {
	return fields{
		"id":         id,
		"owned":      []string{owned},
		"blueprints": []string{"empty"},
		"objective":  "fix list",
		"target":     "Accepted",
	}
}

func TestDeliveryOrderNarrow(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(t, "first", "commission", orderedChange("render", "example"))
	e := p.next(t, "Engineer", "commission")
	rev := e.commit(t, "echo partial > example")
	d.act(t, "second", "commission", orderedChange("render", "list"))
	e.finish(t, "blocked", "preserve partial example")
	s := p.returned(t, e.Session)
	if s.Invocations[0].Revision != rev {
		t.Error("historical commit lost from index")
	}
}

func TestDeliveryOrderDiscussion(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	a["authorizeWork"] = false
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	p.control(t, "talk", "message", "Clarify the empty behavior with me before we start")
	d := p.next(t, "Director", "owner message")
	if strings.Contains(d.Prompt, "commission") || strings.Contains(d.Prompt, "paused by the owner") {
		t.Error("discussion offers unauthorized work or tells the Director to resume")
	}
	input := fields{
		"designId":    "list",
		"generation":  1,
		"operationId": "early",
		"commission":  orderedChange("render", "list"),
	}
	refusal := d.run(t, fields{"tool": "delivery_act", "input": input}, false)
	if !strings.Contains(refusal, "authoriz") {
		t.Errorf("missing authorization guidance: %s", refusal)
	}
	d.act(t, "format", "ask", fields{"event": "choice", "detail": "Should empty be [] or null?"})
	d.finish(t, "done", "Await decision")
	p.returned(t, d.Session)
	p.control(t, "reply", "signal", fields{"event": "choice", "detail": "Use an array"})
	s := p.inspect(t, 0).Design
	if len(s.Invocations) != 0 || len(s.Changes) != 0 {
		t.Fatal(s.Invocations)
	}
	d = p.next(t, "Director", "choice")
	if !strings.Contains(d.Prompt, "Use an array") {
		t.Fatal("missing clarification")
	}
}

func TestDeliveryOrderObsolete(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(t, "first", "commission", orderedChange("render", "list"))
	e := p.next(t, "Engineer", "commission")
	e.act(t, "w", "wait", fields{"event": "fixture", "detail": "Need a device for reproduction"})
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "obsolete", "note", "Reproduced using local CLI. No longer need device.")
	e.act(t, "sub", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Fixed and tested locally")
	p.accept(t)
	p.until(t, func(s *v1.Design) bool { return s.Changes[0].Phase == "accepted" })
	decision := fields{"observations": []string{"challenge"}, "explanation": "Meets CLI agreement through acceptance"}
	req := fields{"designId": "list", "generation": 1, "operationId": "done", "fulfill": decision}
	d.run(t, fields{"tool": "delivery_act", "input": req}, false)
	decision["accounted"] = []fields{
		{
			"subject":     fields{"kind": "SUBJECT_KIND_WAIT", "id": "fixture"},
			"explanation": "Explicitly dropped by Engineer in note. Covered locally.",
		},
	}
	d.act(t, "accounted", "fulfill", decision)
}

func TestDeliveryOrderSpecialist(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	r.act(t, "focus", "consult", "Check negative numbers")
	sp := p.next(t, "Reviewer", "specialist")
	sp.act(t, "need", "ask", fields{"event": "numbers", "detail": "Are negatives in scope?"})
	d := p.next(t, "Director", "question")
	sp.finish(t, "inconclusive", "Waiting for answer")
	p.returned(t, sp.Session)
	d.act(t, "ans", "answer", fields{"event": "numbers", "detail": "yes, please check"})
	r.notice(t, "specialist returned", "Waiting for answer")
	r.notice(t, "numbers", "yes, please check")
	if s := p.inspect(t, 0).Design; len(s.Invocations) != 3 {
		t.Fatal(s.Invocations)
	}
}

func TestDeliveryOrderForwardIntegration(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	a := orderedChange("render", "list")
	a["integrates"] = []string{"wire"}
	d.act(t, "one", "commission", a)
	render := p.next(t, "Engineer", "commission")
	d.act(t, "two", "commission", orderedChange("wire", "wire"))
	wire := p.next(t, "Engineer", "commission")
	d.finish(t, "done", "Both commissioned")
	p.returned(t, d.Session)
	rev := wire.commit(t, "echo good >wire")
	wire.finish(t, "ready", "Wire available")
	p.returned(t, wire.Session)
	render.notice(t, wire.Session, rev)
	render.run(t, fields{"argv": []string{"git", "merge", "--ff-only", rev}}, true)
	render.commit(t, "sed -i 's/:-null/-/' list")
	render.act(t, "send", "submit", fields{"id": "combined", "changes": []string{"render", "wire"}})
	render.finish(t, "ready", "Combined")
	s := p.returned(t, render.Session)
	if len(s.Reviews) != 1 {
		t.Error("accepted submission failed to reach Review")
	}
}

func TestDeliveryOrderNarrowGrant(t *testing.T) {
	p := newDeliveryProject(t)
	p.extra = p.target + "-retired"
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	sh := p.next(t, "Shipper", "accepted")
	sh.finish(t, "blocked", "Second destination has been retired. Await confirmation.")
	p.returned(t, sh.Session)
	a := p.agreement()
	a["operationId"] = "amend"
	a["expectedGeneration"] = 1
	a["destinations"] = []string{p.target}
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "amendment")
	d.generation = 2
	d.act(
		t,
		"keep",
		"retain",
		fields{
			"subject":     fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"},
			"explanation": "Same software and checks, only one target remains.",
		},
	)
	code, b := p.request(
		t,
		"Control",
		fields{
			"designId":    "list",
			"operationId": "grant",
			"generation":  2,
			"grant":       fields{"candidate": "fixed", "destinations": []string{p.target}},
		},
	)
	if code != 200 {
		t.Fatal(b)
	}
	next := p.next(t, "Shipper", "accepted")
	next.generation = 2
	next.run(
		t,
		fields{
			"tool":  "delivery_act",
			"input": fields{"designId": "list", "generation": 2, "operationId": "removed", "publish": p.extra},
		},
		false,
	)
	next.act(t, "install", "publish", p.target)
	next.finish(t, "released", "One destination")
	s := p.returned(t, next.Session)
	if len(s.Reviews) != 1 || len(s.Releases) != 1 || !s.Releases[0].Released || len(s.Releases[0].Destinations) != 1 {
		t.Fatal(s.Releases)
	}
}

func TestDeliveryOrderEarlyResume(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	e.run(
		t,
		fields{
			"tool": "delivery_act",
			"input": fields{
				"designId":    "list",
				"generation":  1,
				"operationId": "try",
				"capture":     fields{"argv": []string{"./list"}},
			},
		},
		false,
	)
	p.control(t, "resume", "execution", "EXECUTION_INTENT_ACTIVE")
	got := e.act(t, "park", "wait", fields{"event": "resume", "detail": "owner paused the work"})
	if got.Answer != nil {
		return
	}
	e.finish(t, "blocked", "wait for resume")
	s := p.returned(t, e.Session)
	if !s.Waits[0].Satisfied {
		t.Error("missed resume between refusal and wait")
	}
}

func TestDeliveryOrderBlueprintDelta(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	bp := fields{"id": "empty", "expected": "Match the approved transcript", "references": []string{"transcript-one"}}
	a["blueprints"] = []fields{bp}
	if c, b := p.request(t, "Agree", a); c != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "agreement")
	d.finish(t, "done", "agreed")
	p.returned(t, d.Session)
	a["expectedGeneration"] = 1
	a["operationId"] = "amend"
	bp["references"] = []string{"transcript-two"}
	if c, b := p.request(t, "Agree", a); c != 200 {
		t.Fatal(b)
	}
	d = p.next(t, "Director", "amendment")
	if strings.Contains(d.Prompt, "no agreed behavior") || !strings.Contains(d.Prompt, "transcript-two") {
		t.Error("changed Blueprint reference reported as no agreed behavior")
	}
}

func TestDeliveryOrderPin(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.base = p.git(t, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "detached agreement base")
	a := p.agreement()
	a["authorizeWork"] = false
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	if refs := p.git(t, "for-each-ref", "--contains="+p.base); refs == "" {
		t.Error("agreed base remains unreachable", p.base)
	}
}

func TestDeliveryOrderSecondPause(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	p.control(t, "resume", "execution", "EXECUTION_INTENT_ACTIVE")
	p.control(t, "second", "execution", "EXECUTION_INTENT_PAUSED")
	got := e.act(t, "park", "wait", fields{"event": "resume", "detail": "owner paused the work again"})
	if got.Answer != nil {
		t.Fatal("consumed resume for previous pause")
	}
	e.finish(t, "blocked", "Paused")
	p.returned(t, e.Session)
	p.control(t, "resume-again", "execution", "EXECUTION_INTENT_ACTIVE")
	p.next(t, "Engineer", "resume")
}

func TestDeliveryOrderGrantAfterPartial(t *testing.T) {
	p := newDeliveryProject(t)
	p.extra = p.target + "-retired"
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	sh := p.next(t, "Shipper", "accepted")
	sh.act(t, "first", "publish", p.extra)
	sh.finish(t, "blocked", "Await destination decision")
	p.returned(t, sh.Session)
	p.control(t, "narrow", "grant", fields{"candidate": "fixed", "destinations": []string{p.target}})
	next := p.next(t, "Shipper", "accepted")
	next.act(t, "remaining", "publish", p.target)
	next.finish(t, "released", "Confirmed remaining destination")
	s := p.returned(t, next.Session)
	r := s.Releases[0]
	if !r.Released || len(r.Attempts) != 2 || !r.Attempts[0].Confirmed || r.Attempts[0].Destination != p.extra ||
		len(r.Destinations) != 1 ||
		r.Destinations[0] != p.target {
		t.Fatal("lost previous effect or wrong active grant", r)
	}
}
