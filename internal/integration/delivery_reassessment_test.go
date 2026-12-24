package integration_test

import (
	"os"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestDeliveryReduceChecks(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	original := p.agreement()
	original["checks"] = []string{"./check", "test -x ./list"}
	if code, b := p.request(t, "Agree", original); code != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "agreement")
	d.act(t, "work", "commission", orderedChange("render", "list"))
	d.send(t, fields{"prose": "Commissioned"})
	e := p.next(t, "Engineer", "commission")
	rev := e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "sub", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Ready")
	p.accept(t)
	d = p.next(t, "Director", "accepted")
	d.send(t, fields{"prose": "Awaiting owner feedback"})
	p.returned(t, d.Session)
	a := p.agreement()

	a["operationId"] = "drop-check"
	a["expectedGeneration"] = 1
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	d = p.next(t, "Director", "amendment")
	d.generation = 2
	d.act(t, "keep", "retain", fields{
		"subject":     fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"},
		"explanation": "Only the second check was removed.",
	})
	d.act(t, "deliver", "fulfill", fields{"explanation": "The accepted repair meets the agreement"})
	state := p.inspect(t, 0).Design
	if state.Delivered == nil || len(state.Reviews) != 1 || checkStarts(state) != 2 ||
		state.Candidates[0].Revision != rev {
		t.Fatal("repeated assessment on removal of an obligation", state.Reviews)
	}
}

func TestDeliveryAmendCorrection(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	r.finish(t, "changes_requested", "Handle two arguments")
	e := p.next(t, "Engineer", "correction")
	e.run(t, fields{"argv": []string{"sh", "-ec", `sed -i '2i if [ "$#" -eq 2 ]; then echo "[$1,$2]"; exit; fi' list
 git -c user.name=Example -c user.email=writer@example.test commit -qam corrected --amend`}}, true)
	e.example(t, "corrected", []string{"./list", "1", "2"}, 0, "[1,2]")
	e.act(t, "offer", "submit", fields{"id": "amended"})
	e.finish(t, "ready", "Corrected both arguments in the original commit")
	if s := p.returned(t, e.Session); len(s.Reviews) != 2 {
		t.Fatal(s.Invocations)
	}
	p.next(t, "Reviewer", "candidate")
	s := p.until(t, func(s *v1.Design) bool { return len(s.Candidates[1].Checks) == 1 })
	if len(s.Reviews) != 2 || s.Candidates[1].Revision != s.Invocations[3].Revision {
		t.Fatal(s.Invocations)
	}
}

func TestDeliveryAwaitOwnAcceptance(t *testing.T) {
	p, d := routingSetup(t)
	d.act(t, "work", "commission", orderedChange("render", "list"))
	d.send(t, fields{"prose": "Deliver once accepted"})
	p.returned(t, d.Session)
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "sub", "submit", fields{"id": "fixed"})
	e.act(
		t,
		"w",
		"wait",
		fields{
			"change":            "render",
			"requireAcceptance": true,
			"event":             "reviewed",
			"detail":            "Verify final acceptance before handing back",
		},
	)
	e.finish(t, "ready", "Ready for Review")
	p.accept(t)
	next := p.next(t, "Engineer", "reviewed")
	next.finish(t, "ready", "Confirmed accepted, nothing else remains")
	s := p.returned(t, next.Session)
	if len(s.Invocations) != 5 {
		t.Fatal("expected one actionable Director return", s.Invocations)
	}
	d = p.next(t, "Director", "accepted")
	d.act(t, "finish", "fulfill", fields{"explanation": "Acceptance fulfills the Design"})
}

func TestDeliveryAcceptanceRetry(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	a["checks"] = []string{"test -e " + p.root + "/available"}
	if code, b := p.request(t, "Agree", a); code != 200 {
		t.Fatal(b)
	}
	d := p.next(t, "Director", "agreement")
	d.act(t, "work", "commission", orderedChange("render", "list"))
	d.send(t, fields{"prose": "Deliver once accepted"})
	p.returned(t, d.Session)
	e := p.next(t, "Engineer", "commission")
	e.commit(t, "sed -i 's/:-null/-/' list")
	e.act(t, "sub", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Ready for Review")
	p.accept(t)
	next := p.next(t, "Engineer", "mandatory check failed")
	p.until(t, func(s *v1.Design) bool { return s.Reviews[0].Conclusion != 0 })
	if err := os.WriteFile(p.root+"/available", []byte("now available"), 0600); err != nil {
		t.Fatal(err)
	}
	next.act(t, "redo", "retryCheck", "check/fixed/0")
	p.until(t, func(s *v1.Design) bool { return s.Changes[0].Phase == "accepted" })
	if s := p.inspect(t, 0).Design; len(s.Invocations) != 4 {
		t.Error("premature fulfillment turn", s.Invocations)
	}
	next.finish(t, "ready", "Check retry passed")
	s := p.returned(t, next.Session)
	if len(s.Invocations) != 5 {
		t.Fatal("expected one actionable Director return", s.Invocations)
	}
	d = p.next(t, "Director", "accepted")
	d.act(t, "finish", "fulfill", fields{"explanation": "Acceptance fulfills the Design"})
}
