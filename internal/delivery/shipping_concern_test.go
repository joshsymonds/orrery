package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/rollout"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// What the audience takes off is not written, even if the owner had permitted
// it. The operation stays and goes on when the resource is required again.
func TestDeferredResourceIsLeftAlone(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.set("web", "v1")
	w.set("ready", "ok")
	w.agree()
	w.owing("service:api", "service:web")
	w.shipping("api", w.proposal("api", "service", "api", "deploy", "v1", "v2"))
	w.shipping("web", w.looks(w.proposal("web", "service", "web", "deploy", "v1", "v2"), "ready"))
	w.amend("list", "later", "service:web", v1.AudienceState_AUDIENCE_STATE_DEFERRED)
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api", "deploy service web")
	w.settle()
	w.in("list", "api", transitionDone, "")
	w.in("list", "web", transitionWaiting, "no Design wants a change of service:web")
	w.writes(1)
	w.has("web", "v1")
	if r := w.released("list"); r.Health == "pending" {
		t.Fatalf("an operation that nobody wants keeps the health open: %v", r)
	}
	w.amend("list", "now", "service:web", v1.AudienceState_AUDIENCE_STATE_REQUIRED)
	w.skew += 2 * lookAgain
	w.settle()
	w.in("list", "web", transitionDone, "")
	w.writes(2)
	if scope := w.scope("list"); !scope.Released {
		t.Fatalf("something is still owed: %v", scope)
	}
}

// A hold of everything holds what has a path for a name. A permission of
// everything does not reach that far.
func TestHoldOfEverythingHoldsPaths(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.agree()
	w.start("list")
	w.permit("list", "all", &v1.ShippingInstruction{}, "deploy service *")
	w.permit("list", "stop", &v1.ShippingInstruction{Hold: true}, "deploy service *")
	a, err := w.approvals(t.Context(), w.state("list"))
	if err != nil {
		t.Fatal(err)
	}
	for id, permitted := range map[string]bool{"api": true, "group/api": false} {
		change := w.change("service", id, "deploy", "v1", "v2")
		for _, i := range a.standing {
			if want := i.Hold || permitted; names(i, change) != want {
				t.Errorf("%s covers %s: %v, want %v", i.Id, id, !want, want)
			}
		}
	}
}

// A command that the owner defined for one Design replaces nothing in another
// one, and the last definition counts.
func TestBindingBelongsToItsDesign(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.set("web", "v1")
	w.agree()
	w.start("list")
	w.start("notes")
	for _, op := range []string{"first", "second"} {
		w.permit("list", op, &v1.ShippingInstruction{Binding: &v1.CommandBinding{
			Id: "read", Command: []string{"./tools/read-" + op},
		}})
	}
	for design, want := range map[string]string{"list": "./tools/read-second", "notes": "./tools/read"} {
		a, err := w.approvals(t.Context(), w.state(design))
		if err != nil {
			t.Fatal(err)
		}
		if b, known := a.binding("read"); !known || b.Command[0] != want {
			t.Errorf("%s reads with %q, want %q", design, b.Command, want)
		}
	}
	w.permit("notes", "go", &v1.ShippingInstruction{}, "deploy service web")
	w.propose("notes", w.plan("web", w.change("service", "web", "deploy", "v1", "v2")))
	w.settle()
	w.in("notes", "web", transitionDone, "")
}

// Permissions and commands for a repository decide nothing about when work
// ships, and neither does withdrawing them.
func TestPermissionMakesNoQueue(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), nil)
	for _, i := range []*v1.ShippingInstruction{
		{Text: "command", Binding: &v1.CommandBinding{Id: "read", Command: []string{"cat"}}},
		{Text: "permission", Effects: []*v1.EffectGrant{{Kind: "service", Id: "api", Action: "deploy"}}},
		{Text: "withdrawal", Withdraw: "command"},
	} {
		i.Repository = true
		if err := y.instruct(i.Text, i); err != nil {
			t.Fatal(err)
		}
	}
	y.settle()
	if l := y.lane(); len(l.Batches) != 0 || l.entered() {
		t.Fatalf("the project has a queue: %v", l.Batches)
	}
	if e := y.publish("list"); !e.Confirmed {
		t.Fatalf("the work waits: %v", e)
	}
}

