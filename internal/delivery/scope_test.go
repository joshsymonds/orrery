package delivery

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/guidance"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// intended states the Design's own publication decision over a Change that
// targets Accepted, in a project without an artifact or a destination.
func intended(p v1.Publication) func(*v1.Design) {
	return func(d *v1.Design) {
		a := d.Agreements[0]
		a.Publication, a.Artifact, a.Destinations, a.Profiles = p, "", nil, nil
		d.Changes[0].Commission.Target = targetAccepted
	}
}

// close asks for fulfillment as the Design's Director would.
func (y *yard) closes(id string, m *v1.Fulfillment) error {
	y.t.Helper()
	return fulfillDesign(y.state(id), m)
}

func fulfillDesign(s *state, m *v1.Fulfillment) error {
	m.Explanation = "It is done"
	i := &v1.Invocation{Role: director}
	for _, turn := range s.Invocations {
		// The turn that judges the result replaces the earlier ones.
		if turn.Role == director {
			turn.State = ended
		}
	}
	return s.fulfill(i, m)
}

// The stated decision governs, even when every Change targets Accepted. The
// Design that states none is the control: it keeps the older meaning.
func TestPublicationDecisionGoverns(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		stated v1.Publication
		owed   bool
	}{
		"required":        {publicationRequired, true},
		"acceptance only": {acceptanceOnly, false},
		"unstated":        {unstated, false},
	} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t)
			y.policy = nil
			y.agree()
			y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), intended(c.stated))
			y.settle()
			err := y.closes("list", new(v1.Fulfillment))
			if !c.owed {
				if err != nil {
					t.Fatalf("accepted work could not close the Design: %v", err)
				}
				return
			}
			refusedWith(t, err, "publication")
			owed := false
			for _, o := range y.view("list").Obligations {
				owed = owed || o.Design == "list" && o.Owed == "release"
			}
			if !owed {
				t.Fatalf("inspection does not show the publication: %v", y.view("list").Obligations)
			}
			omitted := &v1.Fulfillment{Accounted: []*v1.Accounting{{
				Subject: subject(changeKind, "list-change"), Explanation: strings.Repeat("Not needed ", 2),
			}}}
			if err = y.closes("list", omitted); err == nil {
				t.Fatal("leaving out the only Change converted the request to acceptance-only work")
			}
		})
	}
}

// owes states that publication is required for the owner's words, authorized
// at the targets.
func (y *yard) owes(targets ...string) func(*v1.Design) {
	return func(d *v1.Design) {
		y.to(targets...)(d)
		d.Agreements[0].Publication, d.Agreements[0].Audience = publicationRequired, "all my hosts"
	}
}

// resolved names an audience member for each target, all required.
func (y *yard) audienceOf(targets ...string) *v1.AudienceDecision {
	e := &v1.AudienceDecision{Source: "the project's inventory"}
	for _, target := range targets {
		e.Members = append(e.Members, &v1.AudienceMember{
			Target: target, State: v1.AudienceState_AUDIENCE_STATE_REQUIRED, Destinations: y.paths(target),
			Offline: strings.HasPrefix(target, "away/"),
		})
	}
	return e
}

func (y *yard) audience(design, op string, e *v1.AudienceDecision) error {
	y.t.Helper()
	err := y.control(&v1.ControlRequest{
		DesignId: design, OperationId: op, Action: &v1.ControlRequest_Audience{Audience: e},
	})
	y.settle()
	return err
}

// amend has the owner change one member.
func (y *yard) amend(design, op, target string, state v1.AudienceState) {
	y.t.Helper()
	if err := y.audience(design, op, &v1.AudienceDecision{
		Source: "The owner said so", Members: []*v1.AudienceMember{{Target: target, State: state, Reason: op}},
	}); err != nil {
		y.t.Fatal(err)
	}
}

func (y *yard) scope(design string) *v1.DesignScope {
	y.t.Helper()
	for _, one := range y.view(design).Scopes {
		if one.Design == design {
			return one
		}
	}
	y.t.Fatalf("%s has no scope", design)
	return nil
}

