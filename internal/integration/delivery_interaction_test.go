package integration_test

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/waittest"
)

func TestDeliveryInteractionInlineBlocked(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	p.control(t, "arrived", "signal", fields{"event": "fixture", "detail": "present"})
	if e.act(t, "early", "wait", fields{"event": "fixture", "detail": "need fixture"}).Answer == nil {
		t.Fatal("missing inline answer")
	}
	e.act(t, "handled", "note", "I used the fixture. Only the device is missing.")
	e.act(t, "other", "wait", fields{"event": "device", "detail": "device missing"})
	e.finish(t, "blocked", "Await device")
	s := p.returned(t, e.Session)
	if len(s.Invocations) > 1 {
		t.Errorf("unexpected extra %s for %q; waits %v", s.Invocations[1].Role, s.Invocations[1].Cause, s.Waits)
	}
}

func TestDeliveryInteractionRetainedWait(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(
		t,
		"one",
		"commission",
		fields{"id": "render", "objective": "Repair list", "owned": []string{"list"}, "blueprints": []string{"empty"}},
	)
	d.act(
		t,
		"two",
		"commission",
		fields{
			"id":         "combo",
			"objective":  "Assemble alongside example",
			"integrates": []string{"render"},
			"owned":      []string{"example"},
			"blueprints": []string{"empty"},
		},
	)
	d.finish(t, "done", "Two changes")
	a, b := p.pair(t, "Engineer", "commission", "Assemble alongside example")
	a.act(
		t,
		"dep",
		"wait",
		fields{"event": "source", "change": "render", "detail": "await retained revision to combine"},
	)
	a.finish(t, "blocked", "Need render")
	p.returned(t, a.Session)
	rev := b.commit(t, "sed -i 's/:-null/-/' list")
	b.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	b.finish(t, "ready", "Ready for review and assembly")
	sReady := p.returned(t, b.Session)
	if len(sReady.Invocations) != 4 {
		t.Fatal("review and assembly did not both start", sReady.Invocations)
	}
	s := p.inspect(t, 0).Design
	if s.Changes[0].Revision != rev {
		t.Fatal("missing retained revision")
	}
	if !s.Waits[0].Satisfied {
		t.Errorf(
			"retained %s, phase %s, wait %v, integrating Engineer still %s",
			rev,
			s.Changes[0].Phase,
			s.Waits[0],
			s.Invocations[1].State,
		)
	}
}

func TestDeliveryInteractionReviewerAnswer(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	r.act(t, "ask", "ask", fields{"event": "quoted", "detail": "Should quoted numbers be preserved?"})
	d := p.next(t, "Director", "question")
	r.finish(t, "inconclusive", "Need Director answer about quotes")
	if waiting := p.returned(t, r.Session); len(waiting.Invocations) != 2 {
		t.Fatalf("unexpected launch while waiting for the Director: %s", waiting.Invocations[2].Cause)
	}
	d.act(t, "reply", "answer", fields{"event": "quoted", "detail": "No"})
	d.finish(t, "done", "Clarified")
	s := p.returned(t, d.Session)
	if !s.Waits[0].Satisfied || len(s.Reviews) != 2 || len(s.Invocations) != 3 || s.Invocations[2].Role != "Reviewer" {
		t.Errorf(
			"answered, reviews=%d, phase=%s; outstanding invocations=%d",
			len(s.Reviews),
			s.Changes[0].Phase,
			len(s.Invocations)-3,
		)
	}
}

func TestDeliveryInteractionJointEvidence(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	p.installedExamples(t, d, "joint")
	decision := fields{
		"releases":     []string{"fixed"},
		"observations": []string{"joint", "joint-three"},
		"explanation":  "I exercised the installed executable on both inputs. Both meet the agreement.",
	}
	d.act(t, "close", "fulfill", decision)
}

func TestDeliveryInteractionLateAccount(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.journey(t)
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	code, body := p.request(
		t,
		"Control",
		fields{
			"designId":    "list",
			"generation":  1,
			"operationId": "feedback",
			"message":     "The owner also saw [] on the phone.",
		},
	)
	if code != 200 {
		t.Errorf("owner feedback after delivery %d %s", code, body)
	}
}

func TestDeliveryInteractionReturnProvenance(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(t, "see", "observe", fields{"text": "Observed DB_PASSWORD=example-only in test data"})
	e.act(t, "note", "note", "Observed DB_PASSWORD=example-only in test data")
	s := p.inspect(t, 0).Design
	t.Logf("note=%s observation redacted=%v", s.History[len(s.History)-1].Detail, s.Observations[0].Redacted)
	if !s.Observations[0].Redacted || strings.Contains(s.Observations[0].Evidence.Text, "example-only") {
		t.Error("named value retained in Observation")
	}
}

func TestDeliveryInteractionRecommission(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	r.finish(t, "accepted", "Verified")
	p.next(t, "Shipper", "accepted")
	p.control(t, "revise", "message", "Adjust change")
	d := p.next(t, "Director", "owner message")
	d.act(
		t,
		"revision",
		"commission",
		fields{
			"id":         "render",
			"objective":  "Also add example",
			"owned":      []string{"list", "example"},
			"blueprints": []string{"empty"},
		},
	)
	p.next(t, "Engineer", "commission")
	s := p.inspect(t, 0).Design
	c := s.Changes[0]
	t.Logf(
		"Change generation=%d commissionVersion=%d assessed=%d candidate=%q conditions=%v",
		c.Generation,
		c.CommissionVersion,
		c.AssessedGeneration,
		c.Candidate,
		c.Conditions,
	)
	if c.AssessedGeneration == c.Generation && c.Candidate == "" {
		t.Error("new intent still marked assessed at current generation")
	}
}

