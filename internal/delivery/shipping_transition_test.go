package delivery

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/delivery/assurance"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// owing has one accepted Design whose owner is owed the named resources, and
// the Shipper that investigates how to publish them.
func (w *site) owing(resources ...string) {
	w.t.Helper()
	w.placed = append(w.placed, "list")
	w.design("list", w.commit(w.base, map[string]string{"list": shippedList}), func(d *v1.Design) {
		d.Agreements[0].Destinations, d.Agreements[0].Artifact = nil, ""
		d.Agreements[0].Publication, d.Agreements[0].Audience = publicationRequired, "everybody who uses it"
	})
	w.settle()
	e := &v1.AudienceDecision{Source: "the project's services"}
	for _, one := range resources {
		e.Members = append(e.Members, &v1.AudienceMember{Target: one, State: v1.AudienceState_AUDIENCE_STATE_REQUIRED})
	}
	w.decides("audience", &v1.ActRequest{Action: &v1.ActRequest_Audience{Audience: e}})
}

// tool records one decision of the Shipper, who keeps running.
func (w *site) tool(role, op string, m *v1.ActRequest) (*v1.ActResponse, error) {
	w.t.Helper()
	gate := w.gate("list")
	gate.Lock()
	defer gate.Unlock()
	s := w.state("list")
	m.OperationId = op
	out := &v1.ActResponse{Id: op}
	n := len(s.Invocations) - 1
	for n >= 0 && s.Invocations[n].Role != role {
		n--
	}
	if role == director {
		return out, w.Controller.act(w.t.Context(), s, s.invocation(s.DirectorSession), m, out)
	}
	if n < 0 {
		w.t.Fatalf("there is no %s", role)
	}
	s.Invocations[n].State = running
	if err := w.Controller.act(w.t.Context(), s, s.Invocations[n], m, out); err != nil {
		return nil, err
	}
	return out, w.save(w.t.Context(), s)
}

func (w *site) decides(op string, m *v1.ActRequest) *v1.ActResponse {
	w.t.Helper()
	out, err := w.tool(shipper, op, m)
	if err != nil {
		w.t.Fatal(err)
	}
	w.settle()
	return out
}

// directed acknowledges outstanding notices for the conversation.
func (w *site) directed() bool {
	w.t.Helper()
	found := false
	w.edit("list", func(s *state) {
		for _, i := range s.Notices {
			if i.Recipient == s.DirectorSession && !i.Acknowledged {
				i.Acknowledged, found = true, true
			}
		}
	})
	return found
}

func (w *site) proposal(id, kind, name, action, from, to string) *v1.TransitionProposal {
	return &v1.TransitionProposal{
		Id: id, Reason: "The plan's next step", DeadlineSeconds: 60,
		Apply: &v1.CommandUse{Binding: "change", Args: []string{name, from, to}},
		Changes: []*v1.ProposedChange{{
			Kind: kind, Id: name, Action: action, Expect: from, Desired: to,
			Read: &v1.CommandUse{Binding: "read", Args: []string{filepath.Join(w.world, name)}},
		}},
	}
}

// ships has the current Shipper propose an operation by its own tool.
func (w *site) ships(op string, p *v1.TransitionProposal) (string, error) {
	w.t.Helper()
	out, err := w.tool(shipper, op, &v1.ActRequest{Action: &v1.ActRequest_Transition{Transition: p}})
	if err != nil {
		return "", err
	}
	w.settle()
	return out.Id, nil
}

func (w *site) shipping(op string, p *v1.TransitionProposal) string {
	w.t.Helper()
	id, err := w.ships(op, p)
	if err != nil {
		w.t.Fatal(err)
	}
	return id
}

func (w *site) awaits(op, event string) {
	w.t.Helper()
	w.decides(op, &v1.ActRequest{Action: &v1.ActRequest_Wait{
		Wait: &v1.WaitRequest{Event: event, Detail: "The operation has to end"},
	}})
	w.returns(blocked)
}

