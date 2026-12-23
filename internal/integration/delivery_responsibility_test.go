package integration_test

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestDeliveryResponsibilityStopWorker(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(
		t,
		"work",
		"delegate",
		fields{"id": "patch", "title": "Render", "brief": "Write example", "owned": []string{"example"}},
	)
	i := p.next(t, "Implementer", "assignment")
	e.finish(t, "blocked", "Waiting for patch")
	p.returned(t, e.Session)
	rev := i.commit(t, "echo sample >example")
	p.control(t, "halt", "stop", i.Session)
	p.returned(t, i.Session)
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	s := p.inspect(t, 0).Design
	t.Log(s.Changes[0].Phase, s.Assignments[0].Revision == rev, s.Invocations[2].Fault, s.Notices, len(s.Invocations))
	if s.Assignments[0].Revision != rev || len(s.Notices) == 0 || len(s.Invocations) != 4 ||
		s.Invocations[3].Role != "Engineer" {
		t.Error("No handoff of the stopped Implementer's partial commit to the waiting Engineer")
	}
}

func TestDeliveryResponsibilityReroute(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	r.act(t, "gap", "finding", fields{"text": "A blank argument might print invalid JSON"})
	r.act(
		t,
		"interpret",
		"resolve",
		fields{"finding": "gap", "explanation": "I initially believed a blank argument was out of scope"},
	)
	r.act(t, "observe-gap", "capture", fields{"argv": []string{"./list", " "}})
	r.act(t, "route", "correct", fields{"change": "render", "finding": "gap"})
	r.finish(t, "changes_requested", "Correct the gap")
	e := p.next(t, "Engineer", "correction")
	if !strings.Contains(e.Prompt, "blank argument") {
		t.Fatal("prior disposition suppressed correction")
	}
	e.act(t, "fixed-gap", "resolve", fields{"finding": "gap", "explanation": "Handled blanks"})
	if len(p.inspect(t, 0).Design.Findings[0].Dispositions) != 2 {
		t.Fatal("lost earlier judgment")
	}
}

func TestDeliveryResponsibilityUnchangedAgreement(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.next(t, "Reviewer", "candidate")
	a := p.agreement()
	a["operationId"] = "reaffirm"
	a["expectedGeneration"] = 1
	if code, body := p.request(t, "Agree", a); code != 200 {
		t.Fatal(body)
	}
	s := p.inspect(t, 0).Design
	t.Log(
		"generation",
		s.Generation,
		"invocations",
		len(s.Invocations),
		"last cause",
		s.Invocations[len(s.Invocations)-1].Cause,
	)
	if s.Generation != 1 || len(s.Invocations) != 3 {
		t.Error("No change of intent, Review superseded")
	}
}

func TestDeliveryResponsibilitySpecialist(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	r.act(t, "consult", "consult", "Investigate input form")
	x := p.next(t, "Reviewer", "specialist")
	r.act(t, "gap", "finding", fields{"text": "Unexpected result with multiple inputs"})
	r.act(t, "route", "correct", fields{"change": "render", "finding": "gap"})
	x.run(
		t,
		fields{
			"tool": "delivery_act",
			"input": fields{
				"designId":    "list",
				"generation":  1,
				"operationId": "challenge",
				"resolve":     fields{"finding": "gap", "explanation": "I disagree. My example worked."},
			},
		},
		false,
	)
	x.act(t, "dissent", "finding", fields{"text": "My example worked"})
	x.finish(t, "inconclusive", "Still uncertain")
	r.notice(t, "fixed")
	r.finish(t, "accepted", "Retain the correction request for the Engineer")
	s := p.until(t, func(s *v1.Design) bool { return len(s.Candidates[0].Checks) > 0 && s.Reviews[0].Conclusion != 0 })
	t.Log(
		"finding",
		s.Findings[0],
		"Engineer changed",
		s.Changes[0].Engineer != s.Invocations[1].Id,
		"Releases",
		len(s.Releases),
		"next",
		s.Invocations[len(s.Invocations)-1].Role,
	)
	if len(s.Releases) > 0 {
		t.Error("Specialist disposition suppressed the lead Reviewer's correction")
	}
}

func TestDeliveryResponsibilityTwoQuestions(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(
		t,
		"commission",
		"commission",
		fields{
			"id":         "render",
			"objective":  "Fix list",
			"blueprints": []string{"empty", "populated"},
			"target":     "Accepted",
			"owned":      []string{"list"},
		},
	)
	d.act(t, "q1", "ask", fields{"event": "format", "detail": "Keep whitespace?"})
	d.act(t, "q2", "ask", fields{"event": "format", "detail": "Preserve ordering?"})
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Fixed")
	p.accept(t)
	p.until(t, func(s *v1.Design) bool { return len(s.Candidates[0].Checks) > 0 && s.Reviews[0].Conclusion != 0 })
	decision := fields{
		"observations": []string{"challenge"},
		"explanation":  "Expected empty behavior",
		"accounted": []fields{
			{
				"subject":     fields{"kind": "SUBJECT_KIND_WAIT", "id": "format"},
				"explanation": "Whitespace was out of scope",
			},
		},
	}
	d.run(
		t,
		fields{
			"tool":  "delivery_act",
			"input": fields{"designId": "list", "generation": 1, "operationId": "only-one", "fulfill": decision},
		},
		false,
	)
	decision["accounted"] = []fields{
		{"subject": fields{"kind": "SUBJECT_KIND_WAIT", "id": "q1"}, "explanation": "Whitespace was out of scope"},
		{"subject": fields{"kind": "SUBJECT_KIND_WAIT", "id": "q2"}, "explanation": "No ordering for an empty array"},
	}
	d.act(t, "both", "fulfill", decision)
}

