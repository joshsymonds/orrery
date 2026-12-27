package delivery

import (
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// alone has one accepted Design whose publication is stated, in a project
// without a policy, so that its own Shipper publishes.
func alone(t *testing.T, targets ...string) *yard {
	t.Helper()
	y := newYard(t)
	y.policy = nil
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), y.owes(targets...))
	y.settle()
	return y
}

// amended has the owner amend the Design, and the Director keep its Candidate.
func (y *yard) amended(edit func(*v1.AgreeRequest)) {
	y.t.Helper()
	y.amends(edit)
	y.edit("list", func(s *state) {
		if err := s.retain(y.t.Context(), &v1.Accounting{
			Subject: subject(candidateKind, "list-candidate"), Explanation: "The work is the same",
		}); err != nil {
			y.t.Error(err)
		}
	})
}

func (y *yard) amends(edit func(*v1.AgreeRequest)) {
	y.t.Helper()
	y.edit("list", func(s *state) {
		a := proto.CloneOf(s.agreement())
		a.Intent, a.ExpectedGeneration = "Say it in other words", s.Generation
		a.Checks, a.CheckTimeoutSeconds = nil, 0
		if edit != nil {
			edit(a)
		}
		if err := y.applyAgreement(y.t.Context(), s, a); err != nil {
			y.t.Error(err)
		}
	})
}

func (y *yard) installs(op, target string) {
	y.t.Helper()
	out, err := y.act("list", shipper, &v1.ActRequest{
		OperationId: op, Action: &v1.ActRequest_Publish{Publish: y.target(target)},
	})
	if err != nil || !out.Effect.Confirmed {
		y.t.Fatalf("published %s: %v, %v", target, out, err)
	}
}

// A destination can be granted while the Shipper of a published Release looks
// after its result. The same Shipper then publishes there too.
func TestLiveShipperGetsTheGrownRelease(t *testing.T) {
	y := alone(t, "app")
	if err := y.audience("list", "resolve", y.audienceOf("app", "rest")); err != nil {
		t.Fatal(err)
	}
	y.installs("app", "app")
	y.edit("list", func(s *state) {
		r := s.release("list-candidate")
		r.Released, s.invocation(r.Execution).State = true, running
	})
	last := y.shipper().Id
	if err := y.grant("more", false, "rest"); err != nil {
		t.Fatal(err)
	}
	y.settle()
	y.installs("rest", "rest")
	y.returns(released)
	if y.shipper().Id != last || !y.scope("list").Released || !y.released("list").Released {
		t.Fatalf("the Shipper could not finish what grew: %v", y.released("list"))
	}
}

// Each grant stands until it is revoked or ends, also when another one is renewed.
func TestRenewedGrantKeepsTheOthers(t *testing.T) {
	y := alone(t, "app")
	for _, one := range []struct {
		op, target string
		revoke     bool
	}{{op: "b", target: "rest"}, {op: "c", target: "away"}, {op: "b2", target: "rest"}, {op: "no", target: "away", revoke: true}} {
		y.edit("list", func(s *state) {
			s.Grants = append(s.Grants, &v1.GrantRecord{Id: one.op, Grant: &v1.PublicationGrant{
				Candidate: "list-candidate", Destinations: y.paths(one.target), Revoke: one.revoke,
			}})
		})
		want := map[string][]string{
			"b": {"app", "rest"}, "c": {"app", "rest", "away"}, "b2": {"app", "rest", "away"}, "no": {"app", "rest"},
		}[one.op]
		s := y.state("list")
		if got := s.authority(s.candidate("list-candidate")); !slices.Equal(got, y.paths(want...)) {
			t.Errorf("after %s the work may go to %v, want %v", one.op, got, want)
		}
	}
}

// A renewed grant is the owner's answer to a Shipper that ended or was retired.
func TestRenewedGrantGetsAShipper(t *testing.T) {
	t.Run("ended", func(t *testing.T) {
		y := alone(t, "app")
		y.returns(blocked)
		last := y.shipper().Id
		if err := y.grant("again", false, "app"); err != nil {
			t.Fatal(err)
		}
		y.settle()
		if y.shipper().Id == last {
			t.Fatal("nobody carries on with the grant")
		}
		y.installs("app", "app")
	})
	t.Run("retired", func(t *testing.T) {
		y := alone(t)
		if err := y.grant("first", false, "app"); err != nil {
			t.Fatal(err)
		}
		y.edit("list", func(s *state) { s.invocation(s.release("list-candidate").Execution).State = queued })
		y.amended(nil)
		if err := y.grant("again", false, "app"); err != nil {
			t.Fatal(err)
		}
		y.settle()
		if i := y.shipper(); i.Generation != 2 || i.State == retired {
			t.Fatalf("nobody carries on with the grant: %v", i)
		}
		y.installs("app", "app")
	})
}

// Amended words and a new destination reach the Release that exists.
func TestRetainedReleaseFollowsTheAmendment(t *testing.T) {
	y := alone(t, "app")
	if err := y.audience("list", "resolve", y.audienceOf("app", "rest")); err != nil {
		t.Fatal(err)
	}
	y.installs("app", "app")
	y.returns(released)
	y.amended(func(a *v1.AgreeRequest) { a.Destinations = y.paths("app", "rest") })
	y.settle()
	y.installs("rest", "rest")
	y.returns(released)
	if got := y.scope("list"); !got.Released {
		t.Fatalf("the destination that the amendment added is still owed: %v", got)
	}
}

