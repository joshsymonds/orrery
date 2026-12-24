package integration_test

import (
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func withdrawDestinations(t *testing.T, p *deliveryProject) *deliveryPeer {
	t.Helper()
	a := p.agreement()
	delete(a, "destinations")
	a["operationId"] = "amend"
	a["expectedGeneration"] = 1
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "amendment")
	d.generation = 2
	return d
}

func TestDeliveryAgreementRemovedGrant(t *testing.T) {
	p, d := routingSetup(t)
	commission := orderedChange("render", "list")
	d.act(t, "commission", "commission", commission)
	d.send(t, fields{"prose": "Acceptance only"})
	p.returned(t, d.Session)
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Fixed")
	p.accept(t)
	p.until(t, func(s *v1.Design) bool { return s.Changes[0].Phase == "accepted" })
	d = p.next(t, "Director", "accepted")
	d.finish(t, "done", "Awaiting owner revision")
	p.returned(t, d.Session)
	d = withdrawDestinations(t, p)
	d.act(
		t,
		"keep",
		"retain",
		fields{
			"subject":     fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"},
			"explanation": "Only authority changed",
		},
	)
	commission["target"] = "Released"
	d.act(t, "retarget", "commission", commission)
	s := p.inspect(t, 0).Design
	if len(s.Releases) != 0 {
		sh := p.next(t, "Shipper", "accepted")
		t.Errorf(
			"active destinations=%v, Release=%v, prompt claims revoked permission=%v",
			s.Agreements[1].Destinations,
			s.Releases[0],
			strings.Contains(sh.Prompt, "Publication authorized: "+p.target),
		)
	}
}

func TestDeliveryAgreementRetainAwaitingWorker(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "c", "commission", orderedChange("render", "list"))
	d.send(t, fields{"prose": "Waiting"})
	p.returned(t, d.Session)
	e := p.next(t, "Engineer", "commission")
	e.act(
		t,
		"assignment",
		"delegate",
		fields{"id": "patch", "title": "List", "brief": "Repair empty list", "owned": []string{"list"}},
	)
	i := p.next(t, "Implementer", "assignment")
	e.finish(t, "blocked", "Waiting for patch")
	p.returned(t, e.Session)
	d = withdrawDestinations(t, p)
	d.act(
		t,
		"keep",
		"retain",
		fields{
			"subject":     fields{"kind": "SUBJECT_KIND_CHANGE", "id": "render"},
			"explanation": "Unaffected, still awaiting patch",
		},
	)
	s := p.inspect(t, 0).Design
	if s.Changes[0].Engineer != e.Session {
		p.next(t, "Engineer", "retained")
		t.Errorf(
			"worker still %s, extra Engineer launched for %s before worker %s returned",
			s.Invocations[2].State,
			s.Invocations[4].Cause,
			i.Session,
		)
	}
}

func TestDeliveryAgreementSingleSubmission(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "c", "commission", orderedChange("render", "list"))
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "submit", "submit", fields{"id": "fixed"})
}

func TestDeliveryAgreementNewGrant(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	delete(a, "destinations")
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "agreement")
	commission := orderedChange("render", "list")
	commission["target"] = "Released"
	d.act(t, "c", "commission", commission)
	d.send(t, fields{"prose": "Waiting"})
	p.returned(t, d.Session)
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Fixed")
	p.accept(t)
	p.until(t, func(s *v1.Design) bool { return s.Changes[0].Phase == "accepted" })
	a = p.agreement()
	a["operationId"] = "amend"
	a["expectedGeneration"] = 1
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	d = p.next(t, "Director", "amendment")
	d.generation = 2
	d.act(
		t,
		"keep",
		"retain",
		fields{
			"subject":     fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"},
			"explanation": "Only publication authority changed. Publish at granted destination.",
		},
	)
	s := p.inspect(t, 0).Design
	if len(s.Releases) == 0 {
		t.Errorf(
			"Current destinations %v, retained generation %d, no release, notices=%v",
			s.Agreements[1].Destinations,
			s.Candidates[0].RetainedGeneration,
			s.Notices,
		)
	}
}

func TestDeliveryAgreementRedaction(t *testing.T) {
	p, d := routingSetup(t)
	c := orderedChange("render", "list")
	c["objective"] = "Repair list after DB_PASSWORD=example-only was printed"
	d.act(t, "c", "commission", c)
	e := p.next(t, "Engineer", "commission")
	if strings.Contains(e.Prompt, "example-only") {
		t.Error("unmasked objective in brief")
	}
	e.act(
		t,
		"del",
		"delegate",
		fields{
			"id":    "patch",
			"title": "test",
			"brief": "Confirm no DB_PASSWORD=example-only in output",
			"owned": []string{"list"},
		},
	)
	i := p.next(t, "Implementer", "assignment")
	if strings.Contains(i.Prompt, "example-only") {
		t.Error("unmasked brief in prompt")
	}
	s := p.inspect(t, 0).Design
	if strings.Contains(s.String(), "example-only") {
		t.Error("retained unmasked input")
	}
}

