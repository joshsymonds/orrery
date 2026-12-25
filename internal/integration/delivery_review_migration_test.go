package integration_test

import (
	"strings"
	"testing"
)

// The old controller could repeat the same investigation for each retry.
// Upgrade through the public agreement, then recover an incomplete correction.
func TestBoundedLegacyHandoff(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	rev := p.repair(t)
	p.next(t, "Reviewer", "candidate").finish(t, "inconclusive", "Need comparison")
	e := p.next(t, "Engineer", "inconclusive")
	e.act(t, "retry-old", "retryReview", "fixed")
	e.finish(t, "ready", "Same revision")
	p.returned(t, e.Session)
	p.next(t, "Reviewer", "retry").finish(t, "inconclusive", "Comparison still unavailable")
	old := p.next(t, "Engineer", "inconclusive")
	p.bounded = true
	d := withdrawDestinations(t, p)
	old.finish(t, "blocked", "Amended")
	p.returned(t, old.Session)
	d.act(
		t,
		"upgrade-render",
		"commission",
		fields{
			"id":         "render",
			"objective":  "Compare corrected rendering",
			"blueprints": []string{"empty", "populated"},
			"owned":      []string{"list", "example"},
			"revision":   rev,
			"target":     "Accepted",
		},
	)
	d.finish(t, "done", "Commissioned")
	e = p.next(t, "Engineer", "commission")
	e.generation = 2
	fixed := e.commit(t, "echo '# changed comparison' >> example")
	e.act(t, "submit-revised", "submit", fields{"id": "revised"})
	e.finish(t, "ready", "Updated example")
	d = p.next(t, "Director", "Review incomplete")
	d.generation = 2
	d.act(t, "final-risk", "discovery", fields{"candidate": "revised", "risk": "empty input on a different host"})
	d.finish(t, "done", "Granted final discovery")
	for _, peer := range wave(t, p, fixed) {
		peer.finish(t, "done", "No claims")
	}
	p.next(t, "Reviewer", "materiality").finish(t, "done", "No outstanding claims")
	r := p.next(t, "Reviewer", "closure")
	if !strings.Contains(r.Prompt, rev) || !strings.Contains(r.Prompt, "changed comparison") {
		t.Fatal("missing correction delta")
	}
	r.finish(t, "inconclusive", "Regression: comparison omits zero")
	d = p.next(t, "Director", "Review incomplete")
	d.generation = 2
	code, _ := p.request(
		t,
		"Control",
		fields{
			"designId":    "list",
			"generation":  2,
			"operationId": "third",
			"discovery":   fields{"candidate": "revised", "risk": "unavailable comparison"},
		},
	)
	s := p.inspect(t, 0).Design
	if code == 200 || len(s.Reviews) != 4 || len(s.Releases) != 0 || s.Changes[0].Phase == "accepted" {
		t.Fatal("unexpected extra pass or acceptance", code, s.Reviews)
	}
	// A Director can send a new defect back without reopening discovery.
	d.act(t, "zero-regression", "finding", fields{
		"text":    "Exercise the missing zero comparison",
		"subject": fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "revised"},
	})
	d.act(t, "route-zero", "correct", fields{"change": "render", "finding": "zero-regression"})
	d.finish(t, "done", "Return the specific defect")
	e = p.next(t, "Engineer", "correction")
	e.generation = 2
	e.commit(t, `echo 'test "$(./list 0)" = "[0]"' >> example`)
	e.act(t, "submit-fixed-zero", "submit", fields{"id": "fixed-zero"})
	e.finish(t, "ready", "Included zero")
	r = p.next(t, "Reviewer", "closure")
	r.generation = 2
	for _, want := range []string{fixed, "zero-regression", "Exercise the missing zero comparison", "./list 0"} {
		if !strings.Contains(r.Prompt, want) {
			t.Fatalf("missing retest evidence %q", want)
		}
	}

	r.act(
		t,
		"zero-verdict",
		"verdict",
		fields{
			"finding":  "zero-regression",
			"result":   "fixed",
			"evidence": "The script now interpolates zero directly",
		},
	)
	r.finish(t, "accepted", "Zero preserved")
	p.next(t, "Director", "accepted")
	after := p.inspect(t, 0).Design
	last := after.Reviews[len(after.Reviews)-1]
	if len(after.Reviews) != 5 || len(last.Discovered) != 0 || len(last.Assignments) != 1 ||
		last.Remaining != 0 || last.Deadline != 0 || after.Changes[0].Phase != "accepted" || len(after.Candidates[2].Checks) != 0 || len(after.Releases) != 0 {
		t.Fatal("unexpected retest", last)
	}
}