func TestDeliveryInteractionStaleBrief(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	p.next(t, "Shipper", "accepted")
	a := p.agreement()
	a["operationId"] = "amend"
	a["expectedGeneration"] = 1
	a["intent"] = "Add quoting requirement"
	if code, body := p.request(t, "Agree", a); code != 200 {
		t.Fatal(body)
	}
	d := p.next(t, "Director", "amendment")
	s := p.until(t, func(s *v1.Design) bool { return s.Generation == 2 })
	if s.Changes[0].AssessedGeneration == s.Generation || !strings.Contains(d.Prompt, "accepted at generation 1") {
		t.Fatal(d.Prompt)
	}
}
func TestDeliveryInteractionRetiredPublication(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	r.finish(t, "accepted", "Verified")
	s := p.until(t, func(s *v1.Design) bool { return len(s.Releases) > 0 })
	queued := s.Releases[0].Execution
	t.Log("paused", s.Invocations[2].State)
	amend := p.agreement()
	amend["operationId"] = "amend"
	amend["expectedGeneration"] = 1
	amend["constraints"] = "Clarification only: list output remains JSON"
	if code, body := p.request(t, "Agree", amend); code != 200 {
		t.Fatal(body)
	}
	d := p.resumeAmendment(t)
	d.generation = 2
	d.act(
		t,
		"keep",
		"retain",
		fields{
			"subject":     fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"},
			"explanation": "Output requirement unchanged",
		},
	)
	d.finish(t, "done", "Ready to publish under same grant")
	p.returned(t, d.Session)
	if p.inspect(t, 0).Design.Releases[0].Execution == queued {
		t.Fatal("retained publication stranded on a retired Shipper")
	}
	p.next(t, "Shipper", "retry")
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	s = p.inspect(t, 0).Design
	if s.Releases[0].Execution == queued || s.Invocations[2].State != "retired" {
		t.Errorf(
			"release still points to retired Shipper after restart; retained generation %d, execution %s, invocations=%d",
			s.Candidates[0].RetainedGeneration,
			s.Execution,
			len(s.Invocations),
		)
	}
}

func TestDeliveryInteractionSpecialistRoute(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	r.act(t, "focus", "consult", "Test multiple arguments")
	x := p.next(t, "Reviewer", "specialist")
	x.act(t, "missing", "observe", fields{"text": "Static trace predicts " + "[1]"})
	x.act(t, "loss", "finding", fields{"text": "Drops second input", "observations": []string{"missing"}})
	x.finish(t, "changes_requested", "Drops second input")
	r.notice(t, "fixed", "Drops second input")
	t.Log("current Review findings", p.inspect(t, 0).Design.Reviews[0].Findings)
	r.act(t, "route", "correct", fields{"change": "render", "finding": "loss"})
	r.finish(t, "changes_requested", "Fix specialist defect")
	p.next(t, "Engineer", "correction")
}

func TestDeliveryInteractionReusedAnswer(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(t, "one", "wait", fields{"event": "device", "detail": "Need device to test A"})
	p.control(t, "first", "signal", fields{"event": "device", "detail": "Device attached first time"})
	d.notice(t, "device")
	d.act(t, "read", "acknowledge", "notice-1")
	d.act(t, "lost", "note", "Device disconnected after testing A")
	second := d.act(t, "two", "wait", fields{"event": "device", "detail": "Need device reattached for test B"})
	if second.Answer != nil {
		t.Errorf("processed signal reused for future wait %v", second.Answer)
	}
}

func TestDeliveryInteractionDirectorEvidence(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	p.installedExamples(t, d, "comparison")
	msg := "I observed [] and [3] on installed fixed."
	o := d.act(
		t,
		"seen",
		"observe",
		fields{
			"text":         msg,
			"observations": []string{"comparison", "comparison-three"},
			"blueprints":   []string{"empty", "populated"},
		},
	)
	decision := fields{
		"releases":     []string{"fixed"},
		"observations": []string{"comparison", "comparison-three", o.Id},
		"explanation":  "Installed behavior correct for both examples",
	}
	d.act(t, "closure", "fulfill", decision)
}
func TestDeliveryInteractionCaptureRecovery(t *testing.T) {
	p := newDeliveryProject(t)
	held := p.holdFirstCheck(t)
	daemon := p.startOrreryd(t, true)
	e := p.direct(t, "")
	e.send(
		t,
		fields{
			"tool": "delivery_act",
			"input": fields{
				"designId":    "list",
				"generation":  1,
				"operationId": "experiment",
				"capture":     fields{"argv": []string{"./check", "unique-case-foo"}, "blueprints": []string{"empty"}},
			},
		},
	)
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case conn := <-held:
		killOrreryd(t, daemon)
		conn.Close()
	case <-guard:
		t.Fatal("never entered")
	}
	daemon = p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	s := p.inspect(t, 0).Design
	for _, h := range s.History {
		if h.OperationId == "experiment" {
			t.Log(h)
		}
	}
	if !strings.Contains(s.String(), "unique-case-foo") {
		t.Errorf(
			"owner record lacks even the name of the invoked case after interruption; observations=%d",
			len(s.Observations),
		)
	}
}

func (p *deliveryProject) installedExamples(t *testing.T, d *deliveryPeer, id string) {
	t.Helper()
	for _, example := range []struct {
		key, expected string
		argv          []string
	}{
		{id, "[]", []string{p.target}}, {id + "-three", "[3]", []string{p.target, "3"}},
	} {
		o := d.act(
			t,
			example.key,
			"capture",
			fields{
				"release":     "fixed",
				"destination": p.target,
				"argv":        example.argv,
				"blueprints":  []string{"empty", "populated"},
			},
		)
		if strings.TrimSpace(o.Observation.Evidence.Text) != example.expected {
			t.Fatal(o)
		}
	}
}
