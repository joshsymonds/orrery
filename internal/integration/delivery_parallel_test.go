package integration_test

import (
	"os"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func (p *deliveryProject) pair(t *testing.T, role, cause, first string) (*deliveryPeer, *deliveryPeer) {
	t.Helper()
	a, b := p.next(t, role, cause), p.next(t, role, cause)
	if strings.Contains(b.Prompt, first) {
		a, b = b, a
	}
	if !strings.Contains(a.Prompt, first) || a.Cwd == b.Cwd || a.Session == b.Session {
		t.Fatalf("not independent %v %v", a, b)
	}
	return a, b
}

func (p *deliveryProject) parallel(t *testing.T) (*deliveryPeer, *deliveryPeer, *deliveryPeer, *deliveryPeer) {
	t.Helper()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	for _, id := range []string{"transport", "render"} {
		var integrates []string
		owned := []string{"wire"}
		if id == "render" {
			integrates = []string{"transport"}
			owned = []string{"list", "left", "right"}
		}
		d.act(
			t,
			id,
			"commission",
			fields{
				"id":         id,
				"objective":  id + " reconnect receipt once",
				"integrates": integrates,
				"owned":      owned,
				"blueprints": []string{"empty", "populated"},
			},
		)
	}
	d.finish(t, "done", "Combine transport and render")
	a, b := p.pair(t, "Engineer", "commission", "render")
	for _, id := range []string{"left", "right"} {
		a.act(
			t,
			"delegate-"+id,
			"delegate",
			fields{
				"id":    id,
				"title": id,
				"brief": "Supply " + id + " receipt marker",
				"owned": []string{id},
				"base":  p.base,
			},
		)
	}
	left, right := p.pair(t, "Implementer", "assignment", "left")
	return a, b, left, right
}

func TestDeliveryJ2(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	a, b, left, right := p.parallel(t)
	right.commit(t, "echo receipt >right")
	right.finish(t, "done", "Right marker ready")
	b.commit(t, "echo receipt >wire")
	b.finish(t, "ready", "Transport contribution available")
	p.until(t, func(s *v1.Design) bool {
		var complete int
		for _, i := range s.Invocations {
			if i.Id == left.Session && i.Status != "" {
				t.Fatal("held contribution ended")
			}
			if (i.Id == right.Session || i.Id == b.Session) && i.Revision != "" && i.Status != "" {
				complete++
			}
		}
		return complete == 2
	})
	first := a.run(t, fields{"notice": true}, true)
	switch {
	case strings.Contains(first, right.Session):
		a.notice(t, b.Session, "change transport")
	case strings.Contains(first, b.Session):
		a.notice(t, right.Session, "assignment right")
	default:
		t.Fatal("missing concurrent contribution", first)
	}
	left.commit(t, "echo receipt >left")
	left.finish(t, "done", "Left marker ready")
	p.until(t, func(s *v1.Design) bool {
		return len(s.Assignments) == 2 && s.Assignments[0].Revision != "" && s.Assignments[1].Revision != ""
	})
	a.notice(t, "left")
	work := a.run(t, fields{"tool": "delivery_inspect", "input": fields{"designId": "list", "part": "work"}}, true)
	visible := new(v1.InspectResponse)
	if err := protojson.Unmarshal([]byte(work), visible); err != nil {
		t.Fatal(err)
	}
	merged := 0
	for _, i := range visible.Design.Invocations {
		if i.Id == b.Session || i.Id == left.Session || i.Id == right.Session {
			merged++
			a.run(
				t,
				fields{
					"argv": []string{
						"git",
						"-c",
						"user.name=Example",
						"-c",
						"user.email=test@example.test",
						"merge",
						"--no-edit",
						i.Revision,
					},
				},
				true,
			)
		}
	}
	if merged != 3 {
		t.Fatalf("missing integration inputs %s", work)
	}
	a.commit(t, `sed -i 's/:-null/-/' list
 sed -i '2i if [ "$1" = reconnect ]; then cat left wire; exit; fi' list`)
	a.act(t, "combine", "submit", fields{"id": "combined", "changes": []string{"render", "transport"}})
	a.finish(t, "ready", "Combined")
	assembled := p.until(t, func(s *v1.Design) bool {
		for _, i := range s.Invocations {
			if i.Id == a.Session {
				return i.State == "ended"
			}
		}
		return false
	})
	for _, i := range assembled.Invocations {
		if i.Id == a.Session && i.Fault != "" {
			t.Fatal(i.Fault)
		}
	}

	r := p.next(t, "Reviewer", "candidate")
	obs := r.act(t, "replay", "observe", fields{"text": "Static trace predicts " + "receipt\nreceipt"}).Id
	finding := r.act(t, "duplicate", "finding", fields{"text": "Duplicate receipt", "observations": []string{obs}})
	r.act(t, "route", "correct", fields{"change": "render", "finding": finding.Id})
	r.finish(t, "changes_requested", "One receipt required")
	fix := p.next(t, "Engineer", "correction")
	if _, err := os.Stat(p.target); !os.IsNotExist(err) {
		t.Fatal("rejected candidate published")
	}
	fix.commit(t, `sed -i 's/cat left wire/echo receipt/' list`)
	green := fix.example(t, "one", []string{"./list", "reconnect"}, 0, "receipt")
	fix.act(
		t,
		"resolve",
		"resolve",
		fields{"finding": finding.Id, "explanation": "One source", "observations": []string{green}},
	)
	fix.act(t, "resubmit", "submit", fields{"id": "fixed", "changes": []string{"render", "transport"}})
	fix.finish(t, "ready", "Fixed replay")
	r = p.next(t, "Reviewer", "candidate")
	r.act(t, "challenge", "observe", fields{"text": "Static trace predicts " + "receipt"})
	r.finish(t, "accepted", "Replay now yields one")
	director := p.ship(t)
	live := director.act(
		t,
		"live",
		"capture",
		fields{"release": "fixed", "destination": p.target, "argv": []string{p.target, "reconnect"}},
	)
	if strings.TrimSpace(live.Observation.Evidence.Text) != "receipt" {
		t.Fatal(live)
	}
	s := p.fulfill(t, director)
	if len(s.Changes) != 2 || len(s.Assignments) != 2 || len(s.Candidates) != 2 || len(s.Reviews) != 2 ||
		len(s.Findings) != 1 ||
		len(s.Findings[0].Dispositions) != 1 ||
		len(s.Invocations) != 10 {
		t.Fatalf("correction history %v", s)
	}
	wantExit(t, daemon.stop(t), 0)
}

// Two independent builds are installed to different authorized destinations.
// Neither individual Release discharges the agreement.
func TestDeliveryJ2IndependentReleases(t *testing.T) { independentReleases(t, false) }

func TestDeliverySharedDestination(t *testing.T) { independentReleases(t, true) }

func independentReleases(t *testing.T, shared bool) {
	t.Helper()
	p := newDeliveryProject(t)
	p.extra = p.target + "-second"
	daemon := p.startOrreryd(t, true)
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	for _, id := range []string{"one", "two"} {
		d.act(
			t,
			"start-"+id,
			"commission",
			fields{
				"id":         id,
				"objective":  "Build " + id,
				"owned":      []string{"list"},
				"blueprints": []string{"empty", "populated"},
			},
		)
	}
	d.finish(t, "done", "Separate releases")
	one, two := p.pair(t, "Engineer", "commission", "Build one")
	second := p.extra
	if shared {
		second = p.target
	}
	evidence := make([]string, 0, 2)
	for _, step := range []struct {
		e        *deliveryPeer
		id, dest string
	}{{one, "one", p.target}, {two, "two", second}} {
		id := step.id
		step.e.commit(t, `sed -i 's/:-null/-/' list; echo '# `+id+`' >>list`)
		step.e.act(
			t,
			"submit-"+id,
			"submit",
			fields{"id": "build-" + id, "changes": []string{id}, "destinations": []string{step.dest}},
		)
		step.e.finish(t, "ready", "Example repaired")
		r := p.next(t, "Reviewer", "candidate")
		r.act(t, "test-"+id, "observe", fields{"text": "Static trace predicts " + "[]"})
		r.finish(t, "accepted", "Independent behavior")
		ship := p.next(t, "Shipper", "accepted")
		if shared && id == "two" && !strings.Contains(ship.Prompt, "last confirmed by build-one") {
			t.Error("Shipper missing earlier installation")
		}
		ship.act(t, "install-"+id, "publish", step.dest)
		ship.finish(t, "released", "Installed")
		d = p.next(t, "Director", "released")
		if shared && id == "two" {
			if !strings.Contains(d.Prompt, "last confirmed by build-two") {
				t.Error("Director missing replacement of first installation")
			}
			d.finish(t, "done", "Owner requests the first build again")
			p.returned(t, d.Session)
			p.control(t, "restore", "grant", fields{"candidate": "build-one", "destinations": []string{p.target}})
			if s := p.inspect(t, 0).Design; s.Releases[0].Released {
				t.Fatal("new grant counted a superseded receipt")
			}
			ship = p.next(t, "Shipper", "accepted")
			ship.act(t, "restore-one", "publish", p.target)
			ship.finish(t, "released", "Restored")
			if s := p.returned(t, ship.Session); !s.Releases[0].Released || !s.Releases[1].Released {
				t.Fatal(s.Releases)
			}
			wantExit(t, daemon.stop(t), 0)
			return
		}
		live := d.act(
			t,
			"live-"+id,
			"capture",
			fields{"release": "build-" + id, "destination": step.dest, "argv": []string{step.dest}},
		)
		if strings.TrimSpace(live.Observation.Evidence.Text) != "[]" {
			t.Fatal(live)
		}
		evidence = append(evidence, live.Id)
		if id == "one" {
			d.run(
				t,
				fields{
					"tool": "delivery_act",
					"input": fields{
						"designId":    "list",
						"generation":  1,
						"operationId": "premature",
						"fulfill": fields{
							"releases":     []string{"build-one"},
							"observations": evidence,
							"explanation":  "Only one",
						},
					},
				},
				false,
			)
			two.run(
				t,
				fields{
					"tool":  "delivery_inspect",
					"input": fields{"designId": "list", "part": "diff", "id": "build-one"},
				},
				false,
			)
			d.finish(t, "done", "Other Change outstanding")
		}
	}
	d.act(
		t,
		"missing-device",
		"wait",
		fields{"event": "other-device", "detail": "Need a second installation observation"},
	)
	d.run(
		t,
		fields{
			"tool": "delivery_act",
			"input": fields{
				"designId":    "list",
				"generation":  1,
				"operationId": "missing-observation",
				"fulfill": fields{
					"releases":     []string{"build-one", "build-two"},
					"observations": evidence[:1],
					"explanation":  "One installation examined",
				},
			},
		},
		false,
	)
	p.control(t, "confirm-second", "signal", fields{"event": "other-device", "detail": "Confirmed second result"})
	d.notice(t, "other-device")
	d.act(
		t,
		"combined",
		"fulfill",
		fields{
			"releases":     []string{"build-one", "build-two"},
			"observations": evidence,
			"explanation":  "Examined both installations",
		},
	)
	d.finish(t, "done", "Both installed")
	state := p.until(t, func(s *v1.Design) bool {
		return s.Delivered != nil && s.Invocations[len(s.Invocations)-1].Status == "done"
	})
	if len(state.Releases) != 2 || len(state.Invocations) != 9 || len(state.Delivered.Releases) != 2 {
		t.Fatal(state)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ2ForeignEdit(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	a, b, _, _ := p.parallel(t)
	revision := b.commit(t, "echo receipt >wire")
	b.finish(t, "ready", "Wire")
	p.until(t, func(s *v1.Design) bool {
		for _, ch := range s.Changes {
			if ch.Commission.Id == "transport" {
				return ch.Revision == revision
			}
		}
		return false
	})
	a.run(t, fields{"argv": []string{"git", "merge", "--ff-only", revision}}, true)
	a.commit(t, "echo other >wire")
	a.run(
		t,
		fields{
			"tool": "delivery_act",
			"input": fields{
				"operationId": "other",
				"designId":    "list",
				"generation":  1,
				"submit":      fields{"id": "wrong", "changes": []string{"render", "transport"}},
			},
		},
		false,
	)
	if len(p.inspect(t, 0).Design.Candidates) > 0 {
		t.Fatal("accepted edit outside integration authority")
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryParallelShippers(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	for _, id := range []string{"one", "two"} {
		d.act(t, "start-"+id, "commission", fields{
			"id":         id,
			"objective":  "Build " + id,
			"owned":      []string{"list"},
			"blueprints": []string{"empty", "populated"},
		})
	}
	d.finish(t, "done", "Separate releases")
	one, two := p.pair(t, "Engineer", "commission", "Build one")
	for id, e := range map[string]*deliveryPeer{"one": one, "two": two} {
		e.commit(t, `sed -i 's/:-null/-/' list; echo '# `+id+`' >>list`)
		e.act(t, "submit-"+id, "submit", fields{"id": "build-" + id})
		e.finish(t, "ready", "Example repaired")
	}
	ra, rb := p.next(t, "Reviewer", "candidate"), p.next(t, "Reviewer", "candidate")
	ra.finish(t, "accepted", "ok")
	rb.finish(t, "accepted", "ok")
	sa, sb := p.next(t, "Shipper", "accepted"), p.next(t, "Shipper", "accepted")
	first := sa.act(t, "install-a", "publish", p.target)
	second := sb.act(t, "install-b", "publish", p.target)
	if !first.Effect.Confirmed || !second.Effect.Confirmed {
		t.Fatal(first, second)
	}
	sa.finish(t, "released", "Installed and confirmed")
	p.returned(t, sa.Session)
	sb.finish(t, "released", "Installed and confirmed")
	s := p.returned(t, sb.Session)
	if !s.Releases[0].Released || !s.Releases[1].Released {
		t.Fatal("return order changed confirmed effects", s.Releases)
	}
}

func TestDeliveryContributorScratch(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(
		t,
		"transport",
		"commission",
		fields{
			"id":         "transport",
			"objective":  "transport receipt",
			"owned":      []string{"wire"},
			"blueprints": []string{"empty"},
		},
	)
	d.act(
		t,
		"render",
		"commission",
		fields{
			"id":         "render",
			"objective":  "render receipt",
			"integrates": []string{"transport"},
			"owned":      []string{"list"},
			"blueprints": []string{"empty"},
		},
	)
	d.finish(t, "done", "Combine transport and render")
	a, b := p.pair(t, "Engineer", "commission", "render receipt")
	a.act(
		t,
		"need",
		"wait",
		fields{"event": "wire-ready", "change": "transport", "detail": "Need the transport commit"},
	)
	a.finish(t, "blocked", "Waiting for transport")
	p.returned(t, a.Session)
	rev := b.commit(t, "echo receipt >wire")

	b.run(t, fields{"argv": []string{"sh", "-c", "echo scratch >>wire; ./list >probe.txt"}}, true)
	b.finish(t, "ready", "Transport contribution committed")
	s := p.returned(t, b.Session)

	if !s.Waits[0].Satisfied || len(s.Invocations) != 4 || s.Invocations[3].Role != "Engineer" {
		t.Fatal("committed work stranded", s.Waits, s.Invocations)
	}
	for _, i := range s.Invocations {
		if i.Id == b.Session && (i.Revision != rev || i.Fault == "" || !i.Uncommitted) {
			t.Fatal("missing checkout facts", i)
		}
	}
	p.next(t, "Engineer", "wire-ready")
}
