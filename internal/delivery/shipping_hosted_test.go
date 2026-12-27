package delivery

import (
	"os"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/rollout"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// A queued hosted check is work of its combination. The combination stays open
// until the check has run, however its source Design has closed.
func TestQueuedHostedCheckKeepsCombinationOpen(t *testing.T) {
	host := &state{id: "list", Design: &v1.Design{Attempts: []*v1.CommandAttempt{{
		Id: "hosted/list-candidate/ci", Origin: hostedOrigin, Subject: subject(candidateKind, "list-candidate"),
		Manifest: &v1.InputManifest{Revision: "source"},
	}}}}
	b := &v1.ShippingBatch{Id: "batch", Host: "list", State: batchReleased}
	if (&lane{}).over(b, host, &v1.Release{Revision: "source"}, nil) {
		t.Fatal("the combination closed while a hosted check of its revision was still queued")
	}
}

// A queued check of a revision that the Release no longer publishes is
// superseded. A check of the published revision keeps waiting.
func TestHostedCheckOfASupersededRevisionIsObsolete(t *testing.T) {
	s := &state{id: "list", Design: &v1.Design{
		Candidates: []*v1.Candidate{{Submission: &v1.Submission{Id: "list-candidate"}, Revision: "source"}},
		Releases:   []*v1.Release{{Candidate: "list-candidate", Revision: "combined"}},
	}}
	a := &v1.CommandAttempt{
		Id: "hosted/list-candidate/ci", Origin: hostedOrigin, Subject: subject(candidateKind, "list-candidate"),
		Manifest: &v1.InputManifest{Revision: "source"},
	}
	if !s.obsolete(a) {
		t.Fatal("a queued check of the source commit waits although the Release publishes another commit")
	}
	s.Releases[0].Revision = "source"
	if s.obsolete(a) {
		t.Fatal("a queued check of the published revision was superseded")
	}
}

// A hosted check waits until its own revision is confirmed at a resource. An
// operation that publishes another value does not count, and the check says
// why it waits when none publishes its revision.
func TestHostedCheckWaitsForItsRevisionAtAResource(t *testing.T) {
	announcement := rollout.Resource{Kind: "announcement", ID: "notice"}.Key()
	push := rollout.Resource{Kind: "git-ref", ID: "main"}.Key()
	r := &v1.Release{
		Candidate: "list-candidate", Revision: "source",
		Transitions: []*v1.ReleaseTransition{{State: transitionDone, Changes: []*v1.ReleaseChange{
			{Kind: "announcement", Id: "notice", Desired: "soon"},
		}}},
		Attempts: []*v1.Effect{{Destination: announcement, Confirmed: true}},
	}
	s := &state{id: "list", Design: &v1.Design{Releases: []*v1.Release{r}}}
	a := &v1.CommandAttempt{
		Id: "hosted/list-candidate/ci", Origin: hostedOrigin, Subject: subject(candidateKind, "list-candidate"),
		Manifest: &v1.InputManifest{Revision: "source"},
	}
	if s.sourcePublished(a) {
		t.Fatal("a confirmed announcement counts as the published source")
	}
	if why := s.awaitedSource(a); !strings.Contains(why, "no operation publishes source") {
		t.Fatalf("the waiting check does not say why it waits: %q", why)
	}
	r.Released = true
	if !s.sourcePublished(a) {
		t.Fatal("a publication that never names the revision leaves the check waiting for good")
	}
	r.Released = false
	r.Transitions = append(r.Transitions, &v1.ReleaseTransition{State: transitionWaiting, Changes: []*v1.ReleaseChange{
		{Kind: "git-ref", Id: "main", Desired: "source"},
	}})
	if s.sourcePublished(a) {
		t.Fatal("a push that is not confirmed counts as the published source")
	}
	r.Attempts = append(r.Attempts, &v1.Effect{Destination: push, Confirmed: true})
	if !s.sourcePublished(a) {
		t.Fatal("a confirmed push of the revision does not publish the source")
	}
	legacy := &state{id: "app", Design: &v1.Design{Releases: []*v1.Release{{
		Candidate: "list-candidate", Attempts: []*v1.Effect{{Destination: "app", Confirmed: true}},
	}}}}
	if !legacy.sourcePublished(a) {
		t.Fatal("a Release without guarded operations keeps its first confirmed destination as the source")
	}
}

// The hosted check of a Release's Candidate must not route to a batch that
// did not ship its revision. With no open member to route to, the lookup would
// need a database, so a routed failure surfaces as an error here.
func TestHostedFailureRoutesOnlyToItsBatch(t *testing.T) {
	s := &state{id: "list", Design: &v1.Design{
		Attempts: []*v1.CommandAttempt{{
			Id: "hosted/other-candidate/ci", Origin: hostedOrigin, Subject: subject(candidateKind, "other-candidate"),
			Manifest: &v1.InputManifest{Revision: "new"}, Ended: 5, Observation: "o1",
		}},
		Observations: []*v1.Observation{{Id: "o1", ExitCode: proto.Int32(1), Revision: "old"}},
	}}
	b := &v1.ShippingBatch{
		Id:        "batch",
		Host:      "list",
		Candidate: "list-candidate",
		Revision:  "new",
		Members: []*v1.ShippingMember{
			{Design: "list", Candidate: "list-candidate"},
			{Design: "other", Candidate: "other-candidate"},
		},
	}
	var c Controller
	if err := c.routeHosted(t.Context(), s, b); err != nil {
		t.Fatalf("a failure of another batch's candidate was routed: %v", err)
	}
	s.Attempts[0].Subject = subject(candidateKind, b.Candidate)
	s.Attempts[0].Manifest.Revision = "old"
	if err := c.routeHosted(t.Context(), s, b); err != nil {
		t.Fatalf("a failure of another revision was routed: %v", err)
	}
}

// Two Designs ship one commit. When the Design that holds the Release has
// closed, a check that exits 75 tells the owner of the open one and no Engineer.
func TestSharedCommitNoResultReachesItsOpenDesign(t *testing.T) {
	t.Parallel()
	const cause = "hosted check gave no result"
	for name, delivered := range map[string]bool{"one is open": false, "both are closed": true} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t)
			gate := y.target("gate")
			release := func() {
				if err := os.WriteFile(gate, nil, 0o600); err != nil {
					t.Error(err)
				}
			}
			t.Cleanup(func() { release(); y.Wait() })
			y.policy["hosted"] = []any{map[string]string{
				"id": "ci", "command": "until test -e " + gate + "; do sleep 0.01; done; exit 75",
			}}
			y.agree()
			shared := y.commit(y.base, map[string]string{"list": shippedList})
			y.design("list", shared, nil)
			y.design("other", shared, nil)
			turn := func() {
				for range 6 {
					for _, record := range []string{"list", "other", laneID(y.repo)} {
						y.pass(record)
					}
				}
			}
			turn()
			b := y.lane().Batches[0]
			host, member := b.Host, "list"
			if host == "list" {
				member = "other"
			}
			if len(b.Members) != 2 || host == b.Id {
				t.Fatalf("want one Release of one commit without a combination: %v", b)
			}
			y.turns(
				"Shipper",
				turn,
				func() bool { return y.state(host).release(host+"-candidate").GetExecution() != "" },
			)
			y.publish(host)
			turn()
			if !y.released(member).GetReleased() {
				t.Fatalf("%s has no shared receipt: %v", member, y.released(member))
			}
			deliver := func(design string) {
				y.edit(design, func(s *state) { s.Delivered = &v1.Fulfillment{Explanation: "It works"} })
			}
			deliver(host)
			if delivered {
				deliver(member)
			}
			release()
			y.turns(
				"hosted result",
				turn,
				func() bool { return y.state(host).attempt(hostedOrigin+"/"+host+"-candidate/ci").GetEnded() != 0 },
			)
			y.Controller = y.restarted()
			y.settle()
			y.settle()
			want := 1
			if delivered {
				want = 0
			}
			if got := y.notices(member, cause); got != want {
				t.Fatalf("want %d notices of no result in %s, got %d", want, member, got)
			}
			if y.waking(member, "hosted check") != 0 || y.notices(host, cause) != 0 {
				t.Fatalf("a check with no result woke an Engineer or reached the closed %s", host)
			}
			if !y.state(host).observed(hostedOrigin + "/" + host + "-candidate/ci") {
				t.Fatal("the closed Design lost the result")
			}
		})
	}
}

