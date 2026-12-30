package delivery

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/store"
)

const publicationActor = "list-conversation"

func (y *yard) ownerDecision(m *v1.DesignSubmission) {
	y.t.Helper()
	var ops []store.EngineOp
	if _, err := y.db.EngineSession(y.t.Context(), publicationActor); err != nil {
		ops = append(ops, store.EngineAdd{ID: publicationActor, Kind: store.KindEngine, Host: y.host, Dir: y.repo})
	}
	ops = append(
		ops,
		store.EnginePrompt{
			ID:            publicationActor,
			PromptID:      m.OperationId,
			Text:          m.OwnerInstruction,
			OwnerVerified: true,
			Sender:        store.PromptSenderOwner,
		},
	)
	if err := y.db.ApplyEngine(y.t.Context(), ops, y.now()); err != nil {
		y.t.Fatal(err)
	}
}

func (y *yard) recordDecision(m *v1.DesignSubmission) (*v1.DesignReceipt, error) {
	ctx := y.t.Context()
	result := new(v1.DesignReceipt)
	err := y.Controller.write(ctx, publicationActor, m, result, func(s *state) error {
		return y.submit(ctx, s, publicationActor, proto.CloneOf(m), result)
	})
	return result, err
}

func (y *yard) publicationProposal() *v1.DesignSubmission {
	return &v1.DesignSubmission{
		DesignId:         "list",
		OperationId:      "begin",
		Decision:         startDecision,
		OwnerInstruction: "Start list and deliver it to the online services.",
		Publication:      publicationRequired,
		Audience:         "online services",
		Intent:           "Print lists",
		Repository:       y.repo,
		Base:             y.base,
		Blueprints:       []*v1.Blueprint{{Id: "empty", Expected: "list prints []"}},
	}
}

func TestConversationPublication(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	m := y.publicationProposal()
	y.ownerDecision(m)
	receipt, err := y.recordDecision(m)
	if err != nil {
		t.Fatal(err)
	}
	y.Controller = y.restarted()
	s := y.state(m.DesignId)
	if grant := s.mandate(); grant.GetId() != "list/begin" || grant.Generation != 1 || grant.Repository ||
		len(s.Grants) != 0 {
		t.Fatalf("verified START did not delegate this generation alone: %v, receipt %v", grant, receipt)
	}
	if receipt.Audience != m.Audience || receipt.Mandate != "list/begin" ||
		!proto.Equal(receipt.DeliveryBounds, s.agreement().DeliveryBounds) {
		t.Fatal(receipt)
	}
	y.tell("list", "stop", &v1.ShippingInstruction{Withdraw: "list/begin"})
	y.Controller = y.restarted()
	again, err := y.recordDecision(m)
	if err != nil || !proto.Equal(receipt, again) || y.state("list").mandate() != nil {
		t.Fatalf("retry after withdrawal: %v %v", again, err)
	}
}

func TestConversationScopeDecisions(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	m := y.publicationProposal()
	m.Decision = draftDecision
	m.OwnerInstruction = "Save delivery to the online services as a draft."
	y.ownerDecision(m)
	if _, err := y.recordDecision(m); err != nil {
		t.Fatal(err)
	}
	if s := y.state("list"); len(s.Instructions) != 0 || s.Draft.DelegateDelivery {
		t.Fatal("draft granted delivery")
	}
	agree := &v1.DesignSubmission{
		DesignId:         "list",
		OperationId:      "agree",
		ExpectedDraft:    "begin",
		Decision:         agreeDecision,
		OwnerInstruction: "Agree without starting.",
	}
	y.ownerDecision(agree)
	if _, err := y.recordDecision(agree); err != nil {
		t.Fatal(err)
	}
	if s := y.state(
		"list",
	); len(s.Instructions) != 0 || s.agreement().DelegateDelivery ||
		s.agreement().Audience != m.Audience {
		t.Fatal("agreement changed the audience or granted delivery")
	}
	start := &v1.DesignSubmission{
		DesignId:           "list",
		OperationId:        "start",
		ExpectedGeneration: 1,
		Decision:           startDecision,
		OwnerInstruction:   "Start.",
	}
	y.ownerDecision(start)
	staleStart := proto.CloneOf(start)
	staleStart.OwnerInstruction = agree.OwnerInstruction
	if _, err := y.recordDecision(staleStart); err == nil {
		t.Fatal("stale agreement authorized work")
	}
	if _, err := y.recordDecision(start); err != nil {
		t.Fatal(err)
	}
	if s := y.state("list"); s.mandate().GetGeneration() != 2 {
		t.Fatal("START missed agreed delivery")
	}
	stop := &v1.DesignSubmission{
		DesignId:           "list",
		OperationId:        "accept",
		ExpectedGeneration: 2,
		Decision:           startDecision,
		Publication:        acceptanceOnly,
		OwnerInstruction:   "Continue through acceptance only.",
	}
	y.ownerDecision(stop)
	if _, err := y.recordDecision(stop); err != nil {
		t.Fatal(err)
	}
	if s := y.state("list"); s.mandate() != nil || s.agreement().Audience != "" || len(s.Instructions) != 1 {
		t.Fatal("acceptance retained authority")
	}
}

