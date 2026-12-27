package integration_test

import (
	"strings"
	"testing"
)

func TestDeliveryIdleDirector(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "work", "commission", orderedChange("render", "list"))
	e := p.next(t, "Engineer", "commission")
	// An acceptance watch cannot itself produce the Candidate it awaits.
	d.act(t, "accepted", "wait", fields{
		"event": "accepted", "change": "render", "requireAcceptance": true, "detail": "Await acceptance",
	})
	e.finish(t, "blocked", "Need a decision on the empty case")
	d.notice(t, e.Session)
	d.act(t, "advice", "guide", fields{"change": "render", "detail": "Print an empty array"})
	d.send(t, fields{"prose": "The Engineer will continue."})

	// Guidance to an ended Engineer starts no work. The Director saw
	// the blocker and returned last, despite being commissioned first.
	s := p.returned(t, d.Session)
	if len(s.Invocations) != 2 || len(s.Notices) != 2 || s.Delivered != nil || s.Waits[0].Satisfied {
		t.Fatal("expected one owner notice and no retry", s.Notices, s.Invocations)
	}
	n := s.Notices[1]
	if n.Recipient != "owner" || n.Source != d.Session || !strings.Contains(n.Cause, "Director") {
		t.Fatal("missing Director handoff to owner", n)
	}
	p.control(t, "read", "acknowledge", n.Id)
	p.control(t, "clarify", "message", "Wait for the new fixture")
	next := p.next(t, "Director", "owner message")
	next.act(t, "fixture", "wait", fields{"event": "fixture", "detail": "Owner is preparing the fixture"})
	next.finish(t, "done", "Waiting for fixture")
	s = p.returned(t, next.Session)
	if len(s.Invocations) != 3 || len(s.Notices) != 2 || !s.Notices[1].Acknowledged {
		t.Fatal("repeated escalation or woke a wait", s.Notices, s.Invocations)
	}
}