// A publication that is not the source does not start the hosted check. The
// check runs once, after the push of the revision is confirmed.
func TestHostedCheckWaitsForItsRevisionAfterAnotherWrite(t *testing.T) {
	w := newSite(t)
	bindings, ok := w.policy["bindings"].([]any)
	if !ok {
		t.Fatal("no bindings")
	}
	w.policy["bindings"] = append(bindings, map[string]any{
		"id": "source", "command": []string{"./tools/change", w.world}, "enforces": true, "synchronous": true,
		"writes": []any{map[string]any{"kind": "git-ref", "id": "*", "action": "publish"}},
	})
	w.policy["hosted"] = []any{map[string]string{
		"id": "ci", "command": "git rev-parse HEAD >> " + w.target("hosted") + "; exit 1",
	}}
	w.set("notice", "none")
	w.set("main", "old")
	w.agree()
	w.owing("git-ref:main")
	candidate := w.state("list").Candidates[0]
	revision := candidate.Revision
	w.permit("list", "notice", &v1.ShippingInstruction{}, "announce announcement notice")
	w.shipping("notice", w.proposal("notice", "announcement", "notice", "announce", "none", "soon"))
	w.in("list", "notice", transitionDone, "")
	w.settle()
	hosted := hostedOrigin + "/" + candidate.Submission.GetId() + "/ci"
	if w.ran("hosted") != 0 {
		t.Fatalf("the check ran %d times before its revision was published", w.ran("hosted"))
	}
	why := w.state("list").attempt(hosted).GetStatus().GetCondition().GetReason()
	if !strings.Contains(why, "no operation publishes "+revision) {
		t.Fatalf("the waiting check does not say why it waits: %q", why)
	}
	push := w.proposal("source", "git-ref", "main", "publish", "old", revision)
	push.Apply.Binding = "source"
	w.permit("list", "source", &v1.ShippingInstruction{}, "publish git-ref main")
	w.shipping("source", push)
	w.settle()
	ran, err := os.ReadFile(w.target("hosted"))
	if err != nil || string(ran) != revision+"\n" {
		t.Fatalf("want one check of %s after the push: %q, %v", revision, ran, err)
	}
}