// away is a host that cannot be reached until connect makes its directory.
const away = "away/laptop"

func (y *yard) connect() {
	y.t.Helper()
	if err := os.MkdirAll(filepath.Dir(y.target(away)), 0o700); err != nil {
		y.t.Fatal(err)
	}
	y.skew += 2 * lookAgain
	y.settle()
}

func (y *yard) switches(design string) map[string]int {
	out := map[string]int{}
	for _, r := range y.state(design).Releases {
		for _, e := range r.Attempts {
			if e.Changed && !e.Rollback {
				out[e.OperationId] = 1
			}
		}
	}
	return out
}

// The frozen audience keeps an absent host owed and a later one out, whatever
// the grants say.
func TestFleetMembership(t *testing.T) {
	y := newYard(t)
	y.policy["stages"] = []any{y.stage("fleet", "app", "rest", away, "fourth")}
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), y.owes("app", "rest"))
	if err := y.audience("list", "resolve", y.audienceOf("app", "rest", away)); err != nil {
		t.Fatal(err)
	}
	y.publish("list")
	y.settle()
	if r := y.released("list"); !r.GetReleased() || r.Health != healthy {
		t.Fatalf("the two authorized hosts were not published: %v", r)
	}
	got := y.scope("list")
	if got.Released || len(got.Outstanding) != 1 || !strings.Contains(got.Outstanding[0], away) ||
		got.Members[2].Confirmed || got.Members[2].Health != "" {
		t.Fatalf("the absent third host is not owed: %v", got)
	}
	refusedWith(t, y.closes("list", &v1.Fulfillment{Releases: []string{"list-candidate"}}), away+" was offline")
	// Leaving out the only Change does not turn what is owed into acceptance-only work.
	refusedWith(t, y.closes("list", &v1.Fulfillment{
		Releases: []string{"list-candidate"},
		Accounted: []*v1.Accounting{{
			Subject: subject(changeKind, "list-change"), Explanation: strings.Repeat("Not needed ", 2),
		}},
	}), "publication is still owed")
	// The fourth host joined after the membership was frozen.
	if err := y.grant("wider", false, "app", "rest", away, "fourth"); err != nil {
		t.Fatal(err)
	}
	y.settle()
	if n := len(y.state("list").Releases); n != 2 {
		t.Fatalf("want one more Release for the third host, got %d", n)
	}
	y.publishTo("list", away)
	if y.scope("list").Released {
		t.Fatal("an absent host was called published")
	}
	y.connect()
	y.holds(away, shippedList)
	y.holds("fourth", "")
	if got = y.scope("list"); !got.Released || got.Health != healthy || len(got.Members) != 3 {
		t.Fatalf("the reconnected host is not established: %v", got)
	}
	if n := len(y.switches("list")); n != 3 {
		t.Fatalf("want one switch per host, got %d", n)
	}
	if err := y.closes("list", &v1.Fulfillment{Releases: []string{"list-candidate"}}); err != nil {
		t.Fatal(err)
	}
}

// Deferral keeps the host owed and stops waiting for it. Only an exclusion by
// the owner lets the Design close without it.
func TestDeferralStaysOwed(t *testing.T) {
	y := newYard(t)
	y.policy["stages"] = []any{y.stage("fleet", "app", away)}
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), y.owes("app", away))
	if err := y.audience("list", "resolve", y.audienceOf("app", away)); err != nil {
		t.Fatal(err)
	}
	y.publish("list")
	y.settle()
	if y.released("list").GetReleased() {
		t.Fatal("a required host that is offline was left out")
	}
	y.amend("list", "next-week", away, v1.AudienceState_AUDIENCE_STATE_DEFERRED)
	if r := y.released("list"); !r.GetReleased() || len(r.Dropped) != 1 {
		t.Fatalf("the deferred host still holds the Release open: %v", r)
	}
	y.connect()
	y.holds(away, "")
	done := &v1.Fulfillment{Releases: []string{"list-candidate"}}
	refusedWith(t, y.closes("list", done), "is deferred: next-week")
	y.amend("list", "now", away, v1.AudienceState_AUDIENCE_STATE_REQUIRED)
	y.publishTo("list", away)
	y.holds(away, shippedList)
	if !y.scope("list").Released {
		t.Fatalf("the host was not reached once it was required again: %v", y.scope("list"))
	}
	y.amend("list", "gone", "app", v1.AudienceState_AUDIENCE_STATE_EXCLUDED)
	if err := y.closes("list", done); err != nil {
		t.Fatal(err)
	}
	err := y.audience("list", "nobody", &v1.AudienceDecision{Source: "All gone", Members: []*v1.AudienceMember{
		{Target: away, State: v1.AudienceState_AUDIENCE_STATE_EXCLUDED, Reason: "sold"},
	}})
	refusedWith(t, err, "acceptance-only")
}

