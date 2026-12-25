package integration_test

import (
	"strings"
	"testing"
)

// The specialist investigates for the Reviewer. Its conclusion is advice,
// never the acceptance that can start publication.
func TestDeliveryJ6Specialist(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	revision := p.repair(t)
	r := p.next(t, "Reviewer", "candidate")
	id := r.act(t, "focus", "consult", "Investigate negative numbers").Id
	specialist := p.next(t, "Reviewer", "specialist")
	if id != specialist.Session || !strings.Contains(specialist.Prompt, "negative numbers") ||
		!strings.Contains(specialist.Prompt, revision) {
		t.Fatal(specialist.Prompt)
	}
	observed := specialist.act(t, "negative", "observe", fields{"text": "Static trace predicts " + "[-2]"}).Id
	specialist.act(t, "signed", "finding", fields{"text": "Sign preserved", "observations": []string{observed}})
	specialist.finish(t, "accepted", "Signed input passed")
	r.notice(t, "fixed", "Signed input passed", specialist.Session)
	s := p.returned(t, specialist.Session)
	if len(s.Reviews) != 1 || s.Reviews[0].Conclusion != 0 || len(s.Releases) > 0 || len(s.Reviews[0].Findings) != 1 {
		t.Fatal(s)
	}
	r.finish(t, "changes_requested", "I found a different problem")
	p.next(t, "Engineer", "correction")
	if len(p.inspect(t, 0).Design.Releases) != 0 {
		t.Fatal("advice treated as acceptance")
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ3ArtifactReference(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	e := p.direct(t, "")
	e.act(
		t,
		"example",
		"observe",
		fields{"text": "The base script prints null", "artifacts": []string{p.base + ":list"}},
	)
	s := p.inspect(t, 0).Design
	if len(s.Observations) != 1 || len(s.Observations[0].Artifacts) != 1 ||
		s.Observations[0].Artifacts[0] != p.base+":list" ||
		s.Observations[0].Origin != "reported" {
		t.Fatal("lost the source or overclaimed a reported observation")
	}
	wantExit(t, daemon.stop(t), 0)
}
