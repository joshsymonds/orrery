package integration_test

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/waittest"
)

func TestDeliveryCrossingAskPair(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(
		t,
		"assign",
		"delegate",
		fields{"id": "doc", "title": "Example", "brief": "Write sample", "owned": []string{"example"}},
	)
	i := p.next(t, "Implementer", "assignment")
	for _, name := range []string{"format", "case"} {
		i.act(t, "ask-"+name, "ask", fields{"event": name, "detail": "decide " + name})
		e.notice(t, name)
	}
	i.finish(t, "blocked", "Need both")
	p.returned(t, i.Session)
	e.notice(t, "assignment returned")
	e.act(t, "reply1", "answer", fields{"event": "format", "detail": "JSON"})
	next := p.next(t, "Implementer", "format")
	e.act(t, "reply2", "answer", fields{"event": "case", "detail": "uppercase"})
	s := p.inspect(t, 0).Design

	for _, n := range s.Notices {
		if n.Recipient == next.Session && n.Source == "case" {
			return
		}
	}
	t.Errorf("no notice of second answer for active successor %s", next.Session)
}

func TestDeliveryCrossingSameEvent(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	for _, id := range []string{"one", "two"} {
		e.act(t, "wait"+id, "wait", fields{"event": "device", "detail": "need attachment " + id})
		if id == "two" {
			p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
		}
		p.control(t, "signal"+id, "signal", fields{"event": "device", "detail": "attached " + id})
		if id == "one" {
			e.notice(t, "device", id)
		}
		if id == "one" {
			e.act(t, "ack", "acknowledge", "notice-1")
		}
	}
	e.finish(t, "blocked", "Still waiting on second device")
	p.returned(t, e.Session)
	p.control(t, "unpause", "execution", "EXECUTION_INTENT_ACTIVE")
	s := p.inspect(t, 0).Design
	if s.Changes[0].Engineer == e.Session {
		t.Errorf("no wake with outstanding answer %v waits %v", s.Notices, s.Waits)
	}
}

func TestDeliveryCrossingPauseAssignment(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(
		t,
		"assign",
		"delegate",
		fields{"id": "doc", "title": "Example", "brief": "Check sample", "owned": []string{"example"}},
	)
	i := p.next(t, "Implementer", "assignment")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "send", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	p.control(t, "hold", "execution", "EXECUTION_INTENT_PAUSED")
	i.finish(t, "blocked", "Example contradicts list output")
	p.returned(t, i.Session)
	e.finish(t, "ready", "Review list")
	p.returned(t, e.Session)
	p.control(t, "resume", "execution", "EXECUTION_INTENT_ACTIVE")
	s := p.inspect(t, 0).Design
	if s.Changes[0].Engineer == e.Session && s.Notices[0].DeliveredTo == "" {
		t.Errorf("notice left with ended Engineer %s, %v", s.Invocations[1].State, s.Notices)
	}
}

func TestDeliveryCrossingOmittedWait(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	d.act(
		t,
		"another",
		"commission",
		fields{
			"id":         "alternate",
			"objective":  "Evaluate alternate example",
			"owned":      []string{"example"},
			"blueprints": []string{"empty"},
		},
	)
	p.next(t, "Engineer", "commission")
	d.act(t, "wait", "wait", fields{"event": "comparison", "change": "alternate", "detail": "Compare alternative"})
	d.act(t, "see", "capture", fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}})
	d.act(
		t,
		"end",
		"fulfill",
		fields{
			"releases":     []string{"fixed"},
			"observations": []string{"see"},
			"explanation":  "Installed meets requirements. No longer need alternate comparison.",
			"accounted": []fields{
				{
					"subject":     fields{"kind": "SUBJECT_KIND_CHANGE", "id": "alternate"},
					"explanation": "Not needed including comparison wait",
				},
			},
		},
	)
}

