package integration_test

import (
	"strings"
	"testing"
)

func TestDeliveryContinuityConsumed(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(t, "one", "ask", fields{"event": "format", "detail": "How to format?"})
	p.control(t, "respond", "signal", fields{"event": "format", "detail": "Use JSON"})
	d.notice(t, "format", "Use JSON")
	n := p.inspect(t, 0).Design.Notices
	d.act(t, "ack", "acknowledge", n[len(n)-1].Id)
	d.act(t, "used", "note", "Resolved format with JSON")
	d.act(t, "other", "wait", fields{"event": "device", "detail": "Wait for device"})
	d.finish(t, "done", "Waiting only for device")
	s := p.returned(t, d.Session)
	if len(s.Invocations) != 1 {
		extra := p.next(t, "Director", "format")
		t.Errorf("unrequested extra Director %s for %s; waits %v", extra.Session, s.Invocations[1].Cause, s.Waits)
	}
}
func TestDeliveryContinuityNarrow(t *testing.T) {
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
			"id":         "render",
			"objective":  "Render and example",
			"blueprints": []string{"empty"},
			"owned":      []string{"list", "example"},
		},
	)
	e := p.next(t, "Engineer", "commission")
	e.act(
		t,
		"delegate",
		"delegate",
		fields{"id": "doc", "title": "Example", "brief": "Write sample", "owned": []string{"example"}},
	)
	i := p.next(t, "Implementer", "assignment")
	i.act(t, "resource", "wait", fields{"event": "available", "detail": "Waiting for device"})
	i.finish(t, "blocked", "Await device")
	p.returned(t, i.Session)
	d.act(
		t,
		"two",
		"commission",
		fields{
			"id":         "render",
			"objective":  "Only list, cancel example",
			"blueprints": []string{"empty"},
			"owned":      []string{"list"},
		},
	)
	p.next(t, "Engineer", "commission")
	p.control(t, "event", "signal", fields{"event": "available", "detail": "Device ready"})
	s := p.inspect(t, 0).Design
	if s.Assignments[0].Execution != i.Session {
		extra := p.next(t, "Implementer", "available")
		t.Errorf(
			"obsolete Assignment restarted, Change owned=%v generation=%v, new prompt owns example=%v",
			s.Changes[0].Commission.Owned,
			s.Changes[0].Generation,
			strings.Contains(extra.Prompt, "Owned paths: example"),
		)
	}
}
func TestDeliveryContinuityPauseMessage(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	p.control(t, "tell", "message", "Please clarify the design")
	d.finish(t, "done", "Pausing")
	p.returned(t, d.Session)
	p.control(t, "resume", "execution", "EXECUTION_INTENT_ACTIVE")
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	s := p.inspect(t, 0).Design
	if len(s.Invocations) != 2 || s.Invocations[1].Role != "Director" {
		t.Errorf("message remains on %s Director after resume and restart %v", s.Invocations[0].State, s.Notices)
	}
}
func TestDeliveryContinuityRetainBlocked(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	sh := p.next(t, "Shipper", "accepted")
	sh.finish(t, "blocked", "Target unavailable")
	p.returned(t, sh.Session)
	a := p.agreement()
	a["operationId"] = "amend"
	a["expectedGeneration"] = 1
	a["intent"] = "Render lists as JSON (clarification)"
	if code, body := p.request(t, "Agree", a); code != 200 {
		t.Fatal(body)
	}
	d := p.next(t, "Director", "amendment")
	d.generation = 2
	d.act(
		t,
		"keep",
		"retain",
		fields{"subject": fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"}, "explanation": "Outputs unchanged"},
	)
	if code, body := p.request(
		t,
		"Control",
		fields{"designId": "list", "operationId": "again", "generation": 2, "retry": sh.Session},
	); code != 200 {
		t.Fatal(body)
	}
	s := p.inspect(t, 0).Design
	if s.Releases[0].Execution == sh.Session {
		t.Errorf("only Shipper is from generation 1 after retain at generation %v", s.Candidates[0].RetainedGeneration)
	}
}
func TestDeliveryContinuityRetainEvidence(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	d.act(t, "live", "capture", fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}})
	d.finish(t, "done", "Observed")
	p.returned(t, d.Session)
	a := p.agreement()
	a["operationId"] = "amend"
	a["expectedGeneration"] = 1
	a["intent"] = "Only empty output matters now"
	if code, body := p.request(t, "Agree", a); code != 200 {
		t.Fatal(body)
	}
	d = p.next(t, "Director", "amendment")
	d.generation = 2
	d.act(
		t,
		"keep",
		"retain",
		fields{"subject": fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"}, "explanation": "Outputs unchanged"},
	)
	d.act(
		t,
		"close",
		"fulfill",
		fields{
			"releases":     []string{"fixed"},
			"observations": []string{"live"},
			"explanation":  "Retained result still applies, same deployed CLI and inputs. Observed [] meets the remaining requirement.",
		},
	)
}
func TestDeliveryContinuitySpecialist(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	r.act(t, "help", "consult", "Investigate optional behavior")
	x := p.next(t, "Reviewer", "specialist")
	x.finish(t, "inconclusive", "No hardware")
	r.notice(t, "fixed", "No hardware")
	r.finish(t, "accepted", "Serious concern about handling two arguments")
	sh := p.next(t, "Shipper", "accepted")
	if !strings.Contains(sh.Prompt, "Serious concern") {
		t.Error("Reviewer summary missing")
	}
}
func TestDeliveryContinuityRoleFailure(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	profiles, ok := a["profiles"].(map[string]string)
	if !ok {
		t.Fatal("missing profiles")
	}
	profiles["Implementer"] = "example-undefined"
	if code, body := p.request(t, "Agree", a); code != 200 {
		t.Fatal(body)
	}
	d := p.next(t, "Director", "agreement")
	d.act(
		t,
		"one",
		"commission",
		fields{
			"id":         "render",
			"objective":  "Render and example",
			"blueprints": []string{"empty"},
			"owned":      []string{"list", "example"},
		},
	)
	e := p.next(t, "Engineer", "commission")
	e.act(
		t,
		"delegate",
		"delegate",
		fields{"id": "doc", "title": "Example", "brief": "Write sample", "owned": []string{"example"}},
	)
	s := p.inspect(t, 0).Design
	s = p.returned(t, s.Assignments[0].Execution)
	t.Log(s.Invocations[len(s.Invocations)-1].Fault, s.Notices)
	for _, n := range s.Notices {
		if n.Recipient == e.Session {
			return
		}
	}
	t.Error("Engineer never told")
}
func TestDeliveryContinuityDirectorProse(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.finish(t, "done", "Ready")
	p.returned(t, d.Session)
	p.control(t, "chat", "message", "What does list output?")
	d = p.next(t, "Director", "owner message")
	if len(d.Schema) != 0 {
		t.Fatal("Director conversation requires structured output")
	}
	d.act(t, "reply", "note", "The design requires []")
	d.send(t, fields{"prose": "The design requires []"})
	s := p.returned(t, d.Session)
	if s.Invocations[1].Fault != "" {
		t.Errorf("owner conversation generated format failure %+v", s.Invocations[1].Fault)
	}
}
func TestDeliveryContinuityLateAssignment(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(
		t,
		"delegate",
		"delegate",
		fields{"id": "doc", "title": "Example", "brief": "Investigate example", "owned": []string{"example"}},
	)
	i := p.next(t, "Implementer", "assignment")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "send", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Built")
	r := p.next(t, "Reviewer", "candidate")
	i.finish(t, "done", "No issues identified")
	next := p.next(t, "Engineer", "assignment returned")
	next.act(t, "use", "assess", fields{"assignment": "doc", "explanation": "No work needed"})
	next.finish(t, "ready", "Candidate unchanged")
	s := p.returned(t, next.Session)
	if len(s.Reviews) != 1 || s.Reviews[0].Execution != r.Session {
		t.Fatal(s.Reviews)
	}
	r.act(t, "defect", "finding", fields{"text": "missed edge case"})
}
func TestDeliveryContinuityHistoricalArtifact(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	live := fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}}
	d.act(t, "live", "capture", live)
	d.finish(t, "done", "Observed")
	p.returned(t, d.Session)
	a := p.agreement()
	a["operationId"] = "amend"
	a["expectedGeneration"] = 1
	a["artifact"] = "check"
	if code, body := p.request(t, "Agree", a); code != 200 {
		t.Fatal(body)
	}
	d = p.next(t, "Director", "amendment")
	d.generation = 2
	d.act(t, "live2", "capture", live)
}
func TestDeliveryContinuityOldWait(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(t, "device", "wait", fields{"event": "old-phone", "detail": "Need phone for populated output"})
	e.finish(t, "blocked", "Need phone")
	p.returned(t, e.Session)
	a := p.agreement()
	a["operationId"] = "amend"
	a["expectedGeneration"] = 1
	a["intent"] = "Only empty output, drop phone"
	a["blueprints"] = []fields{{"id": "empty", "expected": "[]"}}
	if code, body := p.request(t, "Agree", a); code != 200 {
		t.Fatal(body)
	}
	d := p.next(t, "Director", "amendment")
	d.generation = 2
	d.act(
		t,
		"narrow",
		"commission",
		fields{
			"id":         "render",
			"objective":  "Only empty; no phone required",
			"blueprints": []string{"empty"},
			"owned":      []string{"list"},
		},
	)
	d.finish(t, "done", "Amended")
	e = p.next(t, "Engineer", "commission")
	e.generation = 2
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "send", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Built")
	r := p.next(t, "Reviewer", "candidate")
	r.finish(t, "accepted", "Verified")
	sh := p.next(t, "Shipper", "accepted")
	sh.generation = 2
	sh.act(t, "install", "publish", p.target)
	sh.finish(t, "released", "Installed")
	d = p.next(t, "Director", "released")
	d.generation = 2
	d.act(t, "live", "capture", fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}})

	d.act(
		t,
		"close",
		"fulfill",
		fields{
			"releases":     []string{"fixed"},
			"observations": []string{"live"},
			"explanation":  "Empty output confirmed. Phone dropped from scope.",
		},
	)
}
func TestDeliveryContinuityReleasePause(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(
		t,
		"one",
		"commission",
		fields{"id": "render", "objective": "Render", "blueprints": []string{"empty"}, "owned": []string{"list"}},
	)
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "send", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Built")
	p.accept(t)
	sh := p.next(t, "Shipper", "accepted")
	sh.act(t, "install", "publish", p.target)
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	sh.finish(t, "released", "Installed")
	p.returned(t, sh.Session)
	d.finish(t, "done", "Pausing")
	p.returned(t, d.Session)
	p.control(t, "resume", "execution", "EXECUTION_INTENT_ACTIVE")
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	s := p.inspect(t, 0).Design
	if !s.Releases[0].Released || len(s.Invocations) != 5 || s.Invocations[4].Role != "Director" {
		t.Errorf(
			"Release remains undelivered to %s Director after resume and restart %v",
			s.Invocations[0].State,
			s.Notices,
		)
	}
}
