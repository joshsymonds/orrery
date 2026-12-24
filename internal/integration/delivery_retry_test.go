package integration_test

import (
	"strings"
	"testing"
)

// A retried Implementer starts in a checkout of the work its predecessor retained. Its brief must name that commit as
// the base, so that it neither repeats the work nor compares against the wrong start.
func TestDeliveryJ4RetryBase(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	e := p.direct(t, "")
	e.act(t, "work", "delegate", fields{
		"id": "patch", "title": "Example", "brief": "Write the example", "owned": []string{"example"},
	})
	head := fields{"argv": []string{"git", "rev-parse", "HEAD"}}
	first := p.next(t, "Implementer", "assignment")
	if got := first.run(t, head, true); got != p.base || !strings.Contains(first.Prompt, "Base: "+p.base) {
		t.Fatalf("first checkout at %s, agreed base %s: %s", got, p.base, first.Prompt)
	}
	retained := first.commit(t, "echo partial >example")
	first.finish(t, "blocked", "Example is partial")
	e.notice(t, "patch")

	p.control(t, "again", "retry", first.Session)
	next := p.next(t, "Implementer", "retry")
	if got := next.run(t, head, true); got != retained {
		t.Fatalf("retry checked out %s, retained %s", got, retained)
	}
	if !strings.Contains(next.Prompt, "Base: "+retained) || strings.Contains(next.Prompt, "Base: "+p.base) {
		t.Errorf("retry checked out %s but its brief names another base: %s", retained, next.Prompt)
	}
	if !strings.Contains(next.Prompt, "Example is partial") {
		t.Errorf("retry lacks the previous account: %s", next.Prompt)
	}
	next.finish(t, "done", "Retained example is sufficient")
	s := p.returned(t, next.Session)
	if len(s.Assignments) != 1 || s.Assignments[0].Revision != retained {
		t.Fatalf("retained work changed: %v", s.Assignments)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryDelegateInterface(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	rev := e.commit(t, "echo '# interface' >>list")
	e.run(t, fields{"argv": []string{"sh", "-c", "echo scratch >>list"}}, true)
	e.act(t, "work", "delegate", fields{
		"id": "patch", "title": "Example", "brief": "Use the new interface", "owned": []string{"example"},
	})
	i := p.next(t, "Implementer", "assignment")
	got := i.run(t, fields{"argv": []string{"git", "rev-parse", "HEAD"}}, true)
	if got != rev || !strings.Contains(i.Prompt, rev) {
		t.Error("delegation lost the committed interface", got, rev)
	}
}

func TestDeliveryReadyGuidance(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.finish(t, "ready", "Fixed")
	d := p.next(t, "Director", "ready without Candidate")
	if !strings.Contains(d.Prompt, "recommission") {
		t.Error("missing remedy for unsubmitted work")
	}
}
