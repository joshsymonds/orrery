package delivery

import (
	"fmt"
	"os"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/store"
)

func TestPrivateStartSupersededBeforeCommit(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	m := y.publicationProposal()
	m.Decision, m.OwnerInstruction = agreeDecision, "Agree without starting."
	y.ownerDecision(m)
	if _, err := y.recordDecision(m); err != nil {
		t.Fatal(err)
	}
	y.edit("list", func(s *state) {
		y.history(s, owner, "private", "message", "Start publishing.", subject(designKind, s.id))
	})
	start := &v1.DesignSubmission{
		DesignId: "list", OperationId: "start", ExpectedGeneration: 1,
		Decision: startDecision, OwnerInstruction: "Start publishing.",
	}
	ctx := t.Context()
	s := y.state("list")
	if err := y.submit(ctx, s, publicationActor, start, new(v1.DesignReceipt)); err != nil {
		t.Fatal(err)
	}
	y.ownerDecision(&v1.DesignSubmission{OperationId: "cancel", OwnerInstruction: "Do not publish."})
	if err := y.save(ctx, s); err == nil || y.state("list").Generation != 1 {
		t.Fatal("superseded private START committed a delivery mandate", err)
	}
}

func TestDraftPublicationStaysWithCheckout(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	draft := y.publicationProposal()
	draft.Decision, draft.OwnerInstruction = draftDecision, "Draft delivery to the online services."
	y.ownerDecision(draft)
	if _, err := y.recordDecision(draft); err != nil {
		t.Fatal(err)
	}
	y.Controller = y.restarted()
	original := y.target("original")
	if err := os.Rename(y.repo, original); err != nil {
		t.Fatal(err)
	}
	y.repo = original
	y.git("clone", "-q", original, draft.Repository)
	y.repo = draft.Repository
	start := &v1.DesignSubmission{
		DesignId: "list", OperationId: "start", ExpectedDraft: "begin",
		Decision: startDecision, OwnerInstruction: "Start the draft.",
	}
	y.ownerDecision(start)
	if _, err := y.recordDecision(start); err == nil {
		t.Fatal("started an unverified draft on a replacement checkout")
	}
	fresh := y.publicationProposal()
	fresh.OperationId, fresh.ExpectedDraft = "replacement", draft.OperationId
	fresh.Publication, fresh.Audience = unstated, ""
	fresh.OwnerInstruction = "Start work on the replacement."
	y.ownerDecision(fresh)
	if r, err := y.recordDecision(fresh); err != nil || r.Mandate != "" || r.Publication != acceptanceOnly {
		t.Fatalf("replacement checkout inherited draft publication: %v %v", r, err)
	}
}

func TestPrivateStartBeforeFirstPrompt(t *testing.T) {
	y := newYard(t)
	y.agree()
	y.design("list", y.base, func(d *v1.Design) {
		d.Agreements[0].Intent = "Print lists"
	})
	ctx := t.Context()
	add := store.EngineAdd{ID: publicationActor, Kind: store.KindEngine, Host: y.host, Dir: y.repo}
	if err := y.db.ApplyEngine(ctx, []store.EngineOp{add}, y.now()); err != nil {
		t.Fatal(err)
	}
	m := &v1.DesignSubmission{
		DesignId: "list", OperationId: "start", ExpectedGeneration: 1,
		Decision: startDecision, OwnerInstruction: "Start publishing.",
	}
	y.edit("list", func(s *state) {
		y.history(s, owner, "private", "message", m.OwnerInstruction, subject(designKind, s.id))
	})
	s := y.state("list")
	if err := y.submit(ctx, s, publicationActor, m, new(v1.DesignReceipt)); err != nil {
		t.Fatal(err)
	}
	y.ownerDecision(&v1.DesignSubmission{OperationId: "cancel", OwnerInstruction: "Do not publish."})
	if err := y.save(ctx, s); err == nil {
		t.Fatal("first owner prompt did not supersede private START")
	}
	if err := y.db.ApplyEngine(
		ctx,
		[]store.EngineOp{store.EngineInterrupt{ID: publicationActor}},
		y.now(),
	); err != nil {
		t.Fatal(err)
	}
	if _, err := y.recordDecision(m); err == nil || y.state("list").Generation != 1 {
		t.Fatal("interrupt treated as an empty conversation")
	}
}