func TestDeliveryResponsibilityCorrectionWait(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(
		t,
		"one",
		"commission",
		fields{
			"id":         "wire",
			"objective":  "wire protocol",
			"blueprints": []string{"populated"},
			"owned":      []string{"wire"},
		},
	)
	d.act(
		t,
		"two",
		"commission",
		fields{
			"id":         "render",
			"objective":  "render output",
			"blueprints": []string{"empty"},
			"owned":      []string{"list"},
			"integrates": []string{"wire"},
		},
	)
	d.finish(t, "done", "Both")
	a, b := p.pair(t, "Engineer", "commission", "render output")
	rev := b.commit(t, "echo bad >wire")
	b.finish(t, "ready", "Wire available")
	p.returned(t, b.Session)
	a.run(t, fields{"argv": []string{"git", "merge", "--ff-only", rev}}, true)
	a.commit(t, "sed -i 's/:-null/-/' list")
	a.act(t, "send", "submit", fields{"id": "combo", "changes": []string{"render", "wire"}})
	a.finish(t, "ready", "Both")
	r := p.next(t, "Reviewer", "candidate")
	r.act(t, "wire-bad", "finding", fields{"text": "repair wire"})
	r.act(t, "wire-fix", "correct", fields{"change": "wire", "finding": "wire-bad"})
	r.finish(t, "changes_requested", "Fix wire")
	b = p.next(t, "Engineer", "correction")
	p.control(t, "message", "message", "Let me know when the corrected wire contribution arrives")
	d = p.next(t, "Director", "owner message")
	d.act(t, "dep", "wait", fields{"event": "wire-ready", "change": "wire", "detail": "Need the corrected wire"})
	d.finish(t, "done", "Waiting on correction")
	p.returned(t, d.Session)
	b.commit(t, "echo good >wire")
	b.act(t, "fix-b", "resolve", fields{"finding": "wire-bad", "explanation": "fixed"})
	b.finish(t, "ready", "Corrected for reassembly")
	s := p.returned(t, b.Session)
	t.Log("wire", s.Changes[0].Phase, "last launch", s.Invocations[len(s.Invocations)-1].Cause, "wait", s.Waits[0])
	if !s.Waits[0].Satisfied {
		t.Error("Corrected contribution reached assembler but wait stayed unanswered")
	}
}

func TestDeliveryResponsibilityProbe(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	rev := r.commit(t, "echo './list 1 2' >probe")
	o := r.act(t, "probe-out", "capture", fields{"argv": []string{"sh", "probe"}}).Observation
	r.act(
		t,
		"probe-issue",
		"finding",
		fields{"text": "The second argument is dropped", "observations": []string{"probe-out"}},
	)
	r.finish(t, "changes_requested", "Two-argument case fails")
	p.returned(t, r.Session)
	wantExit(t, daemon.stop(t), 0)
	refs := p.git(t, "rev-list", "--all")
	t.Log("captured revision", o.Revision, "expected", rev, "reachable", strings.Contains(refs, rev))
	if o.Revision != rev || !strings.Contains(refs, rev) {
		t.Error("Recorded probe commit unreachable after cleanup")
	}
}

func TestDeliveryResponsibilityQueuedStop(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(
		t,
		"work",
		"delegate",
		fields{"id": "patch", "title": "Render", "brief": "Write example", "owned": []string{"example"}},
	)
	i := p.next(t, "Implementer", "assignment")
	i.act(t, "wait-phone", "wait", fields{"event": "device", "detail": "need device"})
	i.finish(t, "blocked", "Cannot reproduce")
	e.notice(t, "patch")
	p.returned(t, i.Session)
	e.act(t, "disposition", "assess", fields{"assignment": "patch", "explanation": "Take over directly"})
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	p.control(t, "ready", "signal", fields{"event": "device", "detail": "phone online"})
	s := p.inspect(t, 0).Design
	next := s.Assignments[0].Execution
	code, body := p.request(
		t,
		"Control",
		fields{"designId": "list", "generation": 1, "operationId": "cancel-pending", "stop": next},
	)
	if code != 200 {
		t.Fatal(code, body)
	}
	p.control(t, "unpause", "execution", "EXECUTION_INTENT_ACTIVE")
	s = p.inspect(t, 0).Design
	if s.Invocations[len(s.Invocations)-1].State != "ended" || s.Invocations[len(s.Invocations)-1].Id != next {
		t.Fatal(s.Invocations)
	}
}
