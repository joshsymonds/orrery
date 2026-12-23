package integration_test

import (
	"os"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func observed(t *testing.T, s *v1.Design, id string) *v1.Observation {
	t.Helper()
	n := slices.IndexFunc(s.Observations, func(o *v1.Observation) bool { return o.Id == id })
	if n < 0 {
		t.Fatalf("no observation %q in %v", id, s.Observations)
	}
	return s.Observations[n]
}

// TestDeliveryReviewerExperiment lets a Reviewer change its own checkout. Its
// evidence must not pass for the Candidate's behavior.
func TestDeliveryReviewerExperiment(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	candidate := p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	argv := fields{"argv": []string{"./list"}}
	if o := r.act(t, "exact", "capture", argv).Observation; o.Revision != candidate || o.Evidence.Limitations != "" {
		t.Errorf("exact Candidate %v", o)
	}
	r.run(t, fields{"argv": []string{"sh", "-c", "echo 'echo experiment' >>list"}}, true)
	o := r.act(t, "edited", "capture", argv).Observation
	if !strings.Contains(o.Evidence.Text, "experiment") || o.Revision != candidate ||
		!strings.Contains(o.Evidence.Limitations, "uncommitted") {
		t.Errorf("edited checkout %v", o)
	}
	head := r.commit(t, "true")
	if o = r.act(t, "committed", "capture", argv).Observation; o.Revision != head || head == candidate {
		t.Errorf("experiment commit %s of %s recorded as %v", head, candidate, o)
	}
	r.finish(t, "inconclusive", "Experimented")
	p.returned(t, r.Session)
	wantExit(t, daemon.stop(t), 0)
}

// TestDeliveryCaptureRefused repeats captures that cannot start.
func TestDeliveryCaptureRefused(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.repair(t)
	p.accept(t)
	d := p.ship(t)
	if err := os.WriteFile(p.target, []byte("#!"+p.shell+"\necho replacement\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for id, capture := range map[string]fields{
		"missing":  {"argv": []string{"./unavailable", "--token", "private-example"}},
		"replaced": {"argv": []string{p.target}, "release": "fixed", "destination": p.target},
	} {
		call := fields{
			"tool":  "delivery_act",
			"input": fields{"designId": "list", "generation": 1, "operationId": id, "capture": capture},
		}
		first := d.run(t, call, false)
		if again := d.run(t, call, false); again != first {
			t.Errorf("%s replayed as %q, first %q", id, again, first)
		}
	}
	s := p.inspect(t, 0).Design
	o := observed(t, s, "missing")
	if !strings.Contains(o.Evidence.Limitations, "no such file") || strings.Contains(o.String(), "private-example") {
		t.Errorf("missing command %v", o)
	}
	o = observed(t, s, "replaced")
	if o.Revision != "" || o.Evidence.Text != "" || !strings.Contains(o.Evidence.Limitations, "does not hold") {
		t.Errorf("replaced installation %v", o)
	}
	d.finish(t, "done", "Installation was replaced")
	p.returned(t, d.Session)
	wantExit(t, daemon.stop(t), 0)
}