func TestRejectQuotedStart(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	m := y.publicationProposal()
	m.OwnerInstruction = "“" + m.OwnerInstruction + "”"
	y.ownerDecision(m)
	if _, err := y.recordDecision(m); err == nil || y.state("list").Generation != 0 {
		t.Fatal("quoted START authorized publication")
	}
}

func TestLegacyPublicationStart(t *testing.T) {
	y := newYard(t)
	y.agree()
	y.design("list", y.base, func(d *v1.Design) {
		d.Agreements[0].AuthorizeWork = false
		d.Agreements[0].Intent = "Print lists"
		d.Execution = paused
	})
	m := &v1.DesignSubmission{
		DesignId: "list", ExpectedGeneration: 1, OperationId: "start",
		Decision: startDecision, OwnerInstruction: "Start and deliver as agreed.",
	}
	y.ownerDecision(m)
	r, err := y.recordDecision(m)
	if err != nil || r.Mandate != "list/start" || r.Audience != y.target("app") ||
		!slices.Equal(r.DeliveryBounds.GetDestinations(), []string{y.target("app")}) {
		t.Fatalf("legacy delivery was not delegated within its file grant: %v %v", r, err)
	}
}

func TestLegacyPublicationConflict(t *testing.T) {
	a := &v1.AgreeRequest{
		AuthorizeWork: true,
		Publication:   publicationRequired,
		Destinations:  []string{"service:west", "service:east"},
	}
	p := repositoryPolicy{Exclusions: []string{"service:east"}}
	if err := reconcilePublication(a, p, false); err == nil {
		t.Fatal("an excluded legacy destination supplied the audience", a)
	}
}

func (y *yard) saveTerms(version int64, p repositoryPolicy) {
	y.t.Helper()
	// Each edit has its own owner message and replay receipt.
	if p.Provenance == "" {
		p.Provenance = fmt.Sprintf("owner message %d", version)
	}
	id, err := y.localRepositoryID(y.t.Context(), y.repo)
	if err != nil || id == "" {
		y.t.Fatal("need local project", err)
	}
	if err := y.saveRepository(y.t.Context(), repositoryRecord{Version: version, Project: id, Policy: p}); err != nil {
		y.t.Fatal(err)
	}
}

func TestReaffirmAfterTimingEdit(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	m := y.publicationProposal()
	y.ownerDecision(m)
	if _, err := y.recordDecision(m); err != nil {
		t.Fatal(err)
	}
	y.tell("list", "stop", &v1.ShippingInstruction{Withdraw: "list/begin"})
	y.saveTerms(
		1,
		repositoryPolicy{Provenance: "timing edit", Schedule: repositorySchedule{WaitSeconds: proto.Int64(60)}},
	)
	again := &v1.DesignSubmission{
		DesignId: "list", ExpectedGeneration: 1, OperationId: "again",
		Decision: startDecision, OwnerInstruction: "Continue on the same terms.",
	}
	y.ownerDecision(again)
	r, err := y.recordDecision(again)
	if err != nil || r.Generation != 1 || r.Mandate != "" || y.state("list").mandate() != nil {
		t.Fatalf("timing edit renewed withdrawn mandate: %v %v", r, err)
	}
}

func TestDefaultsChangedBeforeCommit(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	m := y.publicationProposal()
	m.Publication, m.Audience, m.OwnerInstruction = unstated, "", "Start with the defaults."
	y.ownerDecision(m)
	ctx := t.Context()
	s := y.state("list")
	if err := y.submit(ctx, s, publicationActor, m, new(v1.DesignReceipt)); err != nil || s.mandate() != nil {
		t.Fatal("expected no project default", err)
	}
	y.saveTerms(1, repositoryPolicy{Mandate: true, Audience: "online"})
	if err := y.save(ctx, s); err == nil || y.state("list").Generation != 0 {
		t.Fatal("ignored a newly recorded default", err)
	}
	s = y.state("list")
	if err := y.submit(ctx, s, publicationActor, m, new(v1.DesignReceipt)); err != nil || s.mandate() == nil {
		t.Fatal("expected project default", err)
	}
	y.saveTerms(2, repositoryPolicy{Audience: "online"})
	if err := y.save(ctx, s); err == nil || y.state("list").Generation != 0 {
		t.Fatal("saved superseded repository mandate", err)
	}
	r, err := y.recordDecision(m)
	if err != nil || r.Publication != acceptanceOnly || r.Mandate != "" {
		t.Fatal("retry must resolve current terms", r, err)
	}
}

