package integration_test

import (
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

func (p *deliveryProject) independentWork(t *testing.T) (*deliveryPeer, *deliveryPeer) {
	t.Helper()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(t, "c-render", "commission", fields{
		"id": "render", "objective": "Repair empty list", "blueprints": []string{"empty"},
		"owned": []string{"list", "example"},
	})
	other := fields{
		"id": "wire", "objective": "Add wire marker", "blueprints": []string{"populated"}, "owned": []string{"wire"},
	}
	d.act(t, "c-wire", "commission", other)
	d.finish(t, "done", "Commissioned two")
	return p.pair(t, "Engineer", "commission", "render")
}
func TestDeliveryObligationAmendmentScope(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
	stepReadoptWrite(t, filepath.Join(p.repo, "list"), "#!"+p.shell+"\necho \"[${1-}]\"\n")
	p.git(t, "commit", "-qam", "Start with passing list behavior")
	p.base = p.git(t, "rev-parse", "HEAD")
	_, wire := p.independentWork(t)
	rev := wire.commit(t, `echo marker >wire`)
	amend := p.agreement()
	amend["operationId"] = "amend"
	amend["expectedGeneration"] = "1"
	amend["blueprints"] = []map[string]string{
		{"id": "empty", "expected": "list prints [] with no trailing space"},
		{"id": "populated", "expected": "list 3 prints [3]"},
	}
	if code, body := p.request(t, "Agree", amend); code != 200 {
		t.Fatal(body)
	}

	d := p.next(t, "Director", "amend")
	d.generation = 2
	d.act(
		t,
		"keep",
		"retain",
		fields{
			"subject":     fields{"kind": "SUBJECT_KIND_CHANGE", "id": "wire"},
			"explanation": "Only empty list changed",
		},
	)
	wire.notice(t, "generation 2")
	wire.generation = 2
	wire.act(t, "wire-submit", "submit", fields{"id": "wired", "changes": []string{"wire"}})
	wire.finish(t, "ready", "Wire marker retained")
	p.next(t, "Reviewer", "candidate")
	state := p.returned(t, wire.Session)
	if state.Candidates[0].Revision != rev || state.Changes[1].Engineer != wire.Session {
		t.Fatal("lost existing work", rev, state.Candidates, state.Changes, state.Invocations)
	}

	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryObligationEngineerDeath(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
	e := p.direct(t, "")
	e.commit(t, `sed -i 's/:-null/-/' list`)
	e.send(t, fields{"die": true})
	s := p.returned(t, e.Session)
	if len(s.Invocations) != 1 || !directorNotified(s) || s.Changes[0].Phase == "engineering" {
		t.Fatal("unaddressed failure", s.Invocations)
	}

	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryObligationFulfillWithRunningOmitted(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
	render, wire := p.independentWork(t)
	render.commit(t, `sed -i 's/:-null/-/' list`)
	render.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	render.finish(t, "ready", "Fixed")
	p.accept(t)
	d := p.ship(t)
	obs := d.act(t, "live", "capture", fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}})
	decision := fields{
		"releases": []string{"fixed"}, "observations": []string{obs.Observation.Id},
		"explanation": "Installed CLI meets the agreement; wire is no longer needed",
		"accounted": []fields{{
			"subject": fields{"kind": "SUBJECT_KIND_CHANGE", "id": "wire"}, "explanation": "dropped: not needed",
		}},
	}
	d.act(t, "delivered", "fulfill", decision)
	d.finish(t, "done", "Delivered")
	p.returned(t, d.Session)
	// The Director's turn can finish before recovery records the omitted
	// Engineer's stop. Wait for that specific invocation as well.
	s := p.returned(t, wire.Session)
	if s.Delivered == nil || len(s.Invocations) != 4 || s.Invocations[1].Id != wire.Session ||
		s.Invocations[1].State != "ended" ||
		s.Invocations[1].Fault == "" {
		t.Fatal("omitted work should stop at closure", s.Invocations)
	}

	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryObligationSignalWhileQueued(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
	e := p.direct(t, "")
	e.act(t, "work", "delegate", fields{
		"id": "patch", "title": "Render", "brief": "Write example", "owned": []string{"example"}, "base": p.base,
	})
	i := p.next(t, "Implementer", "assignment")
	e.act(t, "device", "wait", fields{"event": "device-ready", "detail": "need the phone"})
	e.finish(t, "blocked", "Await phone and patch")
	p.returned(t, e.Session)
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	i.commit(t, "echo sample >example")
	i.finish(t, "done", "Example retained")
	p.returned(t, i.Session)
	p.control(t, "phone", "signal", fields{"event": "device-ready", "detail": "phone is on the desk"})
	p.control(t, "resume", "execution", "EXECUTION_INTENT_ACTIVE")
	next := p.next(t, "Engineer", "assignment returned")
	if !strings.Contains(next.Prompt, "phone is on the desk") {
		t.Fatal(next.Prompt)
	}

	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryObligationAcceptedOnlyDesign(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(t, "commission", "commission", fields{
		"id": "render", "objective": "Fix list", "blueprints": []string{"empty", "populated"},
		"target": "Accepted", "owned": []string{"list"},
	})
	d.act(
		t,
		"await",
		"wait",
		fields{
			"change":            "render",
			"event":             "render-accepted",
			"detail":            "judge once accepted",
			"requireAcceptance": true,
		},
	)
	d.finish(t, "done", "Acceptance only")
	e := p.next(t, "Engineer", "commission")
	e.commit(t, `sed -i 's/:-null/-/' list`)
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "For acceptance")
	if before := p.returned(t, e.Session); before.Waits[0].Satisfied || len(before.Invocations) != 2 {
		t.Fatal("Director woke before independent acceptance", before.Waits)
	}
	p.accept(t)
	s := p.until(t, func(s *v1.Design) bool {
		return len(s.Reviews) > 0 && s.Reviews[0].Conclusion != 0
	})

	if len(s.Invocations) != 2 || !directorNotified(s) || !s.Waits[0].Satisfied || len(s.Releases) > 0 {
		t.Fatal("missing acceptance notice", s.Invocations)
	}
	d = p.next(t, "Director", "render-accepted")
	d.act(
		t,
		"complete",
		"fulfill",
		fields{
			"observations": []string{"challenge"},
			"explanation":  "This commission ended at acceptance. Verified the requested behavior.",
		},
	)

	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryObligationLateOwnerReport(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
	p.repair(t)
	p.accept(t)
	before := p.fulfill(t, p.ship(t))
	p.control(
		t,
		"device-report",
		"observe",
		fields{"text": "The phone displays []", "subject": fields{"kind": "SUBJECT_KIND_RELEASE", "id": "fixed"}},
	)
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startVadad(t, true)
	s := p.inspect(t, 0).Design
	o := s.Observations[len(s.Observations)-1]
	if o.Id != "device-report" || o.Actor != "owner" || s.Delivered == nil ||
		len(s.Invocations) != len(before.Invocations) {
		t.Fatal("report lost or work restarted", o)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryReceiptJudgment(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startVadad(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	decision := fields{
		"releases":    []string{"fixed"},
		"explanation": "Independent examples covered the agreed CLI. The receipt confirms installation of that exact executable.",
	}
	out := d.run(
		t,
		fields{
			"tool": "delivery_act",
			"input": fields{
				"generation":  1,
				"designId":    "list",
				"operationId": "missing-release",
				"fulfill":     fields{"explanation": decision["explanation"]},
			},
		},
		false,
	)
	if !strings.Contains(out, "fixed") {
		t.Error("missing confirmed Release remedy", out)
	}
	decision["observations"] = []string{"unknown"}
	d.run(
		t,
		fields{
			"tool": "delivery_act",
			"input": fields{
				"generation":  1,
				"designId":    "list",
				"operationId": "unknown-reference",
				"fulfill":     decision,
			},
		},
		false,
	)
	delete(decision, "observations")
	d.act(t, "finish", "fulfill", decision)
	got := p.inspect(t, 0).Design.Delivered
	if got == nil || len(got.Observations) != 0 {
		t.Fatal("expected the recorded judgment without a fabricated observation", got)
	}
}