func (w *site) looks(p *v1.TransitionProposal, probe string) *v1.TransitionProposal {
	p.Probes = append(p.Probes, &v1.ProposedProbe{
		Name: probe, Expect: "ok", Run: &v1.CommandUse{Binding: "read", Args: []string{filepath.Join(w.world, probe)}},
	})
	return p
}

// A project without a file to install is shipped by its own commands: the
// Shipper finds what is approved, proposes a canary, is told when it ended,
// and goes on with production once the claim that its plan names is met.
func TestShipperCarriesAnAdaptivePlan(t *testing.T) {
	w := newSite(t)
	inbox := w.alerted()
	w.set("canary", "v1")
	w.set("api", "v1")
	w.set("smoke", "ok")
	w.agree()
	w.owing("service:canary", "service:api")

	seen := w.assured()
	if len(seen.Bindings) != 2 || seen.Bindings[0].Id != "change" || len(seen.Bindings[0].Writes) != 4 {
		t.Fatalf("the Shipper cannot see what is approved: %v", seen.Bindings)
	}
	w.decides("plan", &v1.ActRequest{Action: &v1.ActRequest_Plan{Plan: &v1.ReleasePlan{
		Outcome: "Version 2 serves everybody", Reason: "One service first",
		Claims: []*v1.ReleaseClaim{{Id: "canary", Expected: "The canary serves saves"}},
		Steps: []*v1.PlanStep{
			{Id: "first", Action: "Deploy the canary", Resources: []string{"service:canary"}},
			{Id: "rest", Action: "Deploy the API", Resources: []string{"service:api"}, Requires: []string{"canary"}},
		},
	}}})
	canary := w.looks(w.proposal("canary", "service", "canary", "deploy", "v1", "v2"), "smoke")
	first := w.shipping("canary", canary)
	w.writes(0)
	// The reply was lost, and somebody else asks after a restart.
	w.restart()
	w.Alerts = inbox
	if again := w.shipping("canary-again", canary); again != first {
		t.Fatalf("a repeated proposal is operation %s, not %s", again, first)
	}
	if r := w.released("list"); !r.Discovery || r.Released {
		t.Fatalf("a plan alone changed the Release: %v", r)
	}
	w.awaits("wait-canary", first)

	// The owner gets one question, and its answer is exactly the permission that is missing.
	i := w.incident("list")
	permit := action(t, i, "permit")
	grant := permit.GetShipping().GetEffects()
	if i.Condition != incidentAuthority || i.Destination != "service:canary" || len(i.Actions) != 1 ||
		len(grant) != 1 || grant[0].Action != "deploy" || grant[0].Id != "canary" {
		t.Fatalf("the incident does not ask for the permission: %v", i)
	}
	inbox.wantPages(1)
	before := w.shipper().Id
	if err := w.answers("permit", permit); err != nil {
		t.Fatal(err)
	}
	w.settle()
	w.writes(1)
	w.has("canary", "v2")
	if i = w.incident("list"); i.Resolved == 0 || len(inbox.open()) != 0 {
		t.Fatalf("the answered question stayed open: %v", i)
	}
	if w.shipper().Id == before {
		t.Fatal("the Shipper that waits for the canary was not resumed")
	}
	r := w.released("list")
	if r.Discovery || r.Released || r.Health != healthy {
		t.Fatalf("one of two services was called published: %v", r)
	}

	w.permit("list", "api", &v1.ShippingInstruction{}, "deploy service api")
	rest := w.proposal("api", "service", "api", "deploy", "v1", "v2")
	rest.After = []string{"canary"}
	second := w.shipping("api", rest)
	w.writes(1)
	w.in("list", "api", transitionWaiting, "claims are met: canary")
	if view := w.assured(); !strings.Contains(view.Steps[1].Held, "canary") || view.Steps[0].Held == "" {
		t.Fatalf("the steps do not say what holds them: %v", view.Steps)
	}
	w.probe("seen", "/bin/sh", "-c", "exit 0")
	w.decides("assure", &v1.ActRequest{Action: &v1.ActRequest_Assure{Assure: &v1.ReleaseAssessment{
		Claim: "canary", Standing: assurance.Met, Explanation: "Saves open", Observations: []string{"seen"},
	}}})
	w.writes(2)
	w.has("api", "v2")
	if r = w.released("list"); !r.Released || r.Health != healthy || !w.scope("list").Released {
		t.Fatalf("the published services are still owed: %v, %v", r, w.scope("list"))
	}
	if w.directed() {
		t.Fatal("the Director was started while the Shipper still works")
	}
	w.returns(released)
	if !w.directed() {
		t.Fatal("the Director did not hear of the publication")
	}

	// The same proposal of a settled operation, a restart and more passes write nothing.
	w.restart()
	if again := w.shipping("canary-settled", canary); again != first {
		t.Fatalf("a repeated proposal is operation %s, not %s", again, first)
	}
	canary.Changes[0].Desired = "v3"
	_, err := w.ships("canary-changed", canary)
	refusedWith(t, err, "transition canary is frozen")
	if n := len(w.ledgerOf("list").Transitions); n != 2 {
		t.Fatalf("%d transitions, want 2", n)
	}
	w.settle()
	w.writes(2)
	if first == second || w.directed() {
		t.Fatalf("the operations share one identity %s, or the Director was told again", first)
	}
}