// picky fails on one accepted commit.
type picky struct {
	signer

	fails string
}

func (p *picky) Suitable(ctx context.Context, repository, policy, revision string) (bool, error) {
	if revision == p.fails {
		return false, errors.New("exit status 9")
	}
	return p.signer.Suitable(ctx, repository, policy, revision)
}

// A tool of the project that fails on one commit holds up only that commit.
func TestUnexaminedCommitHoldsNobodyElse(t *testing.T) {
	y := newYard(t)
	tool := new(picky)
	y.Integrator = tool
	y.agree()
	first := y.commit(y.base, map[string]string{"list": shippedList})
	tool.fails = first
	y.design("list", first, y.to("app"))
	y.settle()
	second := y.sign(y.git("rev-parse", y.commit(y.base, map[string]string{"notes": "two\n"})+"^{tree}"), y.base)
	y.design("notes", second, y.to("app"))
	y.settle()
	if e := y.publish("notes"); !e.Confirmed {
		t.Fatalf("the other work waits: %v", e)
	}
	notices := func() (n int) {
		for _, one := range y.state("list").Notices {
			if strings.Contains(one.Cause, "not placed") {
				n++
			}
		}
		return n
	}
	y.skew += 2 * lookAgain
	y.settle()
	if n := notices(); n != 1 {
		t.Fatalf("the owner was told %d times", n)
	}
	tool.fails = ""
	y.skew += 2 * lookAgain
	y.settle()
	// The batch that waits for the commit keeps its place and is examined
	// again. Once the tool answers, it has a host.
	var waiting *v1.ShippingBatch
	for _, b := range y.lane().Batches {
		if unfinished(b) && b.Members[0].Design == "list" {
			waiting = b
		}
	}
	if waiting == nil || waiting.Host == "" {
		t.Fatalf("the commit was not examined again: %v", y.lane().Batches)
	}
}

// Once every destination that is still wanted has its change, a shared Release
// is complete.
func TestDroppedServiceCompletesACombination(t *testing.T) {
	w := newSite(t)
	w.queued("canary", "api")
	w.serves("list", map[string]string{"list": shippedList}, "canary", "api")
	w.serves("notes", map[string]string{"notes": "two notes\n"}, "canary", "api")
	for _, design := range []string{"list", "notes"} {
		w.edit(design, func(s *state) {
			s.agreement().Publication, s.agreement().Audience = publicationRequired, "both services"
		})
	}
	for _, design := range []string{"list", "notes"} {
		if err := w.audience(design, "everything-"+design, &v1.AudienceDecision{
			Source: "the project's services", Members: []*v1.AudienceMember{
				{Target: "service:canary", State: v1.AudienceState_AUDIENCE_STATE_REQUIRED},
				{Target: "service:api", State: v1.AudienceState_AUDIENCE_STATE_REQUIRED},
			},
		}); err != nil {
			t.Fatal(err)
		}
	}
	id := w.lane().Batches[0].Id
	w.placed = append(w.placed, id)
	w.accept(id)
	w.settle()
	for _, design := range []string{"list", "notes"} {
		w.permit(design, "go-"+design, &v1.ShippingInstruction{}, "deploy service canary")
	}
	w.propose(id, w.plan("canary", w.change("service", "canary", "deploy", "v1", "v2")))
	w.settle()
	w.writes(1)
	for _, design := range []string{"list", "notes"} {
		w.amend(design, "not-"+design, "service:api", v1.AudienceState_AUDIENCE_STATE_EXCLUDED)
	}
	w.settle()
	if r := w.released(id); !r.Released || len(r.Dropped) != 1 {
		t.Fatalf("the shared Release is still open: %v", r)
	}
	if b := w.lane().Batches[0]; b.State != batchReleased {
		t.Fatalf("the batch is not over: %v", b)
	}
}

