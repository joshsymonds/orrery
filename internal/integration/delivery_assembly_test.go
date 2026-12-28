package integration_test

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestDeliveryJ6CorrectionBeforeExit(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	r.act(t, "gap", "finding", fields{"text": "Omitted input case"})
	r.act(t, "route", "correct", fields{"change": "render", "finding": "gap"})
	r.send(t, fields{"die": true})
	s := p.returned(t, r.Session)

	if s.Changes[0].Engineer == s.Invocations[0].Id || len(s.Releases) > 0 {
		t.Fatal("correction lost with reviewer")
	}
	e := p.next(t, "Engineer", "correction")
	if !strings.Contains(e.Prompt, "gap") {
		t.Fatal(e.Prompt)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ2ContributorCorrection(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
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
			"owned":      []string{"wire"},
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
	rev := b.commit(t, "echo bad >wire")
	b.finish(t, "ready", "Wire available")
	p.returned(t, b.Session)
	a.notice(t, b.Session, rev)
	a.run(t, fields{"argv": []string{"git", "merge", "--ff-only", rev}}, true)
	a.commit(t, "sed -i 's/:-null/-/' list")
	a.act(t, "send", "submit", fields{"id": "combined", "changes": []string{"render", "wire"}})
	a.finish(t, "ready", "Combined")
	r := p.next(t, "Reviewer", "candidate")
	r.act(t, "bad", "finding", fields{"text": "wire says bad"})
	r.act(t, "fix", "correct", fields{"change": "wire", "finding": "bad"})
	r.finish(t, "changes_requested", "Fix wire")
	e := p.next(t, "Engineer", "correction")
	corrected := e.commit(t, "echo good >wire")
	e.act(t, "resolve", "resolve", fields{"finding": "bad", "explanation": "corrected wire"})

	e.finish(t, "ready", "Fixed wire for reassembly")
	s := p.returned(t, e.Session)
	if s.Changes[1].Engineer == a.Session {
		t.Fatal("assembler never notified")
	}
	next := p.next(t, "Engineer", "reassemble")
	next.run(t, fields{"argv": []string{"git", "merge", "--ff-only", corrected}}, true)
	next.act(t, "again", "submit", fields{"id": "repaired", "changes": []string{"wire", "render"}})
	next.finish(t, "ready", "Reassembled")
	reviewer := p.next(t, "Reviewer", "candidate")
	reviewer.act(t, "wire-ok", "observe", fields{"text": "Static trace predicts " + "good"})
	reviewer.finish(t, "accepted", "Both parts checked")
	p.next(t, "Shipper", "accepted")
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ6AssemblyResponsibility(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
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
			"owned":      []string{"wire"},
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
	rev := b.commit(t, "echo good >wire")
	b.finish(t, "ready", "Wire available")
	p.returned(t, b.Session)
	a.notice(t, b.Session, rev)
	a.run(t, fields{"argv": []string{"git", "merge", "--ff-only", rev}}, true)
	a.commit(t, "echo '# test' >>list")
	a.act(t, "send", "submit", fields{"id": "combined", "changes": []string{"wire", "render"}})
	a.finish(t, "ready", "Combined, list still prints null")
	p.next(t, "Reviewer", "candidate").finish(t, "changes_requested", "Empty list still prints null")
	s := p.until(t, func(s *v1.Design) bool { return len(s.Notices) > 2 })
	n := s.Notices[2]
	if n.Cause != "correction" || s.Changes[1].Engineer != n.Recipient || s.Changes[0].Engineer != b.Session {
		t.Fatal("correction followed input order", s.Notices)
	}
	wantExit(t, daemon.stop(t), 0)
}
