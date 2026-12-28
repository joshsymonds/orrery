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

func TestDeliveryStaticReviewer(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	r.run(
		t,
		fields{
			"tool": "delivery_act",
			"input": fields{
				"designId":    "list",
				"generation":  1,
				"operationId": "edited",
				"capture":     fields{"argv": []string{"./list"}},
			},
		},
		false,
	)
	r.finish(t, "inconclusive", "No executable tools")
	s := p.returned(t, r.Session)
	for _, o := range s.Observations {
		if o.Actor == r.Session {
			t.Fatal(o)
		}
	}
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
		"missing":  {"revision": "fixed", "argv": []string{"./unavailable", "--token", "private-example"}},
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
