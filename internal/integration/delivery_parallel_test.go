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
		if id == "render" {
			integrates = []string{"transport"}
		}
		d.act(
			t,
			id,
			"commission",
			fields{
				"id":         id,
				"objective":  id + " reconnect receipt once",
				"integrates": integrates,
				"owned":      []string{"list", "left", "right", "wire"},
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
	a.notice(t, "right")
	left.commit(t, "echo receipt >left")
	left.finish(t, "done", "Left marker ready")
	s := p.until(t, func(s *v1.Design) bool {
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
	r := p.next(t, "Reviewer", "candidate")
	obs := r.example(t, "replay", []string{"./list", "reconnect"}, 0, "receipt\nreceipt")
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
	r.example(t, "challenge", []string{"./list", "reconnect"}, 0, "receipt")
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
	s = p.fulfill(t, director)
	if len(s.Changes) != 2 || len(s.Assignments) != 2 || len(s.Candidates) != 2 || len(s.Reviews) != 2 ||
		len(s.Findings) != 1 ||
		len(s.Findings[0].Dispositions) != 1 ||
		len(s.Invocations) != 10 {
		t.Fatalf("correction history %v", s)
	}
	wantExit(t, daemon.stop(t), 0)
}