// A role resolves the owner's words once. Afterwards the membership moves only
// with the owner.
func TestAudienceIsFrozen(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), y.owes())
	asDirector := func(op string, e *v1.AudienceDecision) error {
		s := y.state("list")
		i := &v1.Invocation{
			Id:         "director",
			Role:       director,
			State:      running,
			Generation: 1,
			Subject:    subject(designKind, "list"),
		}
		s.Invocations = append(s.Invocations, i)
		return errors.Join(s.decideAudience(t.Context(), i, op, e, y.now()), y.save(t.Context(), s))
	}
	if err := asDirector("resolve", y.audienceOf("app", "rest")); err != nil {
		t.Fatal(err)
	}
	narrower := &v1.AudienceDecision{Source: "simpler", Members: []*v1.AudienceMember{
		{Target: "rest", State: v1.AudienceState_AUDIENCE_STATE_EXCLUDED, Reason: "it is slow"},
	}}
	refusedWith(t, asDirector("narrow", narrower), "ownerInstruction")
	narrower.OwnerInstruction = "Leave rest out"
	refusedWith(t, asDirector("claimed", narrower), "cite the current owner message")
	y.edit("list", func(s *state) {
		s.History = append(s.History, &v1.HistoryEntry{
			Actor: owner, Cause: "message", OperationId: "told", Detail: "Leave rest out", Generation: 1,
		})
	})
	if err := asDirector("told", narrower); err != nil {
		t.Fatal(err)
	}
	if m := y.scope("list").Members; len(m) != 2 || m[1].Member.State != v1.AudienceState_AUDIENCE_STATE_EXCLUDED {
		t.Fatalf("the owner's change is not in force: %v", m)
	}
}

// fleet has two Designs that share one Release to three hosts, of which the
// third is away. Combined ones each bring work of their own.
func (y *yard) fleet(combined bool) string {
	y.t.Helper()
	y.policy["stages"] = []any{y.stage("fleet", away, "app", "rest")}
	y.together()
	y.agree()
	first := y.commit(y.base, map[string]string{"list": shippedList})
	second := first
	if combined {
		second = y.commit(y.base, map[string]string{"notes": "two notes\n"})
	}
	for id, revision := range map[string]string{"list": first, "notes": second} {
		y.design(id, revision, func(d *v1.Design) {
			y.owes(away, "app", "rest")(d)
			e := y.audienceOf(away, "app", "rest")
			e.Id, e.Generation = "resolve", 1
			d.Audience = []*v1.AudienceDecision{e}
		})
	}
	y.settle()
	b := y.lane().Batches[0]
	if len(b.Members) != 2 {
		y.t.Fatalf("want one batch of two Designs: %v", b)
	}
	if combined {
		y.accept(b.Host)
		y.settle()
	}
	y.publish(b.Host)
	y.settle()
	return b.Host
}