func TestDeliveryCrossingSignalText(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(t, "wait", "wait", fields{"event": "device", "detail": "need device"})
	e.finish(t, "blocked", "waiting")
	p.returned(t, e.Session)
	p.control(t, "reply", "signal", fields{"event": "device", "detail": "ready, test fixture DB_PASSWORD=example-only"})
	next := p.next(t, "Engineer", "device")
	s := p.inspect(t, 0).Design
	if strings.Contains(s.String(), "example-only") || strings.Contains(next.Prompt, "example-only") {
		t.Errorf(
			"unmasked in record=%v, prompt=%v",
			strings.Contains(s.String(), "example-only"),
			strings.Contains(next.Prompt, "example-only"),
		)
	}
}

func TestDeliveryCrossingStopAfterRelease(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	d.act(
		t,
		"add",
		"commission",
		fields{
			"id":         "other",
			"objective":  "Additional tests",
			"owned":      []string{"example"},
			"blueprints": []string{"empty"},
		},
	)
	e := p.next(t, "Engineer", "commission")
	d.act(t, "o", "observe", fields{"text": "Install works"})
	d.act(
		t,
		"end",
		"fulfill",
		fields{
			"releases":     []string{"fixed"},
			"observations": []string{"o"},
			"explanation":  "All required behaviors confirmed",
			"accounted": []fields{
				{
					"subject":     fields{"kind": "SUBJECT_KIND_CHANGE", "id": "other"},
					"explanation": "No need for other tests",
				},
			},
		},
	)
	d.finish(t, "done", "Delivered")
	s := p.returned(t, d.Session)
	if s.Invocations[len(s.Invocations)-1].State != "running" {
		return
	}
	code, body := p.request(
		t,
		"Control",
		fields{"designId": "list", "generation": 1, "operationId": "stop", "stop": e.Session},
	)
	if code != 200 {
		t.Errorf("running after Delivered, stop=%d %s", code, body)
	}
}

func TestDeliveryCrossingCorrectionDisposition(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	p.control(t, "again", "message", "start parallel work")
	d := p.next(t, "Director", "owner message")
	d.act(
		t,
		"add",
		"commission",
		fields{
			"id":         "other",
			"objective":  "Additional tests",
			"owned":      []string{"example"},
			"blueprints": []string{"empty"},
			"integrates": []string{"render"},
		},
	)
	e := p.next(t, "Engineer", "commission")
	r.act(t, "defect", "finding", fields{"text": "Needs correction"})
	r.act(t, "route", "correct", fields{"change": "render", "finding": "defect"})
	e.run(
		t,
		fields{
			"tool": "delivery_act",
			"input": fields{
				"designId":    "list",
				"generation":  1,
				"operationId": "reply",
				"resolve":     fields{"finding": "defect", "explanation": "In my other Change it is fine"},
			},
		},
		false,
	)
	r.finish(t, "accepted", "Accept but routed a correction")
	s := p.until(t, func(s *v1.Design) bool { return len(s.Candidates[0].Checks) > 0 && s.Reviews[0].Conclusion != 0 })
	if len(s.Releases) > 0 || s.Changes[0].Engineer == s.Invocations[1].Id {
		t.Errorf(
			"other Engineer disposed Render correction. Shipper commissioned, original engineer unchanged=%v",
			s.Changes[0].Engineer == s.Invocations[1].Id,
		)
	}
}

func TestDeliveryCrossingAmendedCommand(t *testing.T) {
	p := newDeliveryProject(t)
	held := p.holdFirstCheck(t)
	daemon := p.startOrreryd(t, true)
	p.repair(t)
	p.accept(t)
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case conn := <-held:
		defer conn.Close()
	case <-guard:
		t.Fatal("check did not start")
	}
	p.until(t, func(s *v1.Design) bool { return s.Reviews[0].Conclusion != 0 })
	a := p.agreement()
	a["operationId"] = "amend"
	a["expectedGeneration"] = 1
	a["authorizeWork"] = false
	a["checks"] = []string{"echo completely-different"}
	if code, body := p.request(t, "Agree", a); code != 200 {
		t.Fatal(body)
	}
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	if code, body := p.request(
		t,
		"Control",
		fields{"designId": "list", "generation": 2, "operationId": "stop", "stop": "check/fixed/0"},
	); code != 200 {
		t.Fatal(body)
	}
	s := p.until(t, func(s *v1.Design) bool { return len(s.Candidates[0].Checks) > 0 })
	for _, o := range s.Observations {
		if o.Id != "check/fixed/0" {
			continue
		}
		if len(o.Argv) != 3 || o.Argv[2] != "./check" || o.Generation != 1 {
			t.Errorf("wrong command on interrupted check: %s", o)
		}
		return
	}
	t.Fatal("no outcome for original check")
}