// An amendment ends the authority of a Shipper. Work that is retained gets
// another investigation, whether the earlier one had begun or not, and later
// work does not wait for a Shipper that can decide nothing.
func TestInvestigationOutlivesAnAmendment(t *testing.T) {
	for name, was := range map[string]string{"queued": queued, "running": running} {
		t.Run(name, func(t *testing.T) {
			y := alone(t)
			first := y.shipper().Id
			y.edit("list", func(s *state) { s.invocation(first).State = was })
			y.amended(nil)
			y.settle()
			if next := y.shipper(); next.Id == first || next.Generation != 2 || next.Cause != investigation ||
				y.released("list").Execution != next.Id {
				t.Fatalf("nobody looks for a route: %v", next)
			}
		})
	}
	t.Run("later work", func(t *testing.T) {
		y := alone(t)
		first := y.shipper().Id
		y.edit("list", func(s *state) { s.invocation(first).State = running })
		y.amends(nil)
		y.edit("list", func(s *state) {
			s.Candidates[0].RetainedGeneration = s.Generation
			s.Changes[0].Generation = s.Generation
			k := proto.CloneOf(s.Candidates[0])
			k.Submission.Id, k.Submission.Changes, k.Generation = "second", []string{"second-change"}, s.Generation
			ch := proto.CloneOf(s.Changes[0])
			ch.Commission.Id, ch.Candidate, ch.Generation = "second-change", "second", s.Generation
			v := proto.CloneOf(s.Reviews[0])
			v.Candidate, v.Generation = "second", s.Generation
			s.Candidates, s.Changes = append(s.Candidates, k), append(s.Changes, ch)
			s.Reviews = append(s.Reviews, v)
			if !s.investigate(k) || s.release("second") == nil {
				t.Error("the later work was handed to a Shipper without authority")
			}
		})
	})
}

// A guarded resource needs no file and no profile in the agreement, as in a grant.
func TestAgreementAuthorizesAGuardedResource(t *testing.T) {
	a := &v1.AgreeRequest{Destinations: []string{"service:api"}}
	if err := validateGrant(a); err != nil {
		t.Fatal(err)
	}
	a.Destinations = []string{"/srv/app"}
	refusedWith(t, validateGrant(a), "artifact")
}

// The file is published while the service still waits for its permission. The
// Director hears of both once, when the last receipt is there.
func TestDirectorHearsOfFilesAndServicesTogether(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.policy["stages"] = []any{w.stage("local", "app")}
	w.agree()
	w.owing("service:api", w.target("app"))
	w.edit("list", func(s *state) { s.agreement().Artifact = "list" })
	w.shipping("api", w.proposal("api", "service", "api", "deploy", "v1", "v2"))
	w.returns(blocked)
	w.directed()
	if err := w.grant("file", false, "app"); err != nil {
		t.Fatal(err)
	}
	w.settle()
	w.publish("list")
	w.returns(blocked)
	w.settle()
	w.holds("app", shippedList)
	if s := w.state("list"); s.change("list-change").Phase == released || w.directed() {
		t.Fatal("the work counts as released without its service")
	}
	before := w.directors("list")
	w.permit("list", "service", &v1.ShippingInstruction{}, "deploy service api")
	w.settle()
	w.settle()
	w.has("api", "v2")
	if s := w.state("list"); s.change("list-change").Phase != released || w.directors("list") != before+1 {
		t.Fatalf("%d Directors heard that everything is there", w.directors("list")-before)
	}
}

// Two accepted Changes each have a service of their own, and each is shipped once.
func TestCandidatesOweTheirOwnServices(t *testing.T) {
	w := newSite(t)
	w.set("api", "v1")
	w.set("web", "v1")
	w.agree()
	w.owing("service:api", "service:web")
	w.edit("list", func(s *state) {
		s.Candidates[0].Submission.Destinations = []string{"service:api"}
		k, ch, v := proto.CloneOf(s.Candidates[0]), proto.CloneOf(s.Changes[0]), proto.CloneOf(s.Reviews[0])
		k.Submission.Id, k.Submission.Changes, k.Submission.Destinations = "web", []string{
			"web",
		}, []string{
			"service:web",
		}
		ch.Commission.Id, ch.Candidate, v.Candidate = "web", "web", "web"
		s.Candidates, s.Changes, s.Reviews = append(s.Candidates, k), append(s.Changes, ch), append(s.Reviews, v)
	})
	w.permit("list", "go", &v1.ShippingInstruction{}, "deploy service api")
	w.shipping("api", w.proposal("api", "service", "api", "deploy", "v1", "v2"))
	if r := w.released("list"); !r.Released {
		t.Fatalf("the Candidate has its own service: %v", r)
	}
	got := w.scope("list")
	if got.Released || len(got.Outstanding) != 1 || !got.Members[0].Confirmed {
		t.Fatalf("want only the web service owed: %v", got)
	}
}