// What a command printed can hold anything, so no alert repeats it.
func TestAlertOmitsWhatACommandPrinted(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.write("tools/change", "#!/bin/sh\necho customer 4711\nexit 7\n")
	w.agree()
	w.owing("service:api")
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api")
	w.shipping("api", w.proposal("api", "service", "api", "deploy", "v1", "v2"))
	if one := w.transition("list", "api"); !strings.Contains(one.Detail, "4711") {
		t.Fatalf("the record does not explain the failure: %v", one)
	}
	alerts := w.state("list").Incidents
	if len(alerts) == 0 {
		t.Fatal("nobody hears of the failure")
	}
	for _, i := range alerts {
		if strings.Contains(i.String(), "4711") || !strings.Contains(i.Observed, "exited with 7") {
			t.Errorf("the alert says %v", i)
		}
	}
}

// A resource that is away is looked at again and again. Those looks are no
// news for the Designs that share the Release.
func TestRepeatedLooksAreNoHistory(t *testing.T) {
	w := newSite(t)
	w.queued("canary")
	w.serves("list", map[string]string{"list": shippedList}, "canary")
	w.serves("notes", map[string]string{"notes": "two notes\n"}, "canary")
	w.settle()
	id := w.lane().Batches[0].Id
	w.placed = append(w.placed, id)
	w.accept(id)
	w.settle()
	for _, design := range []string{"list", "notes"} {
		w.permit(design, "go-"+design, &v1.ShippingInstruction{}, "deploy service canary")
	}
	if err := os.Remove(filepath.Join(w.world, "canary")); err != nil {
		t.Fatal(err)
	}
	w.propose(id, w.plan("canary", w.change("service", "canary", "deploy", "v1", "v2")))
	w.settle()
	w.in(id, "canary", transitionWaiting, "exited with")
	version := w.state("list").version
	l := w.ledgerOf(id)
	l.Transitions[0].Wait.Until = time.Now().Add(-time.Second)
	due, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	w.edit(id, func(s *state) { s.record.Ledgers[s.Candidates[0].Submission.Id] = due })
	w.settle()
	if !w.ledgerOf(id).Transitions[0].Wait.Until.After(time.Now()) {
		t.Fatal("the resource was not looked at again")
	}
	if now := w.state("list").version; now != version {
		t.Fatalf("a look that found nothing new changed the member from version %d to %d", version, now)
	}
}