// The Release goes on when its Shipper returned, and then tells the Director.
func TestDirectorHearsOfAnUnattendedOperation(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.agree()
	w.owing("service:api")
	w.shipping("api", w.proposal("api", "service", "api", "deploy", "v1", "v2"))
	w.returns(blocked)
	if !w.directed() {
		t.Fatal("the Director did not hear of the investigation")
	}
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api")
	w.settle()
	w.writes(1)
	if r := w.released("list"); !r.Released || !w.directed() {
		t.Fatalf("the Director did not hear of %v", r)
	}
	w.settle()
	if w.directed() {
		t.Fatal("the Director heard of it twice")
	}
}

// A planned operation that nothing but another decision can carry on is no
// secret: the Shipper that waits for it goes on, or the owner hears of it.
func TestNobodyWaitsForAnImpossibleOperation(t *testing.T) {
	planned := func(t *testing.T) (*site, *receiver, string) {
		t.Helper()
		w := newSite(t)
		inbox := w.alerted()
		w.set("api", "v1")
		w.agree()
		w.owing("service:api")
		w.permit("list", "hold", &v1.ShippingInstruction{Hold: true}, "deploy service api")
		w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api")
		operation := w.shipping("api", w.proposal("api", "service", "api", "deploy", "v1", "v2"))
		return w, inbox, operation
	}
	rebinds := func(w *site) {
		w.permit("list", "other", &v1.ShippingInstruction{Binding: &v1.CommandBinding{
			Id: "change", Command: []string{"./tools/change", w.world, "--safe"}, Enforces: true, Synchronous: true,
			Writes: []*v1.EffectReach{{Kind: "service", Id: "api", Action: "deploy"}},
		}})
		w.settle()
	}
	t.Run("the Shipper waits", func(t *testing.T) {
		w, _, operation := planned(t)
		w.awaits("wait-api", operation)
		before := w.shipper().Id
		w.settle()
		if w.shipper().Id != before {
			t.Fatal("a hold ended the wait")
		}
		rebinds(w)
		if w.shipper().Id == before {
			t.Fatal("the Shipper still waits for a command that cannot run any more")
		}
	})
	t.Run("the Shipper ended", func(t *testing.T) {
		w, inbox, _ := planned(t)
		w.returns(blocked)
		w.settle()
		if pages := len(inbox.open()); pages != 0 {
			t.Fatalf("the owner heard %d times of the owner's own hold", pages)
		}
		rebinds(w)
		i := w.incident("list")
		if i.Condition != incidentBlocked || i.Destination != "service:api" || i.Resolved != 0 ||
			!strings.Contains(i.Observed, "no longer approved") || len(inbox.open()) != 1 {
			t.Fatalf("the owner did not hear of it: %v", i)
		}
		action(t, i, "retry")
		w.tell("list", "undo", &v1.ShippingInstruction{Text: "As before", Withdraw: "other"})
		w.settle()
		if i = w.incident("list"); i.Resolved == 0 || len(inbox.open()) != 0 {
			t.Fatalf("the approval came back and the alert stayed: %v", i)
		}
	})
	t.Run("a claim is left", func(t *testing.T) {
		w := newSite(t)
		inbox := w.alerted()
		w.set("api", "v1")
		w.agree()
		w.owing("service:api")
		w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api")
		w.decides("plan", &v1.ActRequest{Action: &v1.ActRequest_Plan{Plan: &v1.ReleasePlan{
			Outcome: "Version 2 serves everybody", Reason: "Only what was seen",
			Claims: []*v1.ReleaseClaim{{Id: "seen", Expected: "Somebody saw it work"}},
			Steps: []*v1.PlanStep{
				{Id: "api", Action: "Deploy", Resources: []string{"service:api"}, Requires: []string{"seen"}},
			},
		}}})
		w.shipping("api", w.proposal("api", "service", "api", "deploy", "v1", "v2"))
		if n := len(inbox.open()); n != 0 {
			t.Fatalf("%d alerts while the Shipper works", n)
		}
		w.returns(blocked)
		w.settle()
		i := w.incident("list")
		if i.Resolved != 0 || i.Condition != incidentUnresolved || len(inbox.open()) != 1 {
			t.Fatalf("nobody can meet the claim and nobody hears of it: %v", i)
		}
		action(t, i, "retry")
		w.writes(0)
	})
}