// One Design stops waiting for the absent host and closes. The other one keeps
// its authority and gets exactly one switch there.
func TestIndependentScope(t *testing.T) {
	t.Parallel()
	for name, combined := range map[string]bool{"one revision": false, "a combination": true} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t)
			host := y.fleet(combined)
			// The one that carries the Release is the harder one to lose.
			leaves, stays := "list", "notes"
			if host == "notes" {
				leaves, stays = stays, leaves
			}
			for _, id := range []string{leaves, stays} {
				if y.released(id).GetReleased() || y.scope(id).Released {
					t.Fatalf("%s was called published without its third host", id)
				}
			}
			y.amend(leaves, "two-hosts", away, v1.AudienceState_AUDIENCE_STATE_EXCLUDED)
			if r := y.released(leaves); !r.GetReleased() || r.Health != healthy {
				t.Fatalf("the narrowed Design is not published: %v", r)
			}
			if y.released(stays).GetReleased() {
				t.Fatal("one Design's amendment released the other's obligation")
			}
			y.edit(leaves, func(s *state) {
				for _, i := range s.Invocations {
					i.State = ended
				}
				if err := s.fulfill(&v1.Invocation{Role: director}, &v1.Fulfillment{
					Releases: []string{leaves + "-candidate"}, Explanation: "Two hosts have it",
				}); err != nil {
					t.Fatal(err)
				}
			})
			y.settle()
			turns := len(y.state(leaves).Invocations)
			if b := y.lane().Batches[len(y.lane().Batches)-1]; b.State == batchActive && b.Host != b.Id &&
				b.Host != stays {
				t.Fatalf("a closed Design still carries the Release: %v", b)
			}
			// A restart loses everything that is not in the records.
			y.restart(nil)
			y.settle()
			last := y.lane().Batches[len(y.lane().Batches)-1]
			if last.Host == stays {
				y.publishTo(stays, away)
			}
			y.connect()
			y.holds(away, shippedList)
			if r := y.released(stays); !r.GetReleased() || !y.scope(stays).Released {
				t.Fatalf("the other Design lost its third host: %v %v", r, y.scope(stays))
			}
			if n := len(y.switches(stays)); n != 3 {
				t.Fatalf("want one switch per host, got %d", n)
			}
			if n := len(y.state(leaves).Invocations); n != turns {
				t.Fatalf("the closed Design was woken %d times", n-turns)
			}
			if err := y.closes(stays, &v1.Fulfillment{Releases: []string{stays + "-candidate"}}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Work that is owed and cannot be published is investigated once, by a Shipper
// that can write nothing. The unstated Design is the control.
func TestOwedWorkIsInvestigated(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		lane   bool
		stated v1.Publication
	}{
		"no artifact or grant":   {false, publicationRequired},
		"no publisher in policy": {true, publicationRequired},
		"unstated":               {false, unstated},
	} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t)
			if !c.lane {
				y.policy = nil
			} else {
				y.policy["stages"] = []any{y.stage("local", "rest")}
			}
			y.agree()
			y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), func(d *v1.Design) {
				a := d.Agreements[0]
				a.Publication, a.Profiles = c.stated, nil
				if !c.lane {
					a.Destinations, a.Artifact = nil, ""
				}
			})
			y.settle()
			y.settle()
			shippers := func() (out []*v1.Invocation) {
				for _, i := range y.state("list").Invocations {
					if i.Role == shipper {
						out = append(out, i)
					}
				}
				return out
			}
			if c.stated == unstated {
				if len(shippers()) != 0 {
					t.Fatal("an older agreement started an investigation")
				}
				return
			}
			all := shippers()
			if len(all) != 1 || all[0].Cause != investigation || all[0].Profile == "" {
				t.Fatalf("want one investigation: %v", all)
			}
			_, err := y.act("list", shipper, &v1.ActRequest{
				OperationId: "try", Action: &v1.ActRequest_Publish{Publish: y.target("app")},
			})
			refusedWith(t, err, "authorized destination")
			y.holds("app", "")
			// Its return is the Director's to judge, and starts nothing by itself.
			y.edit("list", func(s *state) {
				i := s.invocation(all[0].Id)
				i.State, i.Status = ended, blocked
				s.shipped(t.Context(), i)
			})
			y.settle()
			s := y.state("list")
			if last := s.Invocations[len(s.Invocations)-1]; last.Role != director || len(shippers()) != 1 {
				t.Fatalf("the finding reached nobody: %v", last)
			}
			if y.scope("list").Released {
				t.Fatal("an investigation was called published")
			}
		})
	}
}