func TestConversationFileSettings(t *testing.T) {
	y := newYard(t)
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), func(d *v1.Design) {
		a := d.Agreements[0]
		a.Intent = "Print lists"
		a.SingleReviewer = true
	})
	m := &v1.DesignSubmission{
		DesignId:           "list",
		OperationId:        "change",
		ExpectedGeneration: 1,
		Decision:           startDecision,
		OwnerInstruction:   "Print all lists. Stop at acceptance.",
		Intent:             "Print all lists",
		Repository:         y.repo,
		Base:               y.base,
		Blueprints:         []*v1.Blueprint{{Id: "empty", Expected: "list prints []"}},
		Publication:        acceptanceOnly,
	}
	y.ownerDecision(m)
	if _, err := y.recordDecision(m); err != nil {
		t.Fatal(err)
	}
	s := y.state("list")
	a := s.agreement()
	if a.Intent != "Print all lists" || s.mandate() != nil || len(a.Destinations) != 0 ||
		!a.SingleReviewer || a.Profiles[shipper] != "test" || a.Artifact != "list" || a.CheckTimeoutSeconds != 0 {
		t.Fatalf("wrong amended settings %v", a)
	}
}

func TestPublicationDefaults(t *testing.T) {
	defaults := repositoryPolicy{
		Mandate:      true,
		Audience:     "online",
		Destinations: []string{"service:app", "service:retired"},
		Exclusions:   []string{"service:retired", "guest"},
		Provenance:   "owner",
	}
	for _, tc := range []struct {
		name       string
		policy     repositoryPolicy
		scope      v1.Publication
		audience   string
		want       v1.Publication
		recipients string
		refusal    string
	}{
		{"default", defaults, unstated, "", publicationRequired, "online", ""},
		{"owner narrower", defaults, publicationRequired, "desk", publicationRequired, "desk", ""},
		{"owner declines", defaults, acceptanceOnly, "", acceptanceOnly, "", ""},
		{"absent", repositoryPolicy{}, unstated, "", acceptanceOnly, "", ""},
		{"not approved", repositoryPolicy{Audience: "online"}, unstated, "", acceptanceOnly, "", ""},
		{"ambiguous", repositoryPolicy{}, publicationRequired, "", unstated, "", "audience"},
		{"revoked", repositoryPolicy{Revoked: true}, publicationRequired, "desk", unstated, "", "revoked"},
		{"excluded", defaults, publicationRequired, "guest", unstated, "", "excluded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &v1.AgreeRequest{AuthorizeWork: true, Publication: tc.scope, Audience: tc.audience}
			err := reconcilePublication(a, tc.policy, true)
			if tc.refusal != "" {
				refusedWith(t, err, tc.refusal)
				return
			}
			if err != nil || a.Publication != tc.want || a.Audience != tc.recipients ||
				a.DelegateDelivery != (tc.want == publicationRequired) {
				t.Fatalf("terms %v: %v", a, err)
			}
			if tc.want == publicationRequired {
				if b := a.DeliveryBounds; b.GetProvenance() != "owner" || len(b.Destinations) != 1 ||
					b.Destinations[0] != "service:app" ||
					len(b.Exclusions) != 2 {
					t.Fatal(b)
				}
			}
		})
	}
}

func TestPublicationBounds(t *testing.T) {
	a := &v1.AgreeRequest{AuthorizeWork: true, Publication: publicationRequired, Audience: "online"}
	p := repositoryPolicy{Mandate: true, Destinations: []string{"service:app"}, Exclusions: []string{"guest"}}
	if err := reconcilePublication(a, p, true); err != nil {
		t.Fatal(err)
	}
	if err := reconcilePublication(a, repositoryPolicy{}, false); err != nil {
		t.Fatal(err)
	}
	d := &v1.Design{Agreements: []*v1.AgreeRequest{a}, Generation: 1}
	s := &state{Design: d}
	for _, tc := range []struct {
		target, destination string
		allowed             bool
	}{
		{"desk", "service:other", false}, {"guest", "service:app", false}, {"desk", "service:app", true},
	} {
		decision := &v1.AudienceDecision{
			Source: "inventory",
			Members: []*v1.AudienceMember{
				{
					Target:       tc.target,
					Destinations: []string{tc.destination},
					State:        v1.AudienceState_AUDIENCE_STATE_REQUIRED,
				},
			},
		}
		err := s.resolveAudience(t.Context(), "resolve", shipper, false, decision, time.Now())
		if (err == nil) != tc.allowed {
			t.Fatalf("audience %+v: %v", tc, err)
		}
		if !tc.allowed {
			d.Audience = nil
		}
	}
	for _, current := range []repositoryPolicy{{Revoked: true}, {Exclusions: []string{"desk"}}, {Exclusions: []string{"service:app"}}, {Destinations: []string{"service:other"}}} {
		if err := s.checkPublicationPolicy(current); err == nil {
			t.Fatalf("pending command ignored current limits %v", current)
		}
	}
	if err := s.checkPublicationPolicy(repositoryPolicy{}); err != nil {
		t.Fatal(err)
	}
}