func TestDeliveryAgreementExistingFinding(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	r.act(t, "suspect", "finding", fields{"text": "list may drop the second argument"})
	r.act(t, "query", "ask", fields{"event": "multi", "detail": "Are two positional arguments supported?"})
	r.finish(t, "inconclusive", "Await decision")
	p.returned(t, r.Session)
	d := p.next(t, "Director", "question")
	d.act(t, "yes", "answer", fields{"event": "multi", "detail": "Preserve both entries"})
	r = p.next(t, "Reviewer", "multi")
	r.example(t, "both", []string{"./list", "1", "2"}, 0, "[1]")
	r.act(t, "send", "correct", fields{"change": "render", "finding": "suspect"})
}

func TestDeliveryAgreementWaitAfterAmendment(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(
		t,
		"assignment",
		"delegate",
		fields{"id": "patch", "title": "List", "brief": "Repair empty list", "owned": []string{"list"}},
	)
	i := p.next(t, "Implementer", "assignment")
	e.act(
		t,
		"device",
		"wait",
		fields{"event": "phone", "detail": "Also exercise the CLI on the device when it connects"},
	)
	e.finish(t, "blocked", "Waiting for patch and device")
	p.returned(t, e.Session)
	d := withdrawDestinations(t, p)
	i.commit(t, "sed -i 's/:-null/-/' list")
	i.finish(t, "done", "Ready to integrate")
	p.returned(t, i.Session)
	d.act(
		t,
		"keep",
		"retain",
		fields{
			"subject":     fields{"kind": "SUBJECT_KIND_CHANGE", "id": "render"},
			"explanation": "Unaffected, still needs patch and device",
		},
	)
	d.send(t, fields{"prose": "Waiting for render"})
	p.returned(t, d.Session)
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	s := p.inspect(t, 0).Design
	if s.Changes[0].Engineer == e.Session {
		t.Errorf("still no recipient after restart, outcome=%v phase=%s", s.Assignments[0].Outcome, s.Changes[0].Phase)
	}
}

func TestDeliveryAgreementAdoptBase(t *testing.T) {
	p := newDeliveryProject(t)
	stepReadoptWrite(t, filepath.Join(p.repo, "list"), "#!"+p.shell+"\necho \"[$1]\"\n")
	p.git(t, "commit", "-qam", "Supplied repair")
	revision := p.git(t, "rev-parse", "HEAD")
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, revision)
	if strings.Contains(e.Prompt, "Base: "+revision) && strings.Contains(e.Prompt, "Existing work: "+revision) &&
		!strings.Contains(e.Prompt, p.base) {
		t.Error("brief gives supplied revision as both Base and Existing work; agreed base absent")
	}
	req := fields{
		"generation":  1,
		"operationId": "comparison",
		"designId":    "list",
		"capture":     fields{"revision": revision, "argv": []string{"./list"}},
	}
	e.run(t, fields{"tool": "delivery_act", "input": req}, false)
	e.act(t, "actual", "capture", fields{"revision": p.base, "argv": []string{"./list"}})
}

func TestDeliveryAgreementOmittedReview(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	a["intent"] = "Acceptance only. Any implementation that preserves populated output and prints [] on empty suffices."
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "agreement")
	d.act(t, "one", "commission", orderedChange("render", "list"))
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Fixed")
	p.accept(t)
	p.until(t, func(s *v1.Design) bool { return s.Changes[0].Phase == "accepted" })
	d.act(t, "other", "commission", orderedChange("alternate", "list"))
	e = p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list; echo '# alternate' >>list")
	e.act(t, "submit2", "submit", fields{"id": "alternative", "changes": []string{"alternate"}})
	e.finish(t, "ready", "Alternate implementation")
	r := p.next(t, "Reviewer", "candidate")
	p.until(t, func(s *v1.Design) bool { return len(s.Candidates[1].Checks) > 0 })
	t.Log("alternate reviewer", r.Session)
	d.act(
		t,
		"fulfill",
		"fulfill",
		fields{
			"explanation":  "The first accepted implementation meets the agreement",
			"observations": []string{"challenge"},
			"accounted": []fields{
				{
					"subject":     fields{"kind": "SUBJECT_KIND_CHANGE", "id": "alternate"},
					"explanation": "Alternate implementation is unnecessary",
				},
			},
		},
	)
}

func TestDeliveryAgreementProse(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	const intent = "Usage view shows token: counts per model"
	const example = `GET /usage returns {"input_token": 3, "next_page_token": null}`
	const objective = "Reject a request when token: is missing"
	a["intent"] = intent
	a["blueprints"] = []map[string]string{{"id": "empty", "expected": example}}
	if code, body := p.request(t, "Agree", a); code != 200 {
		t.Fatal(body)
	}
	d := p.next(t, "Director", "agreement")
	if !strings.Contains(d.Prompt, intent) {
		t.Error("Director lost owner wording")
	}
	c := orderedChange("render", "list")
	c["objective"] = objective
	d.act(t, "c", "commission", c)
	e := p.next(t, "Engineer", "commission")
	for _, want := range []string{strings.ReplaceAll(example, `"`, `\"`), objective} {
		if !strings.Contains(e.Prompt, want) {
			t.Errorf("Engineer lost %q", want)
		}
	}
	e.finish(t, "blocked", objective)
	s := p.returned(t, e.Session)
	if got := s.Agreements[0].Blueprints[0].Expected; got != example {
		t.Errorf("changed Blueprint to %q", got)
	}
	for _, i := range s.Invocations {
		if i.Id == e.Session && i.Summary != objective {
			t.Errorf("changed return to %q", i.Summary)
		}
	}
}
