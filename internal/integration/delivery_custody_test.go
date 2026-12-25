package integration_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeliveryCustodyScope(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	rev := e.commit(t, "echo '# widen' >>check; sed -i 's/:-null/-/' list")
	input := fields{"designId": "list", "operationId": "offer", "generation": 1, "submit": fields{"id": "fixed"}}
	if out := e.run(t, fields{"tool": "delivery_act", "input": input}, false); !strings.Contains(out, "Director") {
		t.Error("scope refusal lacks a remedy", out)
	}
	e.finish(t, "blocked", "Need check too")
	s := p.returned(t, e.Session)
	if s.Invocations[1].Revision != rev || s.Invocations[1].Fault == "" || s.Changes[0].Revision == rev ||
		len(s.Reviews) != 0 {
		t.Fatal("scope fault lost work or adopted without authority", s.Invocations)
	}
	if p.git(t, "rev-parse", "refs/orrery/retained/"+rev) != rev {
		t.Fatal("missing retained ref")
	}
	d := p.next(t, "Director", "Engineer blocked")
	if !strings.Contains(d.Prompt, "outside scope") {
		t.Error("Director was not told about the scope fault")
	}
	d.act(t, "widen", "commission", orderedChange("render", "."))
	next := p.next(t, "Engineer", "commission")
	if got := next.run(t, fields{"argv": []string{"git", "rev-parse", "HEAD"}}, true); strings.TrimSpace(got) != rev {
		t.Fatal(got)
	}
}

func TestDeliveryCustodyRevise(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "c1", "commission", orderedChange("render", "list"))
	e := p.next(t, "Engineer", "commission")
	rev := e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "ask", "ask", fields{"event": "scope", "detail": "Include example?"})
	d.act(t, "widen", "commission", orderedChange("render", "."))
	next := p.next(t, "Engineer", "commission")
	d.act(t, "reply", "answer", fields{"event": "scope", "detail": "Yes, add example"})
	s := p.inspect(t, 0).Design
	if s.Invocations[2].Base != rev || s.Waits[0].Recipient != next.Session || !s.Waits[0].Satisfied {
		t.Fatal(s.Invocations, s.Waits)
	}
	next.notice(t, "answer scope")
	input := fields{"designId": "list", "generation": 1, "operationId": "old", "submit": fields{"id": "old"}}
	out := e.run(t, fields{"tool": "delivery_act", "input": input}, false)
	if !strings.Contains(out, "reassigned") {
		t.Errorf("superseded Engineer needs accurate guidance: %s", out)
	}
}

func TestDeliveryCustodyStop(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	p.control(t, "halt", "stop", e.Session)
	s := p.returned(t, e.Session)
	if len(s.Invocations) != 2 || !strings.Contains(s.Invocations[1].Fault, "stopped") {
		t.Fatal(s.Invocations)
	}
	p.control(t, "again", "retry", e.Session)
	p.next(t, "Engineer", "retry")
}

func TestDeliveryCustodyRepeat(t *testing.T) {
	p := newDeliveryProject(t)
	stepReadoptWrite(
		t,
		filepath.Join(p.repo, "check"),
		fmt.Sprintf("#!%s\nif mkdir %q; then exit 1; fi\nexit 0\n", p.shell, filepath.Join(p.root, "first-run")),
	)
	p.git(t, "commit", "-qam", "First check fails")
	p.base = p.git(t, "rev-parse", "HEAD")
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.commit(t, "sed -i 's/:-null/-/' list")
	first := e.act(t, "first", "capture", fields{"argv": []string{"./check"}}).Observation
	second := e.act(t, "retry", "capture", fields{"argv": []string{"./check"}}).Observation
	if first.GetExitCode() != 1 || second.GetExitCode() != 0 || first.Id == second.Id {
		t.Fatal(first, second)
	}
	e.act(t, "submit", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Retried transient failure")
	p.accept(t)
	p.next(t, "Shipper", "accepted")
	s := p.inspect(t, 0).Design
	if checkStarts(s) != 0 || len(s.Reviews) != 1 {
		t.Fatal(s.Reviews)
	}
}

func TestDeliveryCustodyAssignment(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(
		t,
		"docs",
		"delegate",
		fields{"id": "doc", "title": "Example", "brief": "Add an example", "owned": []string{"example"}},
	)
	i := p.next(t, "Implementer", "assignment")
	rev := i.commit(t, "echo hello >example; echo '# extra' >>check")
	i.finish(t, "done", "Example and related check")
	s := p.returned(t, i.Session)
	if s.Assignments[0].Revision != rev || s.Invocations[2].Fault == "" || s.Invocations[2].Status != "done" ||
		s.Changes[0].Revision == rev {
		t.Fatal(s.Assignments, s.Invocations)
	}
}

func TestDeliveryCustodyPausedDecision(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	d.act(t, "observed", "capture", fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}})
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	d.act(
		t,
		"close",
		"fulfill",
		fields{
			"releases":     []string{"fixed"},
			"observations": []string{"observed"},
			"explanation":  "Installed command returned the agreed empty array.",
		},
	)
	if p.inspect(t, 0).Design.Delivered == nil {
		t.Fatal("missing fulfillment")
	}
}
