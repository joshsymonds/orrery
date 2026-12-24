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
	r := p.next(t, "Reviewer", "closure")
	if !strings.Contains(r.Prompt, rev) || !strings.Contains(r.Prompt, "changed comparison") {
		t.Fatal("missing correction delta")
	}
	r.finish(t, "inconclusive", "Host failed")
	p.next(t, "Director", "Review incomplete")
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
}