func TestDeliveryCrossingContributor(t *testing.T) {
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
			"owned":      []string{"wire", "example"},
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
	d.finish(t, "done", "Commissioned")
	a, b := p.pair(t, "Engineer", "commission", "render output")
	b.act(
		t,
		"assign",
		"delegate",
		fields{"id": "doc", "title": "Example", "brief": "Check sample", "owned": []string{"example"}},
	)
	i := p.next(t, "Implementer", "assignment")
	rev := b.commit(t, "echo ok >wire")
	b.finish(t, "ready", "Ready for assembly")
	p.returned(t, b.Session)
	a.run(t, fields{"argv": []string{"git", "merge", "--ff-only", rev}}, true)
	a.commit(t, "sed -i 's/:-null/-/' list")
	a.act(t, "send", "submit", fields{"id": "combined", "changes": []string{"render", "wire"}})
	a.finish(t, "ready", "Combined")
	p.next(t, "Reviewer", "candidate")
	i.finish(t, "done", "No issues found")
	b = p.next(t, "Engineer", "assignment returned")
	b.act(t, "decision", "assess", fields{"assignment": "doc", "explanation": "No change needed"})
	b.finish(t, "ready", "Contribution unchanged")
	s := p.returned(t, b.Session)
	if s.Changes[0].Candidate != "combined" {
		t.Errorf(
			"lost unchanged combination: %s, new engineer %s, constituents %v",
			s.Changes[0],
			s.Invocations[len(s.Invocations)-1].Cause,
			s.Candidates[0].Constituents,
		)
	}
}

func TestDeliveryCrossingDirectorLoss(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.send(t, fields{"die": true})
	s := p.returned(t, d.Session)
	if s.Invocations[0].Status != "" {
		t.Errorf("unexpected status after exit %s", s.Invocations[0])
	}
}

func TestDeliveryCrossingSignalBeforeWait(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	p.control(t, "signal", "signal", fields{"event": "device", "detail": "available"})
	e.act(t, "wait", "wait", fields{"event": "device", "detail": "await device"})
	e.act(t, "handled", "note", "Device worked. Need a different decision from Director.")
	e.finish(t, "blocked", "New issue. Need agreement changes.")
	s := p.returned(t, e.Session)
	if len(s.Invocations) > 2 && s.Invocations[2].Role == "Engineer" {
		t.Errorf("restarted on consumed inline event: %s", s.Invocations[2])
	}
}

func TestDeliveryCrossingClarify(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	a["authorizeWork"] = false
	delete(a, "destinations")
	if code, body := p.request(t, "Agree", a); code != 200 {
		t.Fatal(body)
	}
	p.control(t, "tell", "message", "Explain the empty case before I authorize work")
	s := p.inspect(t, 0).Design
	if len(s.Invocations) != 1 ||
		s.Execution != v1.ExecutionIntent_EXECUTION_INTENT_PAUSED {
		t.Fatal("clarification cannot launch", s.Invocations)
	}
	d := p.next(t, "Director", "owner message")
	d.run(
		t,
		fields{
			"tool": "delivery_act",
			"input": fields{
				"designId":    "list",
				"generation":  1,
				"operationId": "attempt",
				"commission": fields{
					"id":         "render",
					"objective":  "Render",
					"blueprints": []string{"empty"},
					"owned":      []string{"list"},
				},
			},
		},
		false,
	)
	d.finish(t, "done", "The empty case prints an empty list.")
	if s := p.returned(t, d.Session); len(s.Changes) != 0 || len(s.Invocations) != 1 {
		t.Fatal("work without authority")
	}
}
