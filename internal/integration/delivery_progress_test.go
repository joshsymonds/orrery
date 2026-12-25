package integration_test

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestDeliveryJ3ExtraCommit(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	e := p.direct(t, "")
	submitted := e.commit(t, `sed -i 's/:-null/-/' list`)
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	extra := e.commit(t, `echo more >example`)
	e.finish(t, "ready", "Candidate offered")
	s := p.returned(t, e.Session)
	if len(s.Invocations) != 3 || s.Invocations[2].Role != "Reviewer" || s.Invocations[2].Base != submitted ||
		s.Invocations[1].Revision != extra {
		t.Fatal("lost later work or failed to review the exact submitted commit", s.Invocations)
	}

	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ3NoSubmission(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	e := p.direct(t, "")
	e.commit(t, `sed -i 's/:-null/-/' list`)
	e.finish(t, "ready", "Fixed the empty list")
	s := p.returned(t, e.Session)
	if len(s.Invocations) != 3 || s.Invocations[2].Role != "Director" {
		t.Fatal("no Director decision scheduled", s.Invocations)
	}

	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ3Blocked(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	e := p.direct(t, "")
	e.finish(t, "blocked", "The two Blueprints contradict each other for list 0. The Director must decide.")
	s := p.returned(t, e.Session)
	if len(s.Invocations) != 3 || s.Invocations[2].Role != "Director" {
		t.Fatal("no Director decision scheduled", s.Invocations)
	}

	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ3Revise(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.agree(t)
	d := p.next(t, "Director", "agreement")

	d.act(
		t,
		"first",
		"commission",
		fields{"id": "render", "objective": "Repair", "blueprints": []string{"empty"}, "owned": []string{"list"}},
	)
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "echo updated >list")
	e.finish(t, "blocked", "also need example")
	p.returned(t, e.Session)
	d.act(
		t,
		"second",
		"commission",
		fields{
			"id":         "render",
			"objective":  "Also add example",
			"blueprints": []string{"empty"},
			"owned":      []string{"list", "example"},
		},
	)
	next := p.next(t, "Engineer", "commission")
	next.commit(t, "grep updated list && echo added >example")

	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ7ProfileChange(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	first := p.agreement()
	delete(first, "destinations")
	if code, body := p.request(t, "Agree", first); code != 200 {
		t.Fatal(body)
	}
	d := p.next(t, "Director", "agreement")
	d.act(
		t,
		"c-render",
		"commission",
		fields{
			"id":         "render",
			"objective":  "Repair empty list",
			"blueprints": []string{"empty", "populated"},
			"owned":      []string{"list", "example"},
		},
	)
	d.act(
		t,
		"c-wire",
		"commission",
		fields{
			"id":         "wire",
			"objective":  "Add wire marker",
			"blueprints": []string{"populated"},
			"owned":      []string{"wire"},
			"target":     "Accepted",
		},
	)
	d.finish(t, "done", "Commissioned two")
	a, b := p.pair(t, "Engineer", "commission", "render")
	a.commit(t, `sed -i 's/:-null/-/' list`)
	a.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	a.finish(t, "ready", "Fixed")
	p.accept(t)
	p.until(t, func(s *v1.Design) bool {
		for _, n := range s.Notices {
			if n.Cause == "publication authority needed" {
				return true
			}
		}
		return false
	})

	b.commit(t, `echo marker >wire`)
	amend := p.agreement()
	delete(amend, "destinations")
	amend["operationId"] = "amend"
	amend["expectedGeneration"] = "1"
	profiles, ok := amend["profiles"].(map[string]string)
	if !ok {
		t.Fatal("missing profiles")
	}
	profiles["Implementer"] = "alternate"
	if code, body := p.request(t, "Agree", amend); code != 200 {
		t.Fatal(body)
	}

	b.act(t, "wire-note", "note", "wire marker committed")
	p.control(t, "grant", "grant", fields{"candidate": "fixed", "destinations": []string{p.target}})
	p.next(t, "Shipper", "accepted")

	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ2Wait(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(
		t,
		"c-transport",
		"commission",
		fields{
			"id":         "transport",
			"objective":  "transport marker",
			"blueprints": []string{"populated"},
			"owned":      []string{"wire"},
		},
	)
	d.act(
		t,
		"c-render",
		"commission",
		fields{
			"id":         "render",
			"objective":  "render and combine",
			"blueprints": []string{"empty", "populated"},
			"owned":      []string{"list", "example"},
			"integrates": []string{"transport"},
		},
	)
	d.finish(t, "done", "Commissioned two")
	a, b := p.pair(t, "Engineer", "commission", "render and combine")
	a.commit(t, `sed -i 's/:-null/-/' list`)

	a.act(
		t,
		"await",
		"wait",
		fields{"event": "transport-ready", "change": "transport", "detail": "transport work is not retained yet"},
	)
	a.finish(t, "blocked", "Waiting for transport")
	p.returned(t, a.Session)
	b.commit(t, `echo marker >wire`)
	b.finish(t, "ready", "Transport marker committed")
	s := p.returned(t, b.Session)

	if !s.Waits[0].Satisfied || len(s.Invocations) != 4 || s.Invocations[3].Subject.Id != "render" {
		t.Fatal("missing integrator", s.Waits, s.Invocations)
	}

	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ6Concern(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	obs := r.act(t, "two", "observe", fields{"text": "Static trace predicts " + "[1]"}).Id
	r.act(
		t,
		"concern",
		"finding",
		fields{
			"text":         "A second argument is silently dropped: list 1 2 prints [1]. This loses data.",
			"observations": []string{obs},
		},
	)
	r.finish(
		t,
		"accepted",
		"Meets both Blueprints, but I have a serious concern: a second argument is silently dropped.",
	)
	sh := p.next(t, "Shipper", "accepted")

	if !strings.Contains(sh.Prompt, "loses data") || !strings.Contains(sh.Prompt, "serious concern") {
		t.Fatal(sh.Prompt)
	}
	if p.inspect(t, 0).Design.Changes[0].Phase != "accepted" {
		t.Fatal("stale Change status")
	}

	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ12Historical(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	obs := d.act(t, "live", "capture", fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}})
	d.act(
		t,
		"delivered",
		"fulfill",
		fields{
			"releases":     []string{"fixed"},
			"observations": []string{obs.Observation.Id},
			"explanation":  "Installed CLI meets both examples",
		},
	)
	d.act(t, "late", "observe", fields{"text": "Owner also saw []"})
	d.finish(t, "done", "Finished")
	s := p.returned(t, d.Session)
	if s.Delivered == nil || s.Observations[len(s.Observations)-1].Id != "late" || len(s.Invocations) != 5 {
		t.Fatal(s)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ3Repository(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(
		t,
		"repo",
		"commission",
		fields{"id": "render", "objective": "Repair repo", "blueprints": []string{"empty"}, "owned": []string{"."}},
	)
	d.finish(t, "done", "Commissioned")
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "mkdir nested && echo result >nested/fixture")
	e.act(t, "submit", "submit", fields{"id": "full", "changes": []string{"render"}})
	e.finish(t, "ready", "Prepared")
	p.next(t, "Reviewer", "candidate")
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ9OwnerMessage(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	p.control(t, "clarify", "message", "What is planned for empty output?")
	d.notice(t, "clarify", "What is planned")
	d.act(t, "respond", "note", "An empty JSON array")
	d.finish(t, "done", "Answered")
	p.returned(t, d.Session)
	p.control(t, "follow", "message", "Would that work with CSV?")
	d = p.next(t, "Director", "owner message")
	if !strings.Contains(d.Prompt, "Would that work") {
		t.Fatal("owner message missing")
	}
	d.act(t, "question", "ask", fields{"event": "format", "detail": "Should we add CSV?"})
	d.finish(t, "done", "Asked owner")
	s := p.returned(t, d.Session)
	if len(s.Agreements) != 1 || len(s.Changes) != 0 || len(s.Waits) != 1 {
		t.Fatal(s)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ7Retain(t *testing.T)   { retainAccepted(t, true) }
func TestDeliveryJ7Unneeded(t *testing.T) { retainAccepted(t, false) }

func retainAccepted(t *testing.T, amended bool) {
	t.Helper()
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	first := p.agreement()
	delete(first, "destinations")
	if code, body := p.request(t, "Agree", first); code != 200 {
		t.Fatal(body)
	}
	d := p.next(t, "Director", "agreement")
	d.act(
		t,
		"c-render",
		"commission",
		fields{
			"id":         "render",
			"objective":  "Repair empty list",
			"blueprints": []string{"empty", "populated"},
			"owned":      []string{"list", "example"},
		},
	)
	d.act(
		t,
		"c-wire",
		"commission",
		fields{
			"id":         "wire",
			"objective":  "Add wire marker",
			"blueprints": []string{"populated"},
			"owned":      []string{"wire"},
			"target":     "Accepted",
		},
	)
	d.finish(t, "done", "Commissioned two")
	a, b := p.pair(t, "Engineer", "commission", "render")
	a.commit(t, `sed -i 's/:-null/-/' list`)
	a.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	a.finish(t, "ready", "Fixed")
	p.accept(t)
	p.until(t, func(s *v1.Design) bool {
		for _, n := range s.Notices {
			if n.Cause == "publication authority needed" {
				return true
			}
		}
		return false
	})

	b.act(t, "wait", "wait", fields{"event": "wire", "detail": "waiting for approval"})
	b.finish(t, "blocked", "Pending approval")
	p.returned(t, b.Session)
	generation := 1
	if amended {
		generation = 2
		amend := p.agreement()
		delete(amend, "destinations")
		amend["operationId"] = "narrow"
		amend["expectedGeneration"] = "1"
		amend["intent"] = "Keep list rendering as agreed. Drop wire."
		if code, body := p.request(t, "Agree", amend); code != 200 {
			t.Fatal(body)
		}
		d = p.next(t, "Director", "amendment")
		d.generation = 2
		d.act(
			t,
			"retain",
			"retain",
			fields{
				"subject":     fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"},
				"explanation": "Only the independent wire feature changed",
			},
		)
	}
	if code, body := p.request(
		t,
		"Control",
		fields{
			"designId":    "list",
			"generation":  generation,
			"operationId": "grant",
			"grant":       fields{"candidate": "fixed", "destinations": []string{p.target}},
		},
	); code != 200 {
		t.Fatal(body)
	}
	sh := p.next(t, "Shipper", "accepted")
	sh.generation = generation
	sh.act(t, "install", "publish", p.target)
	sh.finish(t, "released", "Installed")
	if amended {
		d.notice(t, "released")
	} else {
		d = p.next(t, "Director", "released")
	}
	o := d.act(t, "live", "capture", fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}})
	d.act(
		t,
		"done",
		"fulfill",
		fields{
			"releases":     []string{"fixed"},
			"observations": []string{o.Id},
			"explanation":  "Confirmed",
			"accounted": []fields{
				{
					"subject":     fields{"kind": "SUBJECT_KIND_CHANGE", "id": "wire"},
					"explanation": "Existing implementation already covers wire",
				},
			},
		},
	)
	d.finish(t, "done", "Delivered")
	s := p.returned(t, d.Session)
	if s.Delivered == nil || len(s.Reviews) != 1 || s.Reviews[0].Generation != 1 || len(s.Candidates) != 1 {
		t.Fatal(s)
	}
	wantExit(t, daemon.stop(t), 0)
}