func TestConversationRelease(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	m := y.publicationProposal()
	y.ownerDecision(m)
	if _, err := y.recordDecision(m); err != nil {
		t.Fatal(err)
	}
	rev := y.commit(y.base, map[string]string{"notes": "accepted"})
	y.edit("list", func(s *state) { y.proposeSource(s, "list", rev) })
	y.acceptSource("list")
	y.settle()
	y.admitService("list")
	write := fmt.Sprintf(`{"capture":{"argv":["cp","notes",%q]}}`, y.target("live"))
	y.deliveryStep("list", "publish", write)
	y.Controller = y.restarted()
	read := y.deliveryStep(
		"list",
		"inspect",
		fmt.Sprintf(`{"capture":{"argv":["cat",%q],"readback":true}}`, y.target("live")),
	)
	if read.Observation.Evidence.Text != "accepted" {
		t.Fatal(read)
	}
	y.deliveryStep(
		"list",
		"proof",
		`{"confirm":{"destination":"service:app","observation":"inspect","explanation":"Read back accepted contents","health":"healthy"}}`,
	)
	if s := y.state(
		"list",
	); !s.release("list-candidate").Released || len(s.Grants) > 0 ||
		!slices.Equal(s.attempt("publish").DeliveryMandates, []string{"list/begin"}) {
		t.Fatal("publication did not use START alone")
	}
}

func TestConversationConcurrentStart(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	m := y.publicationProposal()
	y.ownerDecision(m)
	other := proto.CloneOf(m)
	other.OperationId = "also"
	results := make(chan error, 2)
	for _, item := range []*v1.DesignSubmission{m, other} {
		go func() { _, err := y.recordDecision(item); results <- err }()
	}
	first, second := <-results, <-results
	if (first == nil) == (second == nil) || len(y.state("list").Instructions) != 1 {
		t.Fatalf("racing START decisions: %v %v", first, second)
	}
}

func TestStaleDirectorMessage(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	m := y.publicationProposal()
	m.Decision = agreeDecision
	m.OwnerInstruction = "Agree only."
	y.ownerDecision(m)
	if _, err := y.recordDecision(m); err != nil {
		t.Fatal(err)
	}
	y.edit("list", func(s *state) {
		y.history(s, owner, "private", "message", "Start publishing.", subject(designKind, s.id))
	})
	start := &v1.DesignSubmission{
		DesignId:           "list",
		OperationId:        "start",
		ExpectedGeneration: 1,
		Decision:           startDecision,
		OwnerInstruction:   "Do not start.",
	}
	y.ownerDecision(start)
	start.OwnerInstruction = "Start publishing."
	if _, err := y.recordDecision(start); err == nil || y.state("list").mandate() != nil {
		t.Fatal("stale private message overrode newer verified owner prompt")
	}
}

func TestDraftPublicationStaysWithRepository(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	draft := y.publicationProposal()
	draft.Decision = draftDecision
	draft.OwnerInstruction = "Draft delivery to the online services."
	y.ownerDecision(draft)
	if _, err := y.recordDecision(draft); err != nil {
		t.Fatal(err)
	}
	start := y.publicationProposal()
	start.OperationId, start.ExpectedDraft = "other", "begin"
	start.Publication, start.Audience = unstated, ""
	start.OwnerInstruction = "Start work in the other project."
	start.Repository = y.target("other")
	y.git("clone", "-q", y.repo, start.Repository)
	y.ownerDecision(start)
	receipt, err := y.recordDecision(start)
	if err != nil || receipt.GetPublication() != acceptanceOnly || receipt.GetMandate() != "" {
		t.Fatalf("scope crossed repository boundary: %v %v", receipt, err)
	}
}

func TestConversationStartSupersededBeforeCommit(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	m := y.publicationProposal()
	y.ownerDecision(m)
	ctx := t.Context()
	s := y.state(m.DesignId)
	if err := y.submit(ctx, s, publicationActor, m, new(v1.DesignReceipt)); err != nil {
		t.Fatal(err)
	}
	y.ownerDecision(&v1.DesignSubmission{OperationId: "cancel", OwnerInstruction: "Do not publish."})
	if err := y.save(ctx, s); err == nil || y.state(m.DesignId).Generation != 0 {
		t.Fatal("superseded START committed a delivery mandate", err)
	}
}
