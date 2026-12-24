package integration_test

import (
	"strings"
	"testing"
)

func TestDeliveryLatePartialRelease(t *testing.T) {
	p := newDeliveryProject(t)
	p.extra = p.target + "-second"
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	sh := p.next(t, "Shipper", "accepted")
	first := sh.act(t, "first", "publish", p.target)
	t.Logf("first destination confirmed=%v", first.GetEffect().GetConfirmed())
	sh.finish(t, "blocked", "The second destination is a device that is offline")
	s := p.returned(t, sh.Session)
	if s.Releases[0].Released || !first.GetEffect().GetConfirmed() {
		t.Fatal(s.Releases)
	}
	p.control(t, "ask", "message", "What does the desktop install do now?")
	d := p.next(t, "Director", "owner message")
	live := d.act(t, "live", "capture", fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}})
	if strings.TrimSpace(live.Observation.Evidence.Text) != "[]" || p.inspect(t, 0).Design.Releases[0].Released {
		t.Fatal(live)
	}
	d.run(
		t,
		fields{
			"tool": "delivery_act",
			"input": fields{
				"designId":    "list",
				"generation":  1,
				"operationId": "missing",
				"capture":     fields{"release": "fixed", "destination": p.extra, "argv": []string{p.extra}},
			},
		},
		false,
	)
}

// A Director revises a commission while its Engineer and an Implementer run.
func TestDeliveryLateRecommission(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(t, "work", "delegate",
		fields{"id": "patch", "title": "Render", "brief": "Write example", "owned": []string{"example"}})
	i := p.next(t, "Implementer", "assignment")
	p.control(t, "revise", "message", "Tighten the objective wording")
	d := p.next(t, "Director", "owner message")
	d.act(t, "revision", "commission", fields{
		"id": "render", "objective": "Repair empty list output", "blueprints": []string{"empty", "populated"},
		"owned": []string{"list", "example"},
	})
	d.finish(t, "done", "Revised")
	e2 := p.next(t, "Engineer", "commission")
	if strings.Contains(e2.Prompt, "Existing work: "+p.base) {
		t.Error("base alone is not retrospective work")
	}
	e2.finish(t, "blocked", "Waiting for patch")
	p.returned(t, e2.Session)
	// The new commission has no active Assignment. Its blocker goes to the
	// Director even though an obsolete Implementer is finishing its work.
	decision := p.next(t, "Director", "Engineer blocked")
	rev := i.commit(t, "echo sample >example")
	i.finish(t, "done", "Example retained")
	s := p.returned(t, i.Session)
	if s.Assignments[0].Revision != rev || len(s.Notices) == 0 || s.Changes[0].Engineer != e2.Session {
		t.Fatal("lost late contribution", s.Assignments, s.Notices)
	}
	decision.act(t, "patch-ready", "finding", fields{"text": "The patch is now available. Recheck rendering."})
	decision.act(t, "use", "correct", fields{"change": "render", "finding": "patch-ready"})
	next := p.next(t, "Engineer", "correction")
	if !strings.Contains(next.Prompt, rev) {
		t.Fatal("lost partial work", next.Prompt)
	}
}