// A grant that comes after the investigation publishes, in a project without a
// policy too.
func TestGrantFollowsInvestigation(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), y.owes())
	y.settle()
	if !y.released("list").GetDiscovery() {
		t.Fatal("the work was not investigated")
	}
	s := y.state("list")
	r := s.release("list-candidate")
	prior := s.invocation(r.Execution)
	prior.State, prior.Generation = running, s.Generation-1
	s.begin(r, s.candidate(r.Candidate), y.paths("app"))
	if next := s.invocation(r.Execution); next == prior || !live(next) || next.Generation != s.Generation {
		t.Fatal("the investigator of the old generation still owns publication")
	}
	if err := y.grant("some", false, "app"); err != nil {
		t.Fatal(err)
	}
	y.settle()
	if e := y.publish("list"); !e.Confirmed {
		t.Fatalf("the grant published nothing: %v", e)
	}
	y.holds("app", shippedList)
	y.edit("list", func(s *state) {
		i := s.invocation(s.release("list-candidate").Execution)
		i.State, i.Status = ended, released
		s.shipped(t.Context(), i)
	})
	if err := y.audience("list", "resolve", y.audienceOf("app", "rest")); err != nil {
		t.Fatal(err)
	}
	if got := y.scope("list"); got.Released || len(got.Outstanding) != 1 {
		t.Fatalf("the host without a grant is not owed: %v", got)
	}
	if err := y.grant("more", false, "rest"); err != nil {
		t.Fatal(err)
	}
	if _, err := y.act("list", shipper, &v1.ActRequest{
		OperationId: "rest", Action: &v1.ActRequest_Publish{Publish: y.target("rest")},
	}); err != nil {
		t.Fatal(err)
	}
	if got := y.scope("list"); !got.Released {
		t.Fatalf("both hosts have it: %v", got)
	}
}

// A host that has the file and does not work is published and unhealthy. That
// can satisfy "install this" and not "serve this", so nothing closes by itself
// and no other host follows.
func TestPublishedIsNotHealthy(t *testing.T) {
	y := newYard(t)
	y.policy["stages"] = []any{y.stage("fleet", "app", "rest")}
	y.destination("app")["verify"] = map[string]any{
		"running": map[string]any{"command": []string{y.target("app")}},
		"checks": []any{
			map[string]any{"name": "serves", "argv": []string{y.target("app")}, "expect": "a new version"},
		},
		"deadlineSeconds": 60,
	}
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), y.owes("app"))
	if err := y.audience("list", "resolve", y.audienceOf("app")); err != nil {
		t.Fatal(err)
	}
	y.publish("list")
	y.settle()
	got := y.scope("list")
	if !got.Released || got.Health != failed || len(got.Outstanding) != 0 {
		t.Fatalf("want a published and unhealthy host: %v", got)
	}
	if s := y.state("list"); s.Delivered != nil || !s.release("list-candidate").Released {
		t.Fatalf("health decided the Release or the Design: %v", s.Releases)
	}
	if err := y.audience("list", "wider", y.audienceOf("rest")); err != nil {
		t.Fatal(err)
	}
	if err := y.grant("also", false, "app", "rest"); err != nil {
		t.Fatal(err)
	}
	y.settle()
	if s := y.state("list"); len(s.Releases) != 1 || y.scope("list").Released {
		t.Fatalf("a failed host was followed by another: %v", s.Releases)
	}
	y.holds("rest", "")
}

