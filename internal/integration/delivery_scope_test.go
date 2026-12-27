package integration_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// refused asks for an action that the controller must refuse, and says why.
func (d *deliveryPeer) refused(t *testing.T, id, action string, value any, want string) {
	t.Helper()
	said := d.run(t, fields{"tool": "delivery_act", "input": fields{
		"designId": "list", "operationId": id, "generation": d.generation, action: value,
	}}, false)
	if !strings.Contains(said, want) {
		t.Fatalf("%s was refused with %q, want %q", action, said, want)
	}
}

func (p *deliveryProject) agreed(t *testing.T, a map[string]any) {
	t.Helper()
	if code, body := p.request(t, "Agree", a); code != 200 {
		t.Fatalf("agree got %d %s", code, body)
	}
}

func (p *deliveryProject) commissioned(t *testing.T, d *deliveryPeer) {
	t.Helper()
	d.act(t, "commission", "commission", fields{
		"id": "render", "objective": "Repair empty list", "blueprints": []string{"empty"}, "owned": []string{"list"},
		"target": "Accepted",
	})
	d.finish(t, "done", "Commissioned")
}

func (p *deliveryProject) candidate(t *testing.T) {
	t.Helper()
	e := p.next(t, "Engineer", "commission")
	e.commit(t, repairList)
	e.act(t, "submit", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Repaired")
	p.next(t, "Reviewer", "candidate").finish(t, "accepted", "Conforms")
}

// Every Change targets Accepted and passes Review, in a project without an
// artifact, a policy, a grant or a Shipper profile. The agreed publication is
// still owed, and somebody looks for a route. The Design closes only once the
// owner agrees that it ends at acceptance.
func TestScopePublicationObligation(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	a := p.agreement()
	a["publication"], a["audience"] = "PUBLICATION_REQUIRED", "production"
	a["profiles"] = map[string]string{
		"Director": "example-peer", "Engineer": "example-peer", "Reviewer": "example-peer",
	}
	delete(a, "artifact")
	delete(a, "destinations")
	p.agreed(t, a)
	p.commissioned(t, p.next(t, "Director", "agreement"))
	p.candidate(t)

	turns := map[string]*deliveryPeer{}
	for range 2 {
		peer := p.next(t, "", "")
		for _, role := range []string{"Director", "Shipper"} {
			if strings.Contains(peer.Prompt, "# Role: "+role) {
				turns[role] = peer
			}
		}
	}
	director, shipper := turns["Director"], turns["Shipper"]
	if director == nil || shipper == nil || !strings.Contains(shipper.Prompt, "Cause: discover") {
		t.Fatalf("want the Director's judgment and an investigation: %v", turns)
	}
	shipper.refused(t, "write", "publish", p.target, "authorized destination")
	shipper.act(t, "who", "audience", fields{"source": "deploy.yml", "members": []fields{
		{"target": "production", "state": "AUDIENCE_STATE_REQUIRED"},
	}})
	shipper.finish(t, "blocked", "The workflow deploy.yml publishes this. It needs a grant.")
	done := fields{"explanation": "Everything is accepted"}
	director.refused(
		t,
		"early",
		"fulfill",
		done,
		"publication is still owed: production does not have the accepted work",
	)
	view := p.shipping(t)
	owed := false
	for _, o := range view.Obligations {
		owed = owed || o.Owed == "release" && o.Change == "render" && o.Destination == "production"
	}
	if s := view.Scopes[0]; !owed || s.Released || !s.Stated || !s.Resolved || s.Audience != "production" {
		t.Fatalf("inspection lost what is owed: %v", view)
	}
	// The Director is still running. Read the investigation on this turn
	// before finishing so the notice cannot race a replacement Director.
	director.notice(t, "publication investigated", shipper.Session, "It needs a grant.")
	director.finish(t, "done", "Asked the owner for a grant")
	p.returned(t, director.Session)
	if _, err := os.Stat(p.target); !os.IsNotExist(err) {
		t.Fatal("an investigation wrote something")
	}

	a["operationId"], a["expectedGeneration"], a["publication"] = "enough", "1", "PUBLICATION_ACCEPTANCE_ONLY"
	delete(a, "audience")
	p.agreed(t, a)
	last := p.next(t, "Director", "amendment")
	last.generation = 2
	last.act(t, "keep", "retain", fields{
		"subject": fields{"kind": "SUBJECT_KIND_CANDIDATE", "id": "fixed"}, "explanation": "The work is the same",
	})
	last.act(t, "close", "fulfill", done)
	last.finish(t, "done", "Accepted work is all that was wanted")
	p.until(t, func(d *v1.Design) bool { return d.Delivered != nil })
}

// The Director resolves the owner's words to two hosts of which one is away.
// It stays owed through a grant for the other one, a killed controller and a
// wider grant, and gets one switch when it returns.
func TestScopeFleet(t *testing.T) {
	p := newDeliveryProject(t)
	laptop, late := filepath.Join(p.root, "laptop", "list"), filepath.Join(p.root, "home", "late")
	p.policy(t, fields{"stages": []fields{stage("fleet", local(p.target), local(laptop), local(late))}})
	daemon := p.startOrreryd(t, true)
	a := p.agreement()
	a["publication"], a["audience"] = "PUBLICATION_REQUIRED", "all my hosts"
	p.agreed(t, a)
	director := p.next(t, "Director", "agreement")
	director.act(t, "who", "audience", fields{"source": "The project's inventory", "members": []fields{
		{"target": "desk", "state": "AUDIENCE_STATE_REQUIRED", "destinations": []string{p.target}},
		{"target": "laptop", "state": "AUDIENCE_STATE_REQUIRED", "destinations": []string{laptop}, "offline": true},
	}})
	director.refused(t, "again", "audience", fields{"source": "It just joined", "members": []fields{
		{"target": "late", "state": "AUDIENCE_STATE_REQUIRED", "destinations": []string{late}},
	}}, "frozen")
	p.commissioned(t, director)
	p.candidate(t)

	// The accepted target brings the Director back while publication starts.
	var shipper *deliveryPeer
	for range 2 {
		if peer := p.next(t, "", ""); strings.Contains(peer.Prompt, "# Role: Shipper") {
			shipper = peer
		} else {
			peer.finish(t, "done", "Publication is owed")
		}
	}
	if e := shipper.act(t, "install", "publish", p.target).GetEffect(); !e.GetConfirmed() {
		t.Fatalf("the present host was not published: %v", e)
	}
	shipper.finish(t, "released", "The desk has it")
	director = p.next(t, "Director", "released")
	done := fields{"releases": []string{"fixed"}, "explanation": "The hosts have it"}
	director.refused(t, "early", "fulfill", done, "laptop was offline and does not have the accepted work")
	director.finish(t, "done", "The laptop is owed and needs a grant")
	p.until(t, func(d *v1.Design) bool { return d.Invocations[len(d.Invocations)-1].Status == "done" })

	killOrreryd(t, daemon)
	daemon = p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.control(t, "wider", "grant", fields{"candidate": "fixed", "destinations": []string{p.target, laptop, late}})
	shipper = p.next(t, "Shipper", "accepted")
	if e := shipper.act(t, "away", "publish", laptop).GetEffect(); e.GetConfirmed() {
		t.Fatalf("a host that is away was called published: %v", e)
	}
	if s := p.inspect(t, 0).Design.Scope; s.Released || s.Members[1].Confirmed || s.Members[1].Health != "" {
		t.Fatalf("the absent host lost its obligation: %v", s)
	}
	if err := os.Mkdir(filepath.Dir(laptop), 0o700); err != nil {
		t.Fatal(err)
	}
	// The controller can be examining the first host at this moment. It then says to ask again.
	if e := shipper.persists(t, "back", "publish", laptop).GetEffect(); !e.GetConfirmed() {
		t.Fatalf("the returned host was not published: %v", e)
	}
	shipper.finish(t, "released", "The laptop has it too")
	director = p.next(t, "Director", "released")
	director.act(t, "close", "fulfill", done)
	director.finish(t, "done", "Both hosts have it")
	d := p.until(t, func(d *v1.Design) bool { return d.Delivered != nil })
	if installs(d) != 2 || len(d.Scope.Members) != 2 || !d.Scope.Released || d.Scope.Health != "healthy" {
		t.Fatalf("want one switch at each of two hosts: %v", d.Scope)
	}
	if _, err := os.Stat(late); !os.IsNotExist(err) {
		t.Fatal("a wider grant widened the audience")
	}
}

// Two Designs share one Release to two hosts, of which the second is away.
// The owner lets one of them do without it. Its Director closes on its own
// share, and the other keeps the Release until the host returns.
func TestScopeIndependent(t *testing.T) {
	p := newDeliveryProject(t)
	laptop := filepath.Join(p.root, "laptop", "list")
	policy := p.together()
	policy["stages"] = []fields{stage("fleet", local(p.target), local(laptop))}
	p.policy(t, policy)
	daemon := p.startOrreryd(t, true)
	engineers := map[string]*deliveryPeer{}
	for _, id := range []string{"list", "notes"} {
		a := p.agreement()
		a["designId"], a["operationId"], a["destinations"] = id, "agree-"+id, []string{p.target, laptop}
		a["publication"], a["audience"] = "PUBLICATION_REQUIRED", "both hosts"
		p.agreed(t, a)
		d := p.role(t, id, "Director", "agreement")
		d.act(t, "who", "audience", fields{"source": "The project's inventory", "members": []fields{
			{"target": p.target, "state": "AUDIENCE_STATE_REQUIRED"},
			{"target": laptop, "state": "AUDIENCE_STATE_REQUIRED", "offline": true},
		}})
		d.act(t, "commission", "commission", fields{
			"id": id + "-change", "objective": "Deliver " + id, "blueprints": []string{"empty"}, "owned": []string{"."},
		})
		d.finish(t, "done", "Commissioned")
		engineers[id] = p.role(t, id, "Engineer", "commission")
	}
	companion(t, engineers["list"])
	p.accepted(t, engineers["list"], repairList)
	p.accepted(t, engineers["notes"], writeNotes)
	batch := p.queue(t, batches(1)).Batches[0].Batch.Id
	p.verdict(t, batch)
	shipper := p.role(t, batch, "Shipper", "accepted")
	shipper.act(t, "install", "publish", p.target)

	p.control(t, "one-host", "audience", fields{"source": "The laptop does not need it", "members": []fields{
		{"target": laptop, "state": "AUDIENCE_STATE_EXCLUDED", "reason": "It is not used for lists"},
	}})
	director := p.role(t, "list", "Director", "released")
	if d := p.design(t, "notes"); d.Releases[0].Released || d.Scope.Released {
		t.Fatalf("one Design's audience released the other: %v", d.Scope)
	}
	director.act(
		t,
		"close",
		"fulfill",
		fields{"releases": []string{"list-candidate"}, "explanation": "One host is enough"},
	)
	director.finish(t, "done", "Delivered")
	closed := p.await(t, "list", func(d *v1.Design) bool {
		return d.Delivered != nil && d.Invocations[len(d.Invocations)-1].Status == "done"
	})

	killOrreryd(t, daemon)
	daemon = p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	if err := os.Mkdir(filepath.Dir(laptop), 0o700); err != nil {
		t.Fatal(err)
	}
	// The controller finds the host again by itself.
	p.await(t, "notes", func(d *v1.Design) bool { return d.Releases[0].Released })
	shipper.finish(t, "released", "Both hosts have it")
	p.role(t, "notes", "Director", "released").finish(t, "done", "Judging it")
	runs(t, laptop, "[]")
	list, notes := p.design(t, "list"), p.design(t, "notes")
	if !notes.Scope.Released || installs(list, notes, p.design(t, batch)) != 2 {
		t.Fatalf("want one switch at each host, shared: %v", notes.Scope)
	}
	if len(list.Invocations) != len(closed.Invocations) {
		t.Fatal("the closed Design was woken")
	}
}
