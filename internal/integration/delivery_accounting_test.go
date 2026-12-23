package integration_test

import (
	"strings"
	"testing"
)

func TestDeliveryJ1ComparativeEvidence(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	o := d.act(t, "live", "capture", fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}})
	d.act(t, "owner", "observe", fields{"text": "Owner confirms [] on device", "blueprints": []string{"empty"}})

	d.act(
		t,
		"full",
		"fulfill",
		fields{
			"releases":     []string{"fixed"},
			"observations": []string{o.Id, "owner", "before", "challenge"},
			"explanation":  "Compared against before and control, exercised target with owner",
		},
	)
	d.finish(t, "done", "Delivered")
	if len(p.returned(t, d.Session).Delivered.Observations) != 4 {
		t.Fatal("lost the comparison")
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ7ReducedScope(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(
		t,
		"drop",
		"commission",
		fields{
			"id":         "obsolete",
			"objective":  "special populated handling",
			"blueprints": []string{"populated"},
			"owned":      []string{"example"},
		},
	)
	d.finish(t, "done", "Commissioned")
	old := p.next(t, "Engineer", "commission")
	old.finish(t, "blocked", "Owner no longer wants this")
	p.returned(t, old.Session)
	decision := p.next(t, "Director", "Engineer blocked")
	decision.finish(t, "done", "Owner will amend the Design")
	p.returned(t, decision.Session)
	amend := p.agreement()
	amend["operationId"] = "amend"
	amend["expectedGeneration"] = "1"
	amend["intent"] = "Only empty output matters. Drop populated and its Change."
	amend["blueprints"] = []fields{{"id": "empty", "expected": "[]"}}
	if code, body := p.request(t, "Agree", amend); code != 200 {
		t.Fatal(body)
	}
	next := func(role, cause string) *deliveryPeer { x := p.next(t, role, cause); x.generation = 2; return x }
	d = next("Director", "amend")
	d.act(t, "retire", "note", "Obsolete withdrawn per owner")
	d.act(
		t,
		"render",
		"commission",
		fields{"id": "render", "objective": "empty list", "blueprints": []string{"empty"}, "owned": []string{"list"}},
	)
	d.finish(t, "done", "Revised")
	e := next("Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "send", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Built")
	next("Reviewer", "candidate").finish(t, "accepted", "Meets v2")
	sh := next("Shipper", "accepted")
	sh.act(t, "install", "publish", p.target)
	sh.finish(t, "released", "Installed")
	d = next("Director", "released")
	o := d.act(t, "live", "capture", fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}})
	if strings.TrimSpace(o.Observation.Evidence.Text) != "[]" {
		t.Fatal(o)
	}

	d.act(
		t,
		"delivered",
		"fulfill",
		fields{
			"releases":     []string{"fixed"},
			"observations": []string{o.Id},
			"explanation":  "Required behavior verified",
			"accounted": []fields{
				{
					"subject":     fields{"kind": "SUBJECT_KIND_CHANGE", "id": "obsolete"},
					"explanation": "Removed under amendment",
				},
			},
		},
	)
	d.finish(t, "done", "Delivered")
	if len(p.returned(t, d.Session).Changes) != 2 {
		t.Fatal("lost previous Change")
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ11Superseded(t *testing.T) {
	p := newDeliveryProject(t)
	p.extra = p.target + "-second"
	daemon := p.startOrreryd(t, true)
	p.repair(t)
	p.accept(t)
	sh := p.next(t, "Shipper", "accepted")
	sh.act(t, "first", "publish", p.target)
	sh.finish(t, "blocked", "Still owe second installation")
	p.returned(t, sh.Session)
	p.control(t, "new", "replaceEngineer", "render")
	e := p.next(t, "Engineer", "replacement")
	e.commit(t, "echo '# amended' >>list")
	e.act(t, "send", "submit", fields{"id": "second", "changes": []string{"render"}, "destinations": []string{p.extra}})
	e.finish(t, "ready", "Second destination")
	r := p.next(t, "Reviewer", "candidate")
	r.finish(t, "accepted", "OK")
	sh = p.next(t, "Shipper", "accepted")
	sh.act(t, "second", "publish", p.extra)
	sh.finish(t, "released", "Second only")
	d := p.next(t, "Director", "released")
	live := d.act(t, "live", "capture", fields{"release": "second", "destination": p.extra, "argv": []string{p.extra}})

	request := fields{
		"releases":     []string{"second"},
		"observations": []string{live.Id},
		"explanation":  "Checked second",
	}
	d.run(
		t,
		fields{
			"tool":  "delivery_act",
			"input": fields{"designId": "list", "operationId": "incomplete", "generation": 1, "fulfill": request},
		},
		false,
	)
	request["accounted"] = []fields{
		{
			"subject":     fields{"kind": "SUBJECT_KIND_RELEASE", "id": "fixed"},
			"explanation": "First installation kept and remaining destination supplied by second",
		},
	}
	d.act(t, "complete", "fulfill", request)
	d.finish(t, "done", "Reconciled")
	if s := p.returned(t, d.Session); s.Delivered == nil || s.Releases[0].Released {
		t.Fatal("incorrect publication record")
	}
	wantExit(t, daemon.stop(t), 0)
}
