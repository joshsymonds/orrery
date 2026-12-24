package integration_test

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestDeliveryHandoffNewBlocker(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"received", "acknowledged"} {
		t.Run(mode, func(t *testing.T) {
			p := newDeliveryProject(t)
			daemon := p.startOrreryd(t, true)
			defer func() { wantExit(t, daemon.stop(t), 0) }()
			e := p.direct(t, "")
			e.act(t, "device", "wait", fields{"event": "device-ready", "detail": "need phone"})
			p.control(t, "phone", "signal", fields{"event": "device-ready", "detail": "phone on desk"})
			e.notice(t, "device-ready")
			if mode == "acknowledged" {
				e.act(t, "ack", "acknowledge", p.inspect(t, 0).Design.Notices[0].Id)
			}
			e.finish(t, "blocked", "The Blueprints contradict each other for list 0.")
			s := p.returned(t, e.Session)
			if len(s.Invocations) != 3 || s.Invocations[2].Role != "Director" {
				t.Fatal("new blocker lost", s.Invocations)
			}
			d := p.next(t, "Director", "Engineer blocked")
			if !strings.Contains(d.Prompt, "contradict") {
				t.Fatal("blocker missing from brief")
			}
		})
	}
}

func TestDeliveryHandoffScratch(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"example", "scratch.log"} {
		t.Run(name, func(t *testing.T) {
			p := newDeliveryProject(t)
			daemon := p.startOrreryd(t, true)
			defer func() { wantExit(t, daemon.stop(t), 0) }()
			e := p.direct(t, "")
			rev := e.commit(t, `sed -i 's/:-null/-/' list`)
			e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
			e.run(t, fields{"argv": []string{"sh", "-ec", "echo log >" + name}}, true)
			e.finish(t, "ready", "Submitted fixed")
			s := p.returned(t, e.Session)
			if s.Invocations[1].Fault == "" || len(s.Reviews) != 1 || s.Candidates[0].Revision != rev {
				t.Fatal("need both checkout fault and Review of verified Candidate", s.Invocations[1], s.Reviews)
			}
			r := p.next(t, "Reviewer", "candidate")
			r.run(t, fields{"argv": []string{"test", "!", "-e", name}}, true)
		})
	}
}

func TestDeliveryHandoffAccountWait(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(t, "device", "wait", fields{"event": "device-ready", "detail": "would like phone"})
	e.commit(t, `sed -i 's/:-null/-/' list`)
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Did not need the phone")
	p.accept(t)
	d := p.ship(t)
	d.act(t, "installed", "capture", fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}})
	d.act(
		t,
		"delivered",
		"fulfill",
		fields{
			"releases":     []string{"fixed"},
			"observations": []string{"installed"},
			"explanation":  "CLI meets examples",
			"accounted": []fields{
				{
					"subject":     fields{"kind": "SUBJECT_KIND_WAIT", "id": "device-ready"},
					"explanation": "Engineer no longer needs phone",
				},
			},
		},
	)
}

func TestDeliveryHandoffAmendDuringReview(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	p.until(t, func(s *v1.Design) bool { return len(s.Candidates[0].Checks) == 1 })
	a := p.agreement()
	a["operationId"] = "amend"
	a["expectedGeneration"] = 1
	a["constraints"] = "Keep README unchanged"
	if code, body := p.request(t, "Agree", a); code != 200 {
		t.Fatal(body)
	}
	d := p.next(t, "Director", "amendment")
	d.finish(t, "done", "Pending earlier Review")
	p.returned(t, d.Session)
	r.act(t, "late", "finding", fields{"text": "Negative numbers preserved"})
	r.finish(t, "accepted", "Applies to generation one")
	s := p.returned(t, r.Session)
	if len(s.Invocations) != 5 || len(s.Releases) != 0 || len(s.Findings) == 0 ||
		s.Findings[len(s.Findings)-1].Generation != 1 {
		t.Fatal("historical Review not presented", s.Invocations)
	}
	p.next(t, "Director", "prior Review")
}

func TestDeliveryHandoffOwnerMessage(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.finish(t, "done", "Await details")
	p.returned(t, d.Session)
	text := strings.Repeat("Use the new examples. ", 30) + "Keep populated output unchanged."
	p.control(t, "clarify", "message", text)
	if !strings.Contains(p.next(t, "Director", "owner message").Prompt, text) {
		t.Fatal("ordinary owner message clipped")
	}
}
