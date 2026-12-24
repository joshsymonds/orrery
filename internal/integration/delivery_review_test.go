package integration_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestDeliveryJ1MalformedAfterFulfillment(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	live := d.act(
		t,
		"installed",
		"capture",
		fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}},
	)
	d.act(
		t,
		"delivered",
		"fulfill",
		fields{"releases": []string{"fixed"}, "observations": []string{live.Id}, "explanation": "Verified"},
	)
	d.send(t, fields{"return": fields{"invalid": true}, "rejectFurther": true})
	s := p.until(t, func(s *v1.Design) bool { return s.Invocations[len(s.Invocations)-1].State == "ended" })
	turns, err := os.ReadFile(filepath.Join(p.root, "turns"))
	if err != nil || len(strings.Fields(string(turns))) != 5 || s.Delivered == nil {
		t.Fatalf("model activity after Delivered: %q %v", turns, err)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ11Replaced(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	if err := os.WriteFile(p.target, []byte("#!"+p.shell+"\necho replacement\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	d.run(
		t,
		fields{
			"tool": "delivery_act",
			"input": fields{
				"designId":    "list",
				"generation":  1,
				"operationId": "replaced",
				"capture":     fields{"release": "fixed", "destination": p.target, "argv": []string{p.target}},
			},
		},
		false,
	)
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ6AcceptanceOnly(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(
		t,
		"commission",
		"commission",
		fields{
			"id":         "render",
			"objective":  "Fix list",
			"blueprints": []string{"empty", "populated"},
			"target":     "Accepted",
			"owned":      []string{"list"},
		},
	)
	d.finish(t, "done", "Acceptance only")
	e := p.next(t, "Engineer", "commission")
	e.commit(t, `sed -i 's/:-null/-/' list`)
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "For acceptance")
	p.accept(t)
	s := p.until(t, func(s *v1.Design) bool {
		return len(s.Reviews) > 0 && s.Reviews[0].Conclusion != 0 && len(s.Candidates[0].Checks) > 0
	})
	if len(s.Releases) != 0 || len(s.Invocations) != 4 || s.Invocations[3].Role != "Director" {
		t.Fatal("expected fulfillment judgment after acceptance without publication", s.Invocations)
	}
	d = p.next(t, "Director", "accepted")
	if !strings.Contains(d.Prompt, "Conforms including negatives") {
		t.Error("Director missing Review summary")
	}
	d.act(
		t,
		"delivered",
		"fulfill",
		fields{"explanation": "The accepted CLI meets the agreement", "observations": []string{"challenge"}},
	)
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryReviewRetrySameCandidate(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	r.finish(t, "inconclusive", "The comparison host was unavailable")
	e := p.next(t, "Engineer", "inconclusive")
	e.act(t, "again", "retryReview", "fixed")
	e.finish(t, "ready", "Host recovered. Same commit.")
	p.returned(t, e.Session)
	p.next(t, "Reviewer", "retry").finish(t, "accepted", "Compared successfully")
	p.next(t, "Shipper", "accepted")
	s := p.inspect(t, 0).Design
	if len(s.Reviews) != 2 || len(s.Candidates) != 1 || len(s.Candidates[0].Checks) != 1 || len(s.Invocations) != 6 {
		t.Fatal("repeated checks or work", s.Invocations)
	}
}

func TestDeliveryReviewDispute(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "cw", "commission", orderedChange("render", "list"))
	d.send(t, fields{"prose": "acceptance only"})
	p.returned(t, d.Session)
	e := p.next(t, "Engineer", "commission")
	rev := e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "sub", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "empty fixed")
	r := p.next(t, "Reviewer", "candidate")
	p.until(t, func(s *v1.Design) bool { return len(s.Candidates[0].Checks) > 0 })
	r.act(t, "gap", "finding", fields{"text": "empty input should print null"})
	r.act(t, "return", "correct", fields{"change": "render", "finding": "gap"})
	r.finish(t, "changes_requested", "change [] to null")
	e = p.next(t, "Engineer", "correction")
	e.act(
		t,
		"counter",
		"resolve",
		fields{
			"finding":     "gap",
			"explanation": "The Blueprint explicitly requires [] and the existing check covers it.",
		},
	)
	e.act(t, "again", "retryReview", "fixed")
	e.finish(t, "ready", "Reconsider the same commit against the Blueprint")
	p.returned(t, e.Session)
	r = p.next(t, "Reviewer", "retry")
	r.finish(t, "accepted", "Independently checked the empty example")
	s := p.returned(t, r.Session)
	checks, err := os.ReadFile(filepath.Join(p.root, "checks"))
	if err != nil || len(strings.Fields(string(checks))) != 1 {
		t.Fatalf("expected one actual check, got %q (%v)", checks, err)
	}
	if len(s.Candidates) != 1 || s.Candidates[0].Revision != rev || len(s.Reviews) != 2 ||
		s.Reviews[0].Conclusion != v1.Conclusion_CONCLUSION_CHANGES_REQUESTED ||
		s.Reviews[1].Conclusion != v1.Conclusion_CONCLUSION_ACCEPTED || checkStarts(s) != 1 {
		t.Fatal("lost earlier verdict or repeated the check", s.Reviews, s.Candidates)
	}
}
