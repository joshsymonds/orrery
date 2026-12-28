package integration_test

import (
	"strings"
	"testing"
)

func TestDeliveryIncrementalAssembly(t *testing.T) {
	p, d := routingSetup(t)
	m := orderedChange("render", "list")
	m["integrates"] = []string{"wire", "labels"}
	d.act(t, "start", "commission", m)
	a := p.next(t, "Engineer", "commission")
	d.act(t, "transport", "commission", orderedChange("wire", "wire"))
	wire := p.next(t, "Engineer", "commission")
	d.act(t, "labels", "commission", orderedChange("labels", "labels"))
	labels := p.next(t, "Engineer", "commission")
	a.act(t, "need-labels", "wait", fields{"change": "labels", "event": "labels-ready", "detail": "need labels"})

	offer := func(e *deliveryPeer, value string) string {
		t.Helper()
		rev := e.commit(t, "echo "+value+" >wire")
		e.finish(t, "ready", "Wire format "+value)
		s := p.returned(t, e.Session)
		var count int
		for _, n := range s.Notices {
			if n.Recipient == a.Session && n.Source == e.Session {
				count++
			}
		}
		if count != 1 || s.Waits[0].Satisfied || s.Changes[0].Engineer != a.Session {
			t.Fatal("expected one live handoff with labels still pending", s.Notices, s.Waits)
		}
		a.notice(t, e.Session, "change wire", rev, "Wire format "+value)
		return rev
	}

	first := offer(wire, "null")
	a.run(t, fields{"argv": []string{"test", "!", "-f", "wire"}}, true)
	routingMerge(t, a, first)
	a.act(t, "format", "finding", fields{"text": "Wire null conflicts with the empty list format"})
	a.act(t, "route", "ask", fields{"event": "empty", "detail": "Route Finding format to wire?"})
	d.notice(t, a.Session, "Route Finding format to wire?")
	d.act(t, "route-wire", "correct", fields{"change": "wire", "finding": "format"})
	fix := p.next(t, "Engineer", "correction")
	if !strings.Contains(fix.Prompt, "Wire null conflicts") {
		t.Fatal("missing interaction", fix.Prompt)
	}
	d.act(t, "routed", "answer", fields{"event": "empty", "detail": "Wire will supply an array"})
	a.notice(t, "empty", "Wire will supply an array")
	a.commit(t, "sed -i 's/:-null/-/' list")
	second := offer(fix, "[]")
	routingMerge(t, a, second)

	last := labels.commit(t, "echo label >labels")
	labels.finish(t, "ready", "Label supplied")
	s := p.returned(t, labels.Session)
	if len(s.Invocations) != 4 || len(s.Notices) != 7 || !s.Waits[0].Satisfied {
		t.Fatal("duplicate notice or start", s.Invocations, s.Notices)
	}
	a.notice(t, "labels-ready", last)
	routingMerge(t, a, last)
	a.act(t, "submit", "submit", fields{"id": "combined", "changes": []string{"render", "wire", "labels"}})
	s = p.inspect(t, 0).Design
	if got := s.Candidates[0].Constituents; got["wire"] != second || got["labels"] != last {
		t.Fatal("wrong assembly", got)
	}
}