// A read that takes too long is ended, and leaves no files behind.
func TestReadThatRunsOutLeavesNothing(t *testing.T) {
	w := newSite(t)
	w.write("tools/read", "#!/bin/sh\nexec sleep 60\n")
	w.agree()
	w.start("list")
	s := w.state("list")
	h := &operations{shipment{c: w.Controller, s: s, r: s.release("list-candidate"), k: s.Candidates[0]}}
	a, err := w.approvals(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	read, _ := a.binding("read")
	call := rollout.Call{Binding: read, Args: []string{"never"}}
	j := h.job(call, "read-slow", call.Argv(), time.Minute)
	if _, err = w.runOnce(t.Context(), j, 2*time.Second); err == nil {
		t.Fatal("the read did not run out")
	}
	if left, statErr := os.Stat(j.Dir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("the checkout of the read is still there: %v, %v", left, statErr)
	}
}

// A permission for one destination covers no other one, whatever its pattern is.
func TestEffectsStayAtTheirDestination(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.set("web", "v1")
	w.agree()
	w.start("list")
	w.permit("list", "one", &v1.ShippingInstruction{Destination: "service:api"}, "deploy service *")
	w.propose("list", w.plan("web", w.change("service", "web", "deploy", "v1", "v2")))
	w.propose("list", w.plan("api", w.change("service", "api", "deploy", "v1", "v2")))
	w.settle()
	w.in("list", "web", transitionWaiting, "permitted to deploy service:web")
	w.in("list", "api", transitionDone, "")
	w.has("web", "v1")
}

// Whatever a Release lacks reaches it, also when it was already complete.
func TestCompleteReleaseTakesUpWhatIsOwedNow(t *testing.T) {
	complete := func(t *testing.T, resources ...string) *site {
		t.Helper()
		w := newSite(t)
		w.policy = nil
		w.set("api", "v1")
		w.agree()
		w.owing(resources...)
		w.edit("list", func(s *state) { s.agreement().Artifact = "list" })
		for id, b := range map[string]*v1.CommandBinding{
			"tools": {
				Id: "change", Command: []string{"./tools/change", w.world}, Enforces: true, Synchronous: true,
				Writes: []*v1.EffectReach{{Kind: "service", Id: "*", Action: "deploy"}},
			},
			"reads": {Id: "read", Command: []string{"./tools/read"}},
		} {
			w.tell("list", id, &v1.ShippingInstruction{Text: "Use this", Binding: b})
		}
		w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service *")
		w.shipping("api", w.proposal("api", "service", "api", "deploy", "v1", "v2"))
		w.returns(released)
		if !w.released("list").Released {
			t.Fatalf("the service is not released: %v", w.released("list"))
		}
		return w
	}
	t.Run("a service", func(t *testing.T) {
		w := complete(t, "service:api")
		w.set("web", "v1")
		before := w.count(shipper)
		w.amend("list", "more", "service:web", v1.AudienceState_AUDIENCE_STATE_REQUIRED)
		if r := w.released("list"); r.Released || w.count(shipper) != before+1 {
			t.Fatalf("nobody ships the other service: %v", r)
		}
		w.shipping("web", w.proposal("web", "service", "web", "deploy", "v1", "v2"))
		w.has("web", "v2")
		if !w.scope("list").Released {
			t.Fatalf("something is still owed: %v", w.scope("list"))
		}
	})
	t.Run("a file", func(t *testing.T) {
		w := complete(t, "service:api")
		w.amend("list", "more", w.target("app"), v1.AudienceState_AUDIENCE_STATE_REQUIRED)
		if err := w.grant("file", false, "app"); err != nil {
			t.Fatal(err)
		}
		w.settle()
		w.publish("list")
		w.settle()
		w.holds("app", shippedList)
		if !w.scope("list").Released {
			t.Fatalf("something is still owed: %v", w.scope("list"))
		}
	})
}

// An incident offers the owner only a grant that Orrery can carry out.
func TestOfferedGrantIsAccepted(t *testing.T) {
	for name, artifact := range map[string]string{"with an executable": "list", "without one": ""} {
		t.Run(name, func(t *testing.T) {
			w := newSite(t)
			w.policy = nil
			w.agree()
			w.owing(w.target("app"))
			w.edit("list", func(s *state) {
				s.agreement().Artifact = artifact
				delete(s.agreement().Profiles, shipper)
			})
			w.returns(blocked)
			w.settle()
			offered := w.incident("list").Actions
			n := slices.IndexFunc(offered, func(a *v1.IncidentAction) bool { return a.GetGrant() != nil })
			if artifact == "" {
				if n >= 0 {
					t.Fatalf("there is nothing to install: %v", offered[n])
				}
				return
			}
			if n < 0 {
				t.Fatalf("no grant is offered: %v", w.incident("list"))
			}
			if err := w.answers("grant", offered[n]); err != nil {
				t.Fatal(err)
			}
			w.settle()
			w.publish("list")
			w.settle()
			w.holds("app", shippedList)
		})
	}
}

// A correction leaves what is already public in place. The Shipper of that
// Release can still take it back, and can do nothing else with it.
func TestCorrectedReleaseCanBeTakenBack(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.set("web", "v1")
	w.agree()
	w.owing("service:api", "service:web")
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service *", "restore service *")
	w.shipping("api", w.proposal("api", "service", "api", "deploy", "v1", "v2"))
	w.has("api", "v2")
	may := func() bool {
		s := w.state("list")
		i := s.invocation(s.release(releaseID).Execution)
		i.State = running
		return s.permits(i, &v1.ActRequest{Generation: s.Generation, Action: &v1.ActRequest_Transition{}})
	}
	w.edit("list", func(s *state) { s.Changes[0].Candidate = "" })
	if !may() {
		t.Fatal("nobody can take back what the corrected Candidate left")
	}
	_, err := w.ships("web", w.proposal("web", "service", "web", "deploy", "v1", "v2"))
	refusedWith(t, err, "while its Candidate stays accepted")
	back := w.proposal("back", "service", "api", "restore", "v2", "v1")
	back.Restores = "api"
	w.shipping("back", back)
	w.has("api", "v1")
	if may() {
		t.Fatal("the Shipper outlives what it could take back")
	}
}