func TestDraftCannotRebindActiveCheckout(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.write(projectFile, projectTOML)
	y.agree()
	m := y.publicationProposal()
	m.Repository = "."
	y.ownerDecision(m)
	if _, err := y.recordDecision(m); err != nil {
		t.Fatal(err)
	}
	y.saveTerms(1, repositoryPolicy{Revoked: true})
	clone := y.target("clone")
	y.git("clone", "-q", y.repo, clone)
	if err := os.Rename(y.repo, y.target("previous")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(clone, y.repo); err != nil {
		t.Fatal(err)
	}
	m.OperationId, m.Decision, m.ExpectedGeneration, m.OwnerInstruction = "draft", draftDecision, 1, "Draft a replacement."
	y.ownerDecision(m)
	_, draftErr := y.recordDecision(m)
	s := y.state("list")
	p, err := y.submissionDefaults(t.Context(), s.agreement().Repository, s.Checkout)
	if err != nil || !p.Revoked {
		t.Fatalf("draft detached a live revocation: %v %v %v", p, err, draftErr)
	}
}

func TestExplicitRouteChange(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	m := y.publicationProposal()
	y.saveTerms(1, repositoryPolicy{Destinations: []string{"service:old"}})
	y.ownerDecision(m)
	if _, err := y.recordDecision(m); err != nil {
		t.Fatal(err)
	}
	y.saveTerms(2, repositoryPolicy{Destinations: []string{"service:new"}})
	next := &v1.DesignSubmission{
		DesignId: "list", OperationId: "route", ExpectedGeneration: 1,
		Decision: startDecision, OwnerInstruction: "Continue delivery on the same terms.",
	}
	y.ownerDecision(next)
	if _, err := y.recordDecision(next); err == nil {
		t.Fatal("silently changed destinations")
	}
	next.Destinations = []string{"service:new"}
	if _, err := y.recordDecision(next); err == nil {
		t.Fatal("role supplied a route change without owner words")
	}
	next.OperationId, next.OwnerInstruction = "replace", "Start delivery to the online services via service:new."
	y.ownerDecision(next)
	r, err := y.recordDecision(next)
	if err != nil || r.Generation != 2 || r.Audience != m.Audience || r.Mandate != "list/replace" ||
		!slices.Equal(r.DeliveryBounds.GetDestinations(), next.Destinations) {
		t.Fatalf("explicit same-audience amendment: %v %v", r, err)
	}
}

func TestCombinedPublicationExclusion(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	m := y.publicationProposal()
	y.saveTerms(1, repositoryPolicy{Exclusions: []string{"artifact:public"}})
	y.ownerDecision(m)
	if _, err := y.recordDecision(m); err != nil {
		t.Fatal(err)
	}
	y.saveTerms(2, repositoryPolicy{})
	s := y.state("list")
	member := &v1.ShippingMember{Design: "list", Destinations: []string{"artifact:internal"}}
	r := &v1.Release{Destinations: []string{"artifact:internal", "artifact:public"}}
	if err := s.currentPublication(t.Context(), member, r); err == nil {
		t.Fatal("published a combined revision outside a source's agreed limits")
	}
	r.Dropped = []string{"artifact:public"}
	if err := s.currentPublication(t.Context(), member, r); err != nil {
		t.Fatal(err)
	}
}

func TestDispatchPolicyChange(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	y.design("list", y.base, intended(publicationRequired))
	if err := y.allowDelivery("list"); err != nil {
		t.Fatal(err)
	}
	y.settle()
	y.admitService("list")
	ctx := t.Context()
	s := y.state("list")
	r := s.release("list-candidate")
	terms := func() *approvals {
		t.Helper()
		a, err := y.approvals(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	check := func(a *approvals) error {
		m := a.lane.members(s, r, s.candidate(r.Candidate))[0]
		return s.checkDestinations(ctx, a, m, r, y.now())
	}
	if err := check(terms()); err != nil {
		t.Fatal(err)
	}
	y.saveTerms(1, repositoryPolicy{Revoked: true})
	before := terms()
	y.saveTerms(2, repositoryPolicy{Schedule: repositorySchedule{Hold: true}, Provenance: "hold"})
	if err := check(before); err == nil {
		t.Fatal("mixed revoked and held versions to authorize dispatch")
	}
}