// What others hold stays theirs: another role, another Shipper and an unknown
// command propose nothing.
func TestTransitionIsTheShippers(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.agree()
	w.owing("service:api")
	p := w.proposal("api", "service", "api", "deploy", "v1", "v2")
	w.edit("list", func(s *state) { s.direct("test", "test", s.agreement().Base).State = running })
	_, err := w.tool(director, "mine", &v1.ActRequest{Action: &v1.ActRequest_Transition{Transition: p}})
	refusedWith(t, err, "outside this role")
	foreign := w.proposal("api", "service", "api", "deploy", "v1", "v2")
	foreign.Apply.Binding = "anything"
	_, err = w.ships("foreign", foreign)
	refusedWith(t, err, "nobody has approved a binding anything")
	hidden := w.proposal("api", "service", "api", "deploy", "v1", "v2")
	hidden.Changes[0].Read = nil
	_, err = w.ships("hidden", hidden)
	refusedWith(t, err, "nobody has approved a binding")
	if len(w.released("list").Transitions) != 0 {
		t.Fatalf("a refused plan was kept: %v", w.released("list").Transitions)
	}
}

// A canary that fails stops the plan. The owner hears of it once, with the
// version that a published pin still offers to production. Restoring the
// canary leaves that open. Only a reversal of the pin, with a permission of
// its own and on top of what others added since, ends it.
func TestGuardedPinKeepsItsWarning(t *testing.T) {
	w := newSite(t)
	inbox := w.alerted()
	bindings, _ := w.policy["bindings"].([]any)
	change, _ := bindings[0].(map[string]any)
	writes, _ := change["writes"].([]any)
	change["writes"] = append(writes,
		map[string]any{
			"kind": "pin", "id": "fleet", "action": "publish", "optional": true,
			"exposes": []any{map[string]any{"resource": "service:main", "how": "an ordinary switch"}},
		},
		map[string]any{"kind": "pin", "id": "fleet", "action": "restore", "optional": true},
		map[string]any{"kind": "pin", "id": "fleet", "action": "reverse", "optional": true})
	w.set("fleet", "c1")
	w.set("canary", "v1")
	w.set("main", "v1")
	w.set("smoke", "down")
	w.agree()
	w.owing("service:canary", "service:main")
	w.permit(
		"list",
		"go",
		&v1.ShippingInstruction{},
		"publish pin fleet",
		"deploy service canary",
		"deploy service main",
	)
	w.shipping("pin", w.proposal("pin", "pin", "fleet", "publish", "c1", "c2"))
	canary := w.looks(w.proposal("canary", "service", "canary", "deploy", "v1", "v2"), "smoke")
	canary.After = []string{"pin"}
	operation := w.shipping("canary", canary)
	production := w.proposal("main", "service", "main", "deploy", "v1", "v2")
	production.After = []string{"canary"}
	w.shipping("main", production)
	w.writes(2)
	w.has("main", "v1")
	i := w.incident("list")
	if i.Id != operation+"/stopped/0" || i.Condition != incidentStopped || i.Destination != "service:canary" ||
		!slices.Equal(i.Published, []string{"pin:fleet", "service:canary"}) ||
		!slices.Equal(
			i.Untouched,
			[]string{"service:main"},
		) || len(i.Exposures) != 1 || i.Exposures[0].Resource != "service:main" {
		t.Fatalf("the incident is %v", i)
	}
	body := inbox.one().Body
	if !strings.Contains(body, "service:main can still pick this version up from pin:fleet by an ordinary switch") {
		t.Fatalf("the alert does not warn: %s", body)
	}
	inbox.wantPages(1)

	// Looking again is a choice, and finds the same. That is a new occurrence of the same alert.
	verify := action(t, i, "retry verification")
	if err := w.answers("again", verify); err != nil {
		t.Fatal(err)
	}
	w.settle()
	refusedWith(t, w.answers("late", verify), "over")
	w.writes(2)
	all := w.state("list").Incidents
	if len(all) != 2 || all[0].Resolved == 0 || all[1].Id != operation+"/stopped/1" || all[1].Resolved != 0 {
		t.Fatalf("incidents are %v", all)
	}

	restore := w.proposal("back", "service", "canary", "restore", "v2", "v1")
	restore.Restores = "canary"
	w.shipping("back", restore)
	w.permit("list", "back", &v1.ShippingInstruction{}, "restore service canary")
	w.settle()
	w.has("canary", "v1")
	if last := w.state("list").Incidents[1]; last.Resolved != 0 || len(last.Exposures) != 1 {
		t.Fatalf("the pin still offers the version: %v", last)
	}

	// Another commit landed on the shared branch, so the earlier state cannot come back.
	w.set("fleet", "c3")
	stale := w.proposal("unpin", "pin", "fleet", "restore", "c3", "c1")
	stale.Restores = "pin"
	_, err := w.ships("stale", stale)
	refusedWith(t, err, "may replace only what pin left")
	same := w.proposal("unpin", "pin", "fleet", "publish", "c3", "c4")
	same.Reverses = "pin"
	_, err = w.ships("same", same)
	refusedWith(t, err, "an action of its own")
	reverse := w.proposal("unpin", "pin", "fleet", "reverse", "c3", "c4")
	reverse.Reverses = "pin"
	w.shipping("unpin", reverse)
	w.has("fleet", "c3")
	w.in("list", "unpin", transitionWaiting, "permitted to reverse pin:fleet")
	w.permit("list", "unpin", &v1.ShippingInstruction{}, "reverse pin fleet")
	w.settle()
	w.has("fleet", "c4")
	w.has("main", "v1")
	for _, one := range w.state("list").Incidents {
		if one.Resolved == 0 {
			t.Fatalf("an incident outlives its cause: %v", one)
		}
	}
	if last := w.state("list").Incidents[1]; !last.Recovered || !strings.Contains(last.Resolution, "service:canary") {
		t.Fatalf("the recovery is not explained: %v", last)
	}
	if r := w.released("list"); r.Released || w.scope("list").Released {
		t.Fatalf("what was taken back is called published: %v", r)
	}
	w.writes(4)
	if l := w.ledgerOf("list"); len(l.Exposures()) != 0 {
		t.Fatalf("the ledger still exposes %v", l.Exposures())
	}
	last := new(v1.Effect)
	for _, e := range w.released("list").Attempts {
		if e.Destination == "service:canary" {
			last = e
		}
	}
	if !last.Rollback || !last.Confirmed {
		t.Fatalf("the latest effect at the canary is %v, want its restoration", last)
	}
}

