package delivery

import (
	"os"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// quick publishes one tracked executable to a target, which a Design whose own
// batch cannot go on must not hold up.
func (y *yard) quick(design, content string, targets ...string) {
	y.t.Helper()
	y.design(design, y.commit(y.base, map[string]string{"list": content}), y.to(targets...))
	y.settle()
}

// publishTo has the Shipper of a record ask for one target.
func (y *yard) publishTo(id, target string) {
	y.t.Helper()
	if _, err := y.act(id, shipper, &v1.ActRequest{
		OperationId: "install", Action: &v1.ActRequest_Publish{Publish: y.target(target)},
	}); err != nil {
		y.t.Fatal(err)
	}
	y.settle()
}

// checked runs the checks of some Designs before the lane looks at them.
func (y *yard) checked(designs ...string) {
	y.t.Helper()
	for _, id := range append(designs, designs...) {
		y.pass(id)
		y.Wait()
	}
}

// everything opens or closes every window of the project.
func (y *yard) everything(open bool) {
	y.t.Helper()
	i := &v1.ShippingInstruction{Text: "Now", IgnoreWindows: true, Repository: true}
	op := "open"
	if !open {
		i, op = &v1.ShippingInstruction{Text: "Later", Withdraw: "open"}, "close"
	}
	y.tell("list", op, i)
	y.settle()
}

// shut gives the policy a window that opens in some days only.
func (y *yard) shut() {
	day := strings.ToLower(y.now().UTC().AddDate(0, 0, 3).Weekday().String()[:3])
	y.policy["windows"] = []any{map[string]any{"days": []string{day}, "start": "10:00", "end": "11:00"}}
}

// A build that failed needs a decision, so other work goes first. The batch
// comes back once the build was repeated.
func TestFailedBuildLetsOtherWorkShip(t *testing.T) {
	y := newYard(t)
	ready := y.target("ready")
	y.policy["base"] = "refs/heads/main"
	y.policy["artifact"] = map[string]any{
		"configuration": "release", "output": "dist/list", "timeoutSeconds": 60,
		"build": "test -e " + ready + " && mkdir -p dist && cp source dist/list",
	}
	y.write("source", shippedList)
	y.agree()
	built := func(d *v1.Design) { d.Agreements[0].Artifact = "dist/list" }
	y.design("list", y.commit(y.base, map[string]string{"notes": "new\n"}), built)
	y.settle()
	y.design("also", y.commit(y.base, map[string]string{"notes": "also\n"}), built)
	y.settle()
	// Neither can be built, and they do not take turns for ever.
	y.wantStates("aside list; active also")
	y.quick("notes", otherList, "app")
	y.wantStates("aside list; aside also; active notes")
	y.ships("notes", otherList)

	y.install("ready", "")
	if err := y.decide("again", &v1.RolloutDecision{Candidate: "list-candidate", Reason: "Fixed"}); err != nil {
		t.Fatal(err)
	}
	y.settle()
	y.wantStates("active list; aside also; released notes")
	y.ships("list", shippedList)
	if r := y.released("list"); r.Builds != 2 || installs(r) != 1 {
		t.Fatalf("want one repeated build and one installation: %v", r)
	}
}

// A destination that nobody can read is repaired outside Orrery. The batch
// comes back without a decision once it is.
func TestUnreadableDestinationLetsOtherWorkShip(t *testing.T) {
	y := newYard(t)
	y.policy["base"] = "refs/heads/main"
	y.policy["stages"] = []any{y.stage("all", "app", "rest")}
	if err := os.Mkdir(y.target("rest"), 0o700); err != nil {
		t.Fatal(err)
	}
	y.singleton(shippedList, "app", "rest")
	y.quick("notes", otherList, "app")
	y.wantStates("aside list; active notes")
	y.ships("notes", otherList)
	y.wantStates("aside list; released notes")
	if err := os.Remove(y.target("rest")); err != nil {
		t.Fatal(err)
	}
	y.settle()
	y.wantStates("active list; released notes")
	y.ships("list", shippedList)
	y.holds("rest", shippedList)
}

// Two batches that no plan can carry out give way once, and not to each other
// for ever.
func TestUnusablePlansComeToRest(t *testing.T) {
	y := newYard(t)
	y.policy["base"] = "refs/heads/main"
	delete(y.destination("app"), "verify")
	y.singleton(shippedList, "app")
	y.quick("notes", otherList, "app")
	y.wantStates("aside list; active notes")
	if n := y.notices("list", "release blocked"); n != 1 {
		t.Fatalf("the owner was told %d times", n)
	}
}

// An owner's pause makes the second correction of a combination impossible, so
// it does not keep the place that corrections otherwise keep.
func TestPausedCorrectionLetsOtherWorkShip(t *testing.T) {
	y := newYard(t)
	y.together()
	y.agree()
	owns := func(d *v1.Design) { d.Changes[0].Commission.Owned = []string{"notes"} }
	first := y.commit(y.base, map[string]string{"notes": "one\n"})
	second := y.commit(y.base, map[string]string{"notes": "two\n"})
	y.design("first", first, owns)
	y.design("second", second, owns)
	y.settle()
	y.quick("list", shippedList, "app")
	y.ships("list", shippedList)
	y.resolved(y.lane().Batches[0].Id, first, second, nil)
	y.settle()
	y.wantStates("dissolved first second; released list; active first second")

	y.edit("first", func(s *state) { s.Execution = paused })
	y.design("more", y.commit(y.base, map[string]string{"other": "more\n"}), nil)
	y.settle()
	y.wantStates("dissolved first second; released list; aside first second; active more")

	// It keeps its place again as soon as the correction can go on.
	y.edit("first", func(s *state) { s.Execution = active })
	y.hold("more")
	y.wantStates("dissolved first second; released list; active first second; aside more")
}

// An owner who withdraws a combination takes it apart.
func TestWithdrawnCombinationFreesTheTarget(t *testing.T) {
	y := newYard(t)
	id := y.pair()
	y.edit(id, func(s *state) {
		if err := s.execution(withdrawn); err != nil {
			t.Fatal(err)
		}
	})
	y.settle()
	y.wantStates("dissolved list notes; active list")
	y.ships("list", shippedList)
	y.wantStates("dissolved list notes; released list; active notes")
}

// A combination that the owner paused does not hold up other work, and comes
// back when it goes on.
func TestPausedCombinationLetsOtherWorkShip(t *testing.T) {
	y := newYard(t)
	id := y.pair()
	y.accept(id)
	y.settle()
	y.edit(id, func(s *state) { s.Execution = paused })
	y.design("third", y.state("notes").Candidates[0].Revision, nil)
	y.settle()
	y.wantStates("aside list notes; active third")
	y.ships("third", "#!/bin/sh\necho null\n")
	y.wantStates("aside list notes; released third")
	y.edit(id, func(s *state) { s.Execution = active })
	y.settle()
	y.ships(id, shippedList)
	y.wantStates("released list notes; released third")
}

// The authority for a combination is that of its Designs. A decision about it
// on the combination's own record would change nothing, so it is refused.
func TestCombinationHasNoAuthorityOfItsOwn(t *testing.T) {
	y := newYard(t)
	y.staged("app", "rest")
	id := y.pair("app", "rest")
	y.accept(id)
	y.settle()
	k := y.state(id).Candidates[0].Submission.Id
	for op, m := range map[string]*v1.ControlRequest{
		"narrow": {Action: &v1.ControlRequest_Grant{
			Grant: &v1.PublicationGrant{Candidate: k, Destinations: y.paths("app")},
		}},
		"revoke": {Action: &v1.ControlRequest_Grant{
			Grant: &v1.PublicationGrant{Candidate: k, Destinations: y.paths("rest"), Revoke: true},
		}},
		"hold": {Action: &v1.ControlRequest_Shipping{Shipping: &v1.ShippingInstruction{Text: "Wait", Hold: true}}},
	} {
		m.DesignId, m.OperationId = id, op
		refusedWith(t, y.control(m), "list, notes")
	}
	if s := y.state(id); len(s.Grants)+len(s.Instructions) != 0 || len(s.Releases) != 1 {
		t.Fatalf("a refused decision left something: %v", s.Releases)
	}
	// What covers the whole project, or ends the batch, can be said anywhere.
	y.tell(id, "all", &v1.ShippingInstruction{Text: "Wait", Hold: true, Repository: true})
	y.tell(id, "split", &v1.ShippingInstruction{Text: "Separately", Dissolve: id})
	y.settle()
	y.wantStates("dissolved list notes")
}

// A combination that was corrected again after it had been accepted ships the
// newer Candidate, also when its batch was set aside in between.
func TestSupersededReleaseDoesNotHoldTheTarget(t *testing.T) {
	y := newYard(t)
	y.shut()
	id := y.pair()
	y.accept(id)
	y.settle()
	if s := y.state(id); len(s.Releases) != 1 || s.Releases[0].Execution != "" {
		t.Fatalf("want one Release that waits for the window: %v", s.Releases)
	}
	member := func(design string) string { return y.state(design).Candidates[0].Revision }
	y.edit(id, func(s *state) { s.assign(s.change(combinationChange), "replacement") })
	y.resolved(id, member("list"), member("notes"), nil)
	y.everything(true)
	y.hold("list")
	y.design("third", member("notes"), nil)
	y.settle()
	y.wantStates("aside list notes; active third")
	y.ships("third", "#!/bin/sh\necho null\n")
	y.unhold()
	y.wantStates("active list notes; released third")
	y.ships(id, shippedList)
	y.wantStates("released list notes; released third")
	if r := y.state(id).release("merged"); installs(r) != 1 {
		t.Fatalf("want the newer Candidate installed: %v", r)
	}
}

// A batch does not take its target back while its destinations hold revisions
// that no single base contains. Its owner learns what would help.
func TestUnrelatedDestinationsKeepABatchAside(t *testing.T) {
	const moreList = "#!/bin/sh\necho '[]' # more\n"
	y := newYard(t)
	y.staged("app", "rest")
	y.singleton(shippedList, "app", "rest")
	y.hold("list")
	y.quick("notes", otherList, "app")
	y.ships("notes", otherList)
	y.quick("more", moreList, "rest")
	y.publishTo("more", "rest")
	y.holds("rest", moreList)
	y.unhold()
	y.design("later", y.commit(y.state("notes").Candidates[0].Revision, map[string]string{"other": "later\n"}), nil)
	y.settle()
	y.wantStates("aside list; released notes; released more; active later")
	if b := y.lane().Batches[0]; !strings.Contains(b.Detail, "name a base in the policy") {
		t.Fatalf("the queue does not say what would help: %q", b.Detail)
	}
	if n := y.notices("list", "batch not placed"); n != 1 {
		t.Fatalf("want one notice, got %d", n)
	}
}

// A rollout can stop after the lane has read its record. The plan still waits
// for a decision then.
func TestStopDuringALanePassIsKept(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	y.install("app", oldList)
	y.publish("list")
	b := y.lane().Batches[0]
	b.State = batchAside
	if err := y.discardPlan(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	plan, err := y.state("list").rollout("list-candidate")
	if err != nil || plan == nil || plan.Stop == nil {
		t.Fatalf("the stopped rollout is gone before anybody decided: %v %v", plan, err)
	}
}

// Orrery stops after the lane has frozen two Designs and before their
// combination has a record. They are combined when they have the target again.
func TestCombinationStartsAfterItsBatchReturns(t *testing.T) {
	y := newYard(t)
	y.policy["base"] = "refs/heads/main"
	y.together()
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), nil)
	y.design("notes", y.commit(y.base, map[string]string{"notes": "two notes\n"}), nil)
	y.checked("list", "notes")
	l := y.lane()
	l.Repository = y.repo
	designs, err := y.designs(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	if err = y.approvePolicy(t.Context(), l.ShippingLane, designs); err != nil {
		t.Fatal(err)
	}
	if _, err = y.consider(t.Context(), l, designs); err != nil {
		t.Fatal(err)
	}
	if err = y.saveLane(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	y.tell("list", "wait", &v1.ShippingInstruction{Text: "Wait", Hold: true})
	y.design("third", y.commit(y.base, map[string]string{"list": otherList}), nil)
	y.checked("third")
	y.settle()
	y.wantStates("aside list notes; active third")
	y.ships("third", otherList)
	y.unhold()
	y.wantStates("active list notes; released third")
	id := y.lane().Batches[0].Id
	if s := y.state(id); len(s.Candidates) != 1 {
		t.Fatalf("the combination was never assembled: %v", s.History)
	}
	y.accept(id)
	y.settle()
	y.ships(id, shippedList)
}

// A Shipper ends with the Release that it was started for. No control brings
// it back for the next one, which starts its own once it has a plan.
func TestWithdrawnShipperStaysEnded(t *testing.T) {
	y := newYard(t)
	y.policy["base"] = "refs/heads/main"
	y.shut()
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), nil)
	y.everything(true)
	r := y.released("list")
	const event = "owner-answer"
	y.edit("list", func(s *state) {
		i := s.invocation(r.Execution)
		i.State, i.Status = ended, blocked
		s.Waits = append(s.Waits, &v1.Dependency{
			Recipient: i.Id, OperationId: "asked", Reason: &v1.Signal{Event: event},
		})
	})
	control := func(op string, apply func(*state) error) error {
		return y.Controller.write(t.Context(), owner, &v1.ControlRequest{DesignId: "list", OperationId: op},
			new(v1.ControlResponse), apply)
	}
	retry := func(s *state) error { return s.retry(r.Execution) }
	y.hold("list")
	y.quick("notes", otherList, "app")
	y.wantStates("aside list; active notes")
	refusedWith(t, control("aside", retry), "current execution")

	y.ships("notes", otherList)
	y.everything(false)
	y.unhold()
	y.wantStates("active list; released notes")
	refusedWith(t, control("waiting", retry), "current execution")
	if err := control("answer", func(s *state) error { return s.signal(&v1.Signal{Event: event}) }); err != nil {
		t.Fatal(err)
	}
	if next := y.released("list"); next.Execution != "" {
		t.Fatalf("an earlier Shipper carries a Release without a plan: %v", next)
	}
	y.tell("list", "reopen", &v1.ShippingInstruction{Text: "Now", IgnoreWindows: true, Repository: true})
	y.settle()
	if e := y.publish("list"); !e.Confirmed || e.Health != healthy {
		t.Fatalf("want a verified installation: %v", e)
	}
}
