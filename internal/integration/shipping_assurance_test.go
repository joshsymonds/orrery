package integration_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// assurance reads the plan and the evidence of the Release through a role's own tool.
func (d *deliveryPeer) assurance(t *testing.T) *v1.AssuranceView {
	t.Helper()
	input := fields{"designId": "list", "part": "assurance", "id": "fixed"}
	out := new(v1.InspectResponse)
	tool := "delivery_inspect"
	if !strings.HasPrefix(d.Session, "d311beef") {
		tool = "delivery_director_inspect"
	}
	raw := d.run(t, fields{"tool": tool, "input": input}, true)
	if err := protojson.Unmarshal([]byte(raw), out); err != nil || out.Assurance == nil {
		t.Fatalf("no assurance in %s (%v)", raw, err)
	}
	return out.Assurance
}

// The Shipper investigates with real commands, plans, installs, and finds that
// readers still get the old page. Publication is Released with failed
// evidence. The daemon dies while it waits for the page to expire. At the time
// given, a replacement continues from the records and settles the question.
func TestShippingAssurance(t *testing.T) {
	p := newDeliveryProject(t)
	driver := newClockDriver(t)
	p.env = clockEnv(p.env, driver)
	p.policy(t, fields{"waitSeconds": 600, "stages": []fields{stage("local", local(p.target))}})
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.repair(t)
	p.accept(t)
	page := filepath.Join(p.root, "page")
	stepReadoptWrite(t, page, "old\n")
	look := fields{"argv": []string{"grep", "-q", "new", page}}

	first := p.next(t, "Shipper", "accepted")
	if view := first.assurance(t); view.Plan != nil || view.Released || len(view.Resources) != 1 ||
		view.Resources[0].State != "authorized" {
		t.Fatalf("want one authorized destination and no plan: %v", view)
	}
	diff := first.act(t, "accepted-diff", "capture", fields{"argv": []string{"cat", "list"}}).GetObservation()
	if diff.GetExitCode() != 0 || !strings.Contains(diff.GetEvidence().GetText(), "printf") &&
		!strings.Contains(diff.GetEvidence().GetText(), "echo") {
		t.Fatalf("the Shipper cannot read the accepted source: %v", diff)
	}
	first.act(t, "plan", "plan", fields{
		"outcome": "Readers see the repaired list", "reason": "The page is cached for ten minutes",
		"claims": []fields{{"id": "page", "expected": "A reader gets the new page"}},
		"steps":  []fields{{"id": "install", "action": "Publish the CLI", "resources": []string{p.target}}},
	})
	if _, err := os.Stat(p.target); !os.IsNotExist(err) {
		t.Fatal("a plan wrote to the target")
	}
	if e := first.act(t, "install", "publish", p.target).GetEffect(); !e.GetConfirmed() {
		t.Fatalf("not installed: %v", e)
	}
	stale := first.act(t, "stale", "capture", look).GetObservation()
	first.act(t, "failed", "assure", fields{
		"claim": "page", "standing": "failed", "explanation": "The cache still serves the old page",
		"observations": []string{stale.GetId()},
	})
	expires := time.Date(2026, time.December, 8, 9, 10, 0, 0, time.UTC)
	first.act(t, "later", "wait", fields{
		"event": "page-expired", "detail": "Look at the page again", "until": fmt.Sprint(expires.UnixMilli()),
	})
	first.finish(t, "blocked", "Installed. Readers still get the old page.")

	director := p.next(t, "Director", "released")
	if !strings.Contains(director.Prompt, "assurance failed; not met: page failed") {
		t.Fatalf("the Director is not told: %s", director.Prompt)
	}
	view := director.assurance(t)
	if !view.Released || view.Health != "healthy" || view.Assurance != "failed" || view.Delivered ||
		len(view.Waits) != 1 || view.Waits[0].Until != expires.UnixMilli() || len(view.Observations) != 1 {
		t.Fatalf("publication, health, evidence and fulfillment are not separate: %v", view)
	}
	done := fields{"designId": "list", "generation": 1, "operationId": "early", "fulfill": fields{
		"releases": []string{"fixed"}, "explanation": "It is installed",
	}}
	if refusal := director.run(t, fields{"tool": "delivery_act", "input": done}, false); !strings.Contains(
		refusal, "SUBJECT_KIND_RELEASE fixed, SUBJECT_KIND_WAIT later",
	) {
		t.Fatalf("a failed claim and an open wait did not hold fulfillment: %s", refusal)
	}
	director.finish(t, "blocked", "The Shipper looks again at 09:10")

	killOrreryd(t, daemon)
	if err := driver.Advance(9 * time.Minute); err != nil {
		t.Fatal(err)
	}
	daemon = p.startOrreryd(t, true)
	// startOrreryd returns before any delivery pass. The restarted daemon arms a wake for the wait's remaining minute
	// only after it has read the wait and found it unexpired, so that timer is the evidence the pass has run.
	awaitCtx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := driver.AwaitWaitOf(awaitCtx, time.Minute); err != nil {
		t.Fatalf("the restarted daemon did not arm the remaining wait: %v", err)
	}
	if len(p.requests) != 0 {
		t.Fatal("the restart ended the wait early")
	}
	stepReadoptWrite(t, page, "new\n")
	if err := driver.Advance(2 * time.Minute); err != nil {
		t.Fatal(err)
	}
	second := p.next(t, "Shipper", "page-expired")
	for _, want := range []string{"Readers see the repaired list", "A reader gets the new page; failed", "health healthy"} {
		if !strings.Contains(second.Prompt, want) {
			t.Fatalf("the replacement does not read %q: %s", want, second.Prompt)
		}
	}
	fresh := second.act(t, "fresh", "capture", look).GetObservation()
	second.act(t, "met", "assure", fields{
		"claim": "page", "standing": "met", "explanation": "The page expired", "observations": []string{fresh.GetId()},
	})
	second.finish(t, "released", "Readers get the new page")

	director = p.next(t, "Director", "released")
	view = director.assurance(t)
	if view.Assurance != "met" || len(view.Claims[0].Contrary) != 1 || len(view.Observations) != 2 {
		t.Fatalf("want a met claim that keeps its failure: %v", view)
	}
	d := p.fulfill(t, director)
	shippers := slices.DeleteFunc(slices.Clone(d.Invocations), func(i *v1.Invocation) bool {
		return i.Role != "Shipper"
	})
	if installs(d) != 1 || len(d.Reviews) != 1 || len(shippers) != 2 || len(p.requests) != 0 {
		t.Fatalf("repeated work: %d installs, %d Reviews, %d Shippers", installs(d), len(d.Reviews), len(shippers))
	}
}