// hurried is a clock on which every wait is over at once.
type hurried struct{ clock.Clock }

func (h hurried) AfterFunc(_ time.Duration, f func()) func() bool {
	f()
	return func() bool { return false }
}

// A Shipper proposes its plan step by step without being told to come back
// because the last step is still being read. A command that keeps running does
// refuse the next decision.
func TestProposalWaitsForTheLastOne(t *testing.T) {
	w := newSite(t)
	w.set("canary", "v1")
	w.agree()
	w.owing("service:canary")
	m := &v1.ActRequest{DesignId: "list", Action: &v1.ActRequest_Transition{
		Transition: w.proposal("canary", "service", "canary", "deploy", "v1", "v2"),
	}}
	s := w.state("list")
	actor, key := s.Invocations[len(s.Invocations)-1].Id, operatingKey("list", "list-candidate")
	over := make(chan struct{})
	w.underway.Store(key, over)
	tries := 0
	decide := func() error {
		tries++
		_, err := w.tool(shipper, "canary", m)
		return err
	}
	patient := w.intervals
	w.intervals = hurried{patient}
	refusedWith(t, w.between(t.Context(), m, actor, decide), "propose when it ends")
	w.intervals = patient
	if err := w.between(t.Context(), m, actor, func() error {
		err := decide()
		if tries == 2 {
			w.underway.Delete(key)
			close(over)
		}
		return err
	}); err != nil || tries != 3 {
		t.Fatalf("the proposal was not taken up after the last one, in %d tries: %v", tries, err)
	}
	// Repeating it records nothing, so it does not wait for its own command.
	w.underway.Store(key, make(chan struct{}))
	out, err := w.tool(shipper, "canary-again", m)
	if want := w.ledgerOf("list").Transitions[0].Operation; err != nil || out.Id != want {
		t.Fatalf("a repeated proposal gave %v, %v, want operation %s", out, err, want)
	}
}