// An amendment that does not mention the decision keeps it, and one that
// contradicts it is refused with what to do instead.
func TestAmendmentKeepsTheDecision(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), func(d *v1.Design) {
		intended(publicationRequired)(d)
		d.Agreements[0].Intent, d.Agreements[0].Audience = "Print lists", "production"
	})
	amended := func(edit func(*v1.DesignSubmission)) (*v1.AgreeRequest, error) {
		s := y.state("list")
		m := &v1.DesignSubmission{
			DesignId:           "list",
			OperationId:        "amend",
			ExpectedGeneration: 1,
			Decision:           startDecision,
			Intent:             "Print all lists",
			Repository:         y.repo,
			Base:               y.base,
			Blueprints:         []*v1.Blueprint{{Id: "empty", Expected: "list prints []"}},
		}
		edit(m)
		a, err := s.proposed(m)
		if err != nil {
			return nil, err
		}
		if err := y.applyAgreement(t.Context(), s, a); err != nil {
			return nil, err
		}
		return s.agreement(), nil
	}
	a, err := amended(func(*v1.DesignSubmission) {})
	if err != nil || a.Publication != publicationRequired || a.Audience != "production" ||
		a.Intent != "Print all lists" {
		t.Fatalf("the owner's decision was dropped: %v %v", a, err)
	}
	a, err = amended(func(m *v1.DesignSubmission) {
		m.Intent, m.Repository, m.Base, m.Blueprints, m.Publication = "", "", "", nil, acceptanceOnly
	})
	if err != nil || a.Publication != acceptanceOnly || a.Audience != "" || a.Intent != "Print lists" {
		t.Fatalf("the decision alone could not be amended: %v %v", a, err)
	}
	s := y.state("list")
	s.Draft = &v1.AgreeRequest{Intent: "Print sets", Publication: publicationRequired, Audience: "staging"}
	a, err = s.proposed(&v1.DesignSubmission{Intent: "Print sorted sets", ExpectedGeneration: 1})
	if err != nil || a.Publication != publicationRequired || a.Audience != "staging" {
		t.Fatalf("new content dropped the decision in the draft: %v %v", a, err)
	}
	for want, edit := range map[string]func(*v1.DesignSubmission){
		"no destination and no audience": func(m *v1.DesignSubmission) { m.Publication, m.Audience = acceptanceOnly, "production" },
		"say that publication":           func(m *v1.DesignSubmission) { m.Publication = 7 },
	} {
		_, err = amended(edit)
		refusedWith(t, err, want)
	}
	s = y.state("list")
	s.agreement().Publication, s.agreement().Audience = acceptanceOnly, ""
	refusedWith(
		t,
		s.commission(t.Context(), &v1.Commission{Id: "list-change", Target: "Released"}),
		"ends at acceptance",
	)
}

// What an investigation planned and read serves the publication that follows, whether the Release goes on or the queue
// takes the Candidate. The guide has changed on main meanwhile, and only a refresh would adopt that.
func TestInvestigationServesItsPublication(t *testing.T) {
	t.Parallel()
	for _, queued := range []bool{false, true} {
		t.Run(map[bool]string{false: "same Release", true: "in a batch"}[queued], func(t *testing.T) {
			y := newYard(t)
			if queued {
				y.staged("app")
			} else {
				y.policy = nil
			}
			y.write(guidance.Guide, "Push to deploy.\n")
			y.agree()
			y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), y.owes())
			y.settle()
			before := y.guided()
			if !y.released("list").GetDiscovery() || before == nil {
				t.Fatalf("no investigation reads the guide: %v", y.released("list"))
			}
			y.planned("route", &v1.ReleasePlan{
				Outcome: "The app is installed", Claims: []*v1.ReleaseClaim{{Id: "ready", Expected: "It lists"}},
				Steps: []*v1.PlanStep{{Id: "install", Action: "copy", Resources: y.paths("app")}},
			})
			if held := y.assured().Steps[0].Held; !strings.Contains(held, "no grant") {
				t.Fatalf("a plan without authority may run: %q", held)
			}
			y.main(map[string]string{guidance.Guide: "Dispatch to deploy.\n"})
			if err := y.grant("go", false, "app"); err != nil {
				t.Fatal(err)
			}
			y.settle()
			r := y.released("list")
			if r.Discovery || (r.Batch != "") != queued || len(r.Plans) != 1 || len(r.Guidance) != 1 ||
				!proto.Equal(r.Guidance[0], before) {
				t.Fatalf("the publication lost what was learned: %v", r)
			}
			if text := y.reads("list-candidate").Documents[0].Effective.Text; text != "Push to deploy.\n" {
				t.Fatalf("the recorded guide reads %q", text)
			}
		})
	}
}