// One audience can need a file and a service. The authority for the file comes
// while the service waits for its own, and neither loses what the other did.
func TestFilesJoinGuardedOperations(t *testing.T) {
	for name, staged := range map[string]bool{"in the queue": true, "without a queue": false} {
		t.Run(name, func(t *testing.T) {
			w := newSite(t)
			w.set("api", "v1")
			if staged {
				w.policy["stages"] = []any{w.stage("local", "app")}
			} else {
				w.policy = nil
			}
			w.agree()
			w.owing("service:api", w.target("app"))
			if !staged {
				w.tell("list", "tools", &v1.ShippingInstruction{Text: "Use this", Binding: &v1.CommandBinding{
					Id: "change", Command: []string{"./tools/change", w.world}, Enforces: true, Synchronous: true,
					Writes: []*v1.EffectReach{{Kind: "service", Id: "api", Action: "deploy"}},
				}})
				w.tell("list", "reads", &v1.ShippingInstruction{Text: "And this", Binding: &v1.CommandBinding{
					Id: "read", Command: []string{"./tools/read"},
				}})
			}
			w.edit("list", func(s *state) { s.agreement().Artifact = "list" })
			operation := w.shipping("api", w.proposal("api", "service", "api", "deploy", "v1", "v2"))
			w.returns(blocked)
			if err := w.grant("file", false, "app"); err != nil {
				t.Fatal(err)
			}
			w.settle()
			r := w.released("list")
			if r.Discovery || !slices.Equal(r.Destinations, w.paths("app")) || len(r.Transitions) != 1 ||
				r.Transitions[0].OperationId != operation || (r.Batch != "") != staged {
				t.Fatalf("the grant lost the planned operation: %v", r)
			}
			w.publish("list")
			w.settle()
			w.holds("app", shippedList)
			w.writes(0)
			if scope := w.scope("list"); w.released("list").Released || scope.Released || len(scope.Outstanding) != 1 {
				t.Fatalf("the service is not owed: %v", scope)
			}
			s := w.state("list")
			unplanned := s.release("list-candidate")
			unplanned.Transitions = nil
			if !s.expects(unplanned) || s.confirmed(t.Context(), unplanned, "") {
				t.Fatal("the file alone let a Release without a proposed service operation hand off")
			}
			w.permit("list", "service", &v1.ShippingInstruction{}, "deploy service api")
			w.settle()
			w.writes(1)
			w.has("api", "v2")
			r = w.released("list")
			if scope := w.scope("list"); !scope.Released || !r.Released || len(r.Attempts) != 2 {
				t.Fatalf("not everything is accounted for: %v, %v", scope, r)
			}
			w.returns(released)
			if err := w.closes("list", &v1.Fulfillment{Releases: []string{releaseID}}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A Shipper's rollout decision that names no Candidate is answered for the
// Release it is sent to, and the request itself stays as it was received. A
// repeat of the request hashes the same message, so its receipt still matches.
func TestRolloutRequestIsNotRewritten(t *testing.T) {
	w := newSite(t)
	w.set("canary", "v1")
	w.agree()
	w.owing("service:canary")
	key := operatingKey("list", "list-candidate")
	w.underway.Store(key, make(chan struct{}))
	m := &v1.ActRequest{DesignId: "list", Action: &v1.ActRequest_Rollout{
		Rollout: &v1.RolloutDecision{Transition: "canary", Reason: "Retry"},
	}}
	_, err := w.tool(shipper, "retry", m)
	refusedWith(t, err, operationRuns)
	if got := m.GetRollout().GetCandidate(); got != "" {
		t.Fatalf("the request now names %q; a repeat would hash another message", got)
	}
	w.underway.Delete(key)
}

// A rollout decision without a Candidate waits for the operation of its own
// Release, as a proposal does, and is taken up once that operation ends.
func TestRolloutWaitsForItsOwnOperation(t *testing.T) {
	w := newSite(t)
	w.set("canary", "v1")
	w.agree()
	w.owing("service:canary")
	s := w.state("list")
	actor, key := s.Invocations[len(s.Invocations)-1].Id, operatingKey("list", "list-candidate")
	over := make(chan struct{})
	w.underway.Store(key, over)
	m := &v1.ActRequest{DesignId: "list", Action: &v1.ActRequest_Rollout{
		Rollout: &v1.RolloutDecision{Transition: "canary", Reason: "Retry"},
	}}
	tries := 0
	decide := func() error {
		tries++
		_, err := w.tool(shipper, "retry", m)
		return err
	}
	patient := w.intervals
	w.intervals = hurried{patient}
	refusedWith(t, w.between(t.Context(), m, actor, decide), operationRuns)
	w.intervals = patient
	err := w.between(t.Context(), m, actor, func() error {
		err := decide()
		if tries == 2 {
			w.underway.Delete(key)
			close(over)
		}
		return err
	})
	if err == nil || strings.Contains(err.Error(), operationRuns) || tries != 3 {
		t.Fatalf("the decision was not taken up after its operation ended, in %d tries: %v", tries, err)
	}
}
