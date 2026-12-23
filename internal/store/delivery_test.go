package store

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

const (
	graphDesignID   = "joined-behavior"
	graphContractID = "example-1234567/agreement"
	graphFirstID    = "example-1234567/first"
	graphSecondID   = "client-1234567/second"
	graphAgreement  = `{"id":"example-1234567/agreement","title":"Joined result","repository":"/work/example",
		"intent":"Two repositories behave as one","requirements":[
		{"id":"R7","text":"Joined result","item":{"conclusion":"Output agrees"}},
		{"id":"R3","text":"Shared interface","item":{"conclusion":"Interface works"}}]}`
)

func graphStore(t *testing.T) *Store {
	t.Helper()
	return graphStoreWithAgreement(t, graphAgreement)
}

func graphStoreWithAgreement(t *testing.T, body string) *Store {
	t.Helper()
	store := openEpicStore(t)
	addPendingEngines(t, store, "writer")
	design := Design{ID: graphDesignID, Title: "Both together", Conversation: "writer", Created: time.Unix(100, 0)}
	if err := store.CreateDesign(t.Context(), design); err != nil {
		t.Fatal(err)
	}
	proposal := ContractVersion{
		Title:      "Joined result",
		Repository: "/work/example",
		Body:       body,
		Writer:     "writer",
		At:         101,
	}
	if err := store.ProposeContractInDesign(t.Context(), graphDesignID, graphContractID, proposal); err != nil {
		t.Fatal(err)
	}
	return store
}

func graphProposal() *v1.DeliveryDecideRequest {
	first := &v1.DeliveryChange{
		Id:            graphFirstID,
		Title:         "Interface",
		Repository:    "/work/example",
		Host:          "local",
		Base:          strings.Repeat("a", 40),
		Target:        "main",
		Reason:        "Both callers need the interface",
		Owns:          []string{"R3"},
		Contributes:   []string{"R7"},
		Specification: `{"id":"example-1234567/first","title":"Interface","repository":"/work/example","requirements":[{"id":"R3","text":"Shared interface"},{"id":"R7","text":"Server half"}]}`,
	}
	second := &v1.DeliveryChange{
		Id:            graphSecondID,
		Title:         "Client",
		Repository:    "/work/client",
		Host:          "local",
		Base:          strings.Repeat("b", 40),
		Target:        "main",
		Reason:        "Consumer proves the whole",
		Owns:          []string{"R7"},
		After:         []*v1.DeliveryDependency{{Change: graphFirstID, Reason: "Imports interface"}},
		Specification: `{"id":"client-1234567/second","title":"Client","repository":"/work/client","requirements":[{"id":"R7","text":"Joined result"}]}`,
	}
	return &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Version:  1,
		Action:   "plan",
		Reason:   "Interface then consumer",
		Proposed: &v1.DeliveryPlan{Changes: []*v1.DeliveryChange{first, second}},
	}
}

func decideGraph(t *testing.T, store *Store, request *v1.DeliveryDecideRequest) *v1.DeliveryRecord {
	t.Helper()
	record, err := store.DecideDelivery(
		t.Context(),
		request,
		"director",
		"writer",
		time.Unix(102, 0),
		nil,
		emptyDeliveryStage,
	)
	if err != nil {
		t.Fatalf("decide %s: %v", request.GetAction(), err)
	}
	return record
}

func getGraph(t *testing.T, store *Store, request *v1.DeliveryGetRequest) *v1.DeliveryRecord {
	t.Helper()
	record, err := store.Delivery(t.Context(), request)
	if err != nil {
		t.Fatalf("get %v: %v", request, err)
	}
	return record
}

func TestDeliveryVersionsAndGraphLookups(t *testing.T) {
	t.Parallel()
	store := graphStore(t)
	request := graphProposal()
	first := decideGraph(t, store, request)
	if first.GetDesign() != graphDesignID || first.GetState() != "proposed" || first.GetOwnerVersion() != 0 ||
		first.GetAcceptedPlan() != 0 ||
		first.GetPlan().GetRevision() != 1 ||
		first.GetPlan().GetVersion() != 1 ||
		len(first.GetPlan().GetChanges()) != 2 {
		t.Fatalf("first proposal = %v", first)
	}
	if request.GetProposed().GetRevision() != 0 || request.Proposed.Changes[0].GetNumber() != 0 {
		t.Fatal("decision mutated caller's plan")
	}
	if got := first.Requirements[0]; got.GetId() != "R7" || got.GetOwner() != graphSecondID ||
		got.GetClaim() != "Joined result" ||
		got.GetConclusion() != "Output agrees" ||
		len(got.Contributors) != 1 ||
		got.Contributors[0] != graphFirstID {
		t.Fatalf("combined R7 = %v", got)
	}
	if got := getGraph(t, store, &v1.DeliveryGetRequest{Design: graphDesignID}); !proto.Equal(got, first) {
		t.Fatalf("by design = %v", got)
	}
	if got := getGraph(
		t,
		store,
		&v1.DeliveryGetRequest{Change: graphFirstID, Requirement: "R3"},
	); len(got.Requirements) != 1 ||
		got.Requirements[0].GetOwner() != graphFirstID {
		t.Fatalf("by change = %v", got)
	}
	if _, err := store.DecideDelivery(
		t.Context(),
		request,
		"director",
		"writer",
		time.Unix(103, 0),
		nil,
		emptyDeliveryStage,
	); err == nil {
		t.Fatal("stale graph write accepted")
	}
	request.Plan = 1
	request.Reason = "Show the consumer first"
	changes := request.Proposed.Changes
	changes[0], changes[1] = changes[1], changes[0]
	changes[0].Number = 99
	changes[0].Phase = "released"
	changes[0].AuthorizedVersion = 99
	second := decideGraph(t, store, request)
	if second.GetVersion() != 1 || second.GetPlan().GetRevision() != 2 || len(second.Decisions) != 2 ||
		second.Decisions[1].GetReason() != request.Reason ||
		second.Decisions[1].GetActor() != "director" ||
		second.Decisions[1].GetSession() != "writer" {
		t.Fatalf("second proposal = %v", second)
	}
	if got := second.Plan.Changes[0]; got.GetNumber() != 2 || got.GetColourIndex() != 1 ||
		got.GetPhase() == "released" ||
		got.GetAuthorizedVersion() == 99 {
		t.Fatalf("caller controlled server fields = %v", got)
	}
	if got := getGraph(
		t,
		store,
		&v1.DeliveryGetRequest{Contract: graphContractID, Plan: 1},
	); !proto.Equal(
		got.Plan,
		first.Plan,
	) {
		t.Fatalf("historical plan changed = %v", got)
	}
	for _, key := range []*v1.DeliveryGetRequest{{}, {Contract: graphContractID, Design: graphDesignID}, {Contract: graphContractID, Plan: 3}, {Change: graphSecondID, Version: 2}, {Design: graphDesignID, Requirement: "R1"}, {Design: graphDesignID, Plan: -1}} {
		if _, err := store.Delivery(t.Context(), key); err == nil {
			t.Errorf("invalid key %v accepted", key)
		}
	}
}

func TestDeliveryRemovedChangeKeepsItsParentAndNumber(t *testing.T) {
	t.Parallel()
	store := graphStore(t)
	initial := graphProposal()
	decideGraph(t, store, initial)
	replacement := graphProposal()
	replacement.Plan = 1
	change := replacement.Proposed.Changes[1]
	change.Id = "client-1234567/replacement"
	change.Specification = strings.ReplaceAll(change.Specification, graphSecondID, change.Id)
	current := decideGraph(t, store, replacement)
	if got := current.GetPlan().Changes[1]; got.Number != 3 || got.ColourIndex != 2 {
		t.Fatalf("reused prior slot: %v", got)
	}
	if got := getGraph(t, store, &v1.DeliveryGetRequest{Change: graphSecondID}); !proto.Equal(current, got) {
		t.Fatalf("removed change lost its parent: %v", got)
	}
	if got := getGraph(
		t,
		store,
		&v1.DeliveryGetRequest{Change: graphSecondID, Plan: 1},
	); got.Plan.Changes[1].Id != graphSecondID ||
		got.Plan.Changes[1].Number != 2 {
		t.Fatalf("removed change lost its history: %v", got)
	}
	initial.Plan = 2
	if got := decideGraph(t, store, initial); got.Plan.Changes[1].Number != 2 || got.Plan.Changes[1].ColourIndex != 1 {
		t.Fatalf("reproposed change lost its identity: %v", got)
	}
}

func TestDeliveryInvalidPlanLeavesNoGraphOrDecision(t *testing.T) {
	t.Parallel()
	store := graphStore(t)
	for name, breakPlan := range map[string]func(*v1.DeliveryChange, *v1.DeliveryChange){
		"same change twice":      func(first, second *v1.DeliveryChange) { second.Id = first.Id },
		"two owners":             func(first, _ *v1.DeliveryChange) { first.Owns = append(first.Owns, "R7"); first.Contributes = nil },
		"unknown canonical id":   func(_, second *v1.DeliveryChange) { second.Owns = []string{"R1"} },
		"no owner":               func(_, second *v1.DeliveryChange) { second.Contributes = second.Owns; second.Owns = nil },
		"duplicate contribution": func(first, _ *v1.DeliveryChange) { first.Contributes = append(first.Contributes, "R7") },
		"missing projected requirement": func(first, _ *v1.DeliveryChange) {
			first.Specification = strings.ReplaceAll(first.Specification, "R7", "R8")
		},
		"foreign execution":   func(first, _ *v1.DeliveryChange) { first.Repository = "/work/foreign" },
		"phantom predecessor": func(_, second *v1.DeliveryChange) { second.After[0].Change = "unknown" },
		"unexplained wait":    func(_, second *v1.DeliveryChange) { second.After[0].Reason = " " },
		"duplicate edge":      func(_, second *v1.DeliveryChange) { second.After = append(second.After, second.After[0]) },
		"cycle": func(first, second *v1.DeliveryChange) {
			first.After = []*v1.DeliveryDependency{{Change: second.Id, Reason: "cycle"}}
		},
	} {
		request := graphProposal()
		breakPlan(request.Proposed.Changes[0], request.Proposed.Changes[1])
		if _, err := store.DecideDelivery(
			t.Context(),
			request,
			"director",
			"writer",
			time.Unix(102, 0),
			nil,
			emptyDeliveryStage,
		); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if got := getGraph(
		t,
		store,
		&v1.DeliveryGetRequest{Contract: graphContractID},
	); got.Plan != nil || len(got.Decisions) != 0 ||
		got.OwnerVersion != 0 {
		t.Fatalf("partial write = %v", got)
	}
}

func TestDeliveryBeginRequiresReviewedPlanAndRejectsPartialRows(t *testing.T) {
	t.Parallel()
	store := graphStore(t)
	request := &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Version:  1,
		Action:   "begin",
		Reason:   "Approve visible plan",
	}
	if _, err := store.DecideDelivery(
		t.Context(),
		request,
		"owner",
		"",
		time.Unix(103, 0),
		nil,
		emptyDeliveryStage,
	); err == nil {
		t.Fatal("began without a plan")
	}
	first := decideGraph(t, store, graphProposal())
	request.Plan = 1
	for _, actor := range []string{"director", "owner"} {
		if _, err := store.DecideDelivery(
			t.Context(),
			request,
			actor,
			"",
			time.Unix(104, 0),
			executionRows(t, first.Plan.Changes[0]),
			emptyDeliveryStage,
		); err == nil {
			t.Errorf("%s began without both executions", actor)
		}
	}
	if got := getGraph(t, store, &v1.DeliveryGetRequest{Contract: graphContractID}); !proto.Equal(first, got) {
		t.Fatalf("partial approval: %v", got)
	}
	if contract, err := store.Contract(t.Context(), graphContractID); err != nil || contract.State != ContractProposed {
		t.Fatalf("agreement changed: %v, %v", contract, err)
	}
}

func TestDeliveryBoundDesignAndChangeIDsAreNotReusable(t *testing.T) {
	t.Parallel()
	store := graphStore(t)
	ctx := t.Context()
	decideGraph(t, store, graphProposal())
	other := ContractVersion{Title: "Another agreement", Body: graphAgreement, Writer: "writer", At: 120}
	if err := store.ProposeContractInDesign(ctx, graphDesignID, "example-1234567/other", other); err == nil {
		t.Fatal("added a second agreement to a planned design")
	}
	if err := store.ProposeContract(ctx, graphFirstID, other); err == nil {
		t.Fatal("a contract took a proposed change's id")
	}
	if err := store.CreateDesign(
		ctx,
		Design{ID: graphSecondID, Title: "Other", Created: time.Unix(121, 0)},
	); err == nil {
		t.Fatal("a design took a proposed change's id")
	}
	if got := getGraph(
		t,
		store,
		&v1.DeliveryGetRequest{Design: graphDesignID},
	); got.Contract != graphContractID ||
		got.GetPlan().GetRevision() != 1 {
		t.Fatalf("lost binding: %v", got)
	}
}

func beginGraph(t *testing.T, store *Store) *v1.DeliveryRecord {
	t.Helper()
	proposal := decideGraph(t, store, graphProposal())
	begin := &v1.DeliveryDecideRequest{
		Contract: graphContractID, Version: 1, Plan: 1, Action: "begin", Reason: "Start both",
	}
	rows := executionRows(t, proposal.Plan.Changes...)
	active, err := store.DecideDelivery(t.Context(), begin, "owner", "", time.Unix(110, 0), rows, emptyDeliveryStage)
	if err != nil {
		t.Fatal(err)
	}
	return active
}

func startGraphOrchestrator(t *testing.T, store *Store) {
	t.Helper()
	step := StepAdd{
		ID:     "step",
		Agent:  "orchestrator",
		Role:   "orchestrator",
		Epic:   graphFirstID,
		Prompt: "Review the execution",
	}
	if err := store.ApplyEngine(t.Context(), []EngineOp{step}, time.Unix(111, 0)); err != nil {
		t.Fatal(err)
	}
}

func compactGraphRevision() *v1.DeliveryDecideRequest {
	return &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Version:  1,
		Plan:     1,
		Action:   "plan",
		Reason:   "Reuse the shared work and reverse display order",
		Proposed: &v1.DeliveryPlan{Changes: []*v1.DeliveryChange{{Id: graphSecondID}, {Id: graphFirstID}}},
	}
}

func TestDeliveryCompactRevisionKeepsExactPriorChanges(t *testing.T) {
	t.Parallel()
	store := graphStore(t)
	active := beginGraph(t, store)
	request := compactGraphRevision()
	for _, bad := range []*v1.DeliveryChange{{Id: "unknown"}, {Id: graphFirstID, Target: "elsewhere"}, {Id: graphFirstID, Reason: "different scope"}} {
		invalid := proto.CloneOf(request)
		invalid.Proposed.Changes[1] = bad
		if _, err := store.DecideDelivery(
			t.Context(),
			invalid,
			"director",
			"writer",
			time.Unix(112, 0),
			nil,
			emptyDeliveryStage,
		); err == nil {
			t.Fatalf("accepted incomplete change %v", bad)
		}
	}
	updated := decideGraph(t, store, request)
	if updated.Plan.Revision != 2 || len(updated.Plan.Changes) != 2 ||
		!proto.Equal(updated.Plan.Changes[0], active.Plan.Changes[1]) ||
		!proto.Equal(updated.Plan.Changes[1], active.Plan.Changes[0]) {
		t.Fatalf("expanded graph = %v", updated)
	}
	if request.Proposed.Changes[0].Specification != "" {
		t.Fatal("expanded changes in caller-owned memory")
	}
	if got := getGraph(
		t,
		store,
		&v1.DeliveryGetRequest{Contract: graphContractID, Plan: 2},
	); !proto.Equal(
		got,
		updated,
	) {
		t.Fatalf("lost expanded changes on read: %v", got)
	}
	if _, err := store.DecideDelivery(
		t.Context(),
		request,
		"director",
		"writer",
		time.Unix(113, 0),
		nil,
		emptyDeliveryStage,
	); err == nil {
		t.Fatal("resolved compact references against a different revision")
	}
	request.Action, request.Plan = "ask", 2
	pending := decideGraph(t, store, request)
	if got := pending.GetPendingPlan().
		GetChanges(); len(got) != 2 || got[0].Specification != active.Plan.Changes[1].Specification || got[0].GetPhase() != "" ||
		got[0].GetAuthorizedPlan() != 1 {
		t.Fatalf("pending proposal lacks exact scope: %v", pending)
	}
}

func TestDeliveryProjectionUsesStoredShipmentAndOriginalScope(t *testing.T) {
	t.Parallel()
	store := graphStore(t)
	active := beginGraph(t, store)
	request := compactGraphRevision()
	first := proto.CloneOf(active.Plan.Changes[0])
	request.Proposed.Changes[1] = first
	first.Phase = phaseDone
	first.Contributes = nil
	if _, err := store.DecideDelivery(
		t.Context(),
		request,
		"director",
		"writer",
		time.Unix(112, 0),
		nil,
		emptyDeliveryStage,
	); err == nil {
		t.Fatal("caller-supplied shipment narrowed an active execution")
	}
	if err := store.EndEpic(
		t.Context(),
		graphFirstID,
		phaseDone,
		"Shared interface shipped",
		nil,
		time.Unix(113, 0),
	); err != nil {
		t.Fatal(err)
	}
	updated := decideGraph(t, store, request)
	if len(updated.Requirements[0].GetContributors()) != 0 ||
		updated.Plan.Changes[1].GetSpecification() != active.Plan.Changes[0].GetSpecification() {
		t.Fatalf("reassigned work changed the execution record: %v", updated)
	}
	revision := compactGraphRevision()
	revision.Plan = 2
	second := proto.CloneOf(updated.Plan.Changes[0])
	second.Contributes = []string{"R3"}
	revision.Proposed.Changes[0] = second
	if err := store.EndEpic(
		t.Context(),
		graphSecondID,
		phaseDone,
		"Client shipped",
		nil,
		time.Unix(114, 0),
	); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DecideDelivery(
		t.Context(),
		revision,
		"director",
		"writer",
		time.Unix(115, 0),
		nil,
		emptyDeliveryStage,
	); err == nil {
		t.Fatal("assigned a new requirement outside the shipped specification")
	}
}

func TestDeliveryCompactPlanAddsOneNewExecution(t *testing.T) {
	t.Parallel()
	store := graphStore(t)
	active := beginGraph(t, store)
	revision := compactGraphRevision()
	revision.Reason = "Add joint verification alongside the two implementations"
	additional := graphProposal().Proposed.Changes[1]
	additional.Id = "client-1234567/joint-check"
	additional.Specification = strings.ReplaceAll(additional.Specification, graphSecondID, additional.Id)
	additional.Contributes, additional.Owns = additional.Owns, nil
	revision.Proposed.Changes = append(revision.Proposed.Changes, additional)
	rows := executionRows(t, additional)
	rows[0].Steerer = "writer"
	updated, err := store.DecideDelivery(
		t.Context(),
		revision,
		"director",
		"writer",
		time.Unix(114, 0),
		rows,
		emptyDeliveryStage,
	)
	if err != nil {
		t.Fatal(err)
	}
	changes := updated.GetPlan().GetChanges()
	if len(changes) != 3 || !proto.Equal(changes[0], active.Plan.Changes[1]) ||
		!proto.Equal(changes[1], active.Plan.Changes[0]) ||
		changes[2].GetId() != additional.Id ||
		changes[2].GetAuthorizedPlan() != 2 ||
		changes[2].GetPhase() != PhaseHeld {
		t.Fatalf("new member did not retain siblings: %v", updated)
	}
}

func TestDeliveryReasonOnlyThreatAndOwnerAnswerDoNotRewriteHistory(t *testing.T) {
	t.Parallel()
	store := graphStore(t)
	beginGraph(t, store)
	before := decideGraph(t, store, compactGraphRevision())
	for _, action := range []string{"reject", "accept"} {
		ask := &v1.DeliveryDecideRequest{
			Contract: graphContractID,
			Version:  1,
			Plan:     2,
			Action:   "ask",
			Reason:   "Approve waiting for the external interface? Reject to continue with a local implementation.",
		}
		pending := decideGraph(t, store, ask)
		if pending.State != "awaiting_owner" || pending.PendingSeq == 0 || pending.PendingBody != "" ||
			pending.PendingPlan != nil ||
			pending.Decisions[len(pending.Decisions)-1].Reason != ask.Reason ||
			!proto.Equal(before.Plan, pending.Plan) {
			t.Fatalf("reason-only question changed scope: %v", pending)
		}
		answer := &v1.DeliveryDecideRequest{
			Contract:   graphContractID,
			Version:    1,
			Plan:       2,
			Action:     action,
			PendingSeq: pending.PendingSeq,
			Reason:     "Owner answered the threat",
		}
		settled, err := store.DecideDelivery(
			t.Context(),
			answer,
			"owner",
			"",
			time.Unix(117, 0),
			nil,
			emptyDeliveryStage,
		)
		if err != nil {
			t.Fatal(err)
		}
		last := settled.Decisions[len(settled.Decisions)-1]
		if settled.State != "active" || settled.PendingSeq != 0 || last.Actor != "owner" || last.Action != action ||
			settled.OwnerVersion != before.OwnerVersion ||
			settled.AcceptedPlan != before.AcceptedPlan ||
			settled.Body != before.Body ||
			settled.OwnerBody != before.OwnerBody ||
			!proto.Equal(settled.Plan, before.Plan) {
			t.Fatalf("%s changed scope or attributed unreviewed work: %v", action, settled)
		}
	}
}

func TestDeliveryDelegatedAcceptanceAndRejection(t *testing.T) {
	t.Parallel()
	for _, model := range []struct{ actor, session string }{{"director", "writer"}, {"orchestrator", "step"}} {
		store := graphStore(t)
		active := beginGraph(t, store)
		startGraphOrchestrator(t, store)
		decide := func(req *v1.DeliveryDecideRequest) (*v1.DeliveryRecord, error) {
			return store.DecideDelivery(
				t.Context(),
				req,
				model.actor,
				model.session,
				time.Unix(112, 0),
				nil,
				emptyDeliveryStage,
			)
		}
		reject := &v1.DeliveryDecideRequest{
			Contract: graphContractID,
			Action:   "reject",
			Version:  1,
			Plan:     1,
			Reason:   "That proposal would weaken the existing proof",
			Body:     strings.ReplaceAll(graphAgreement, "Joined result", "Partial result"),
		}
		refusal, err := decide(reject)
		if err != nil {
			t.Fatalf("%s reject: %v", model.actor, err)
		}
		if refusal.Body != graphAgreement || refusal.Plan.Revision != 1 || refusal.PendingSeq != 0 ||
			len(refusal.Decisions) != 3 ||
			refusal.Decisions[2].Actor != model.actor ||
			refusal.Decisions[2].Reason != reject.Reason {
			t.Fatalf("delegated rejection = %v", refusal)
		}
		accept := &v1.DeliveryDecideRequest{
			Contract: graphContractID,
			Action:   "accept",
			Version:  1,
			Plan:     1,
			Reason:   "The equivalent wording preserves the promise",
			Body:     strings.ReplaceAll(graphAgreement, "Output agrees", "Both outputs agree"),
		}
		accepted, err := decide(accept)
		if err != nil {
			t.Fatalf("%s accept: %v", model.actor, err)
		}
		if accepted.Body != accept.Body || accepted.Version != 2 || accepted.Plan.Revision != 2 ||
			accepted.OwnerVersion != 1 ||
			accepted.OwnerBody != active.OwnerBody ||
			accepted.AcceptedPlan != 1 ||
			accepted.Decisions[3].Actor != model.actor ||
			strings.Join(accepted.Decisions[3].GetChangedRows(), ",") != "R7" ||
			len(accepted.Decisions[2].GetChangedRows()) != 0 {
			t.Fatalf("delegated acceptance = %v", accepted)
		}
		ask := &v1.DeliveryDecideRequest{
			Contract: graphContractID,
			Action:   "ask",
			Version:  2,
			Plan:     2,
			Reason:   "Result would change",
			Proposed: accepted.Plan,
			Body:     reject.Body,
		}
		pending, err := decide(ask)
		if err != nil {
			t.Fatal(err)
		}
		for _, action := range []string{"accept", "reject"} {
			answer := &v1.DeliveryDecideRequest{
				Contract:   graphContractID,
				Action:     action,
				Version:    2,
				Plan:       2,
				Reason:     "This is the owner's decision",
				PendingSeq: pending.PendingSeq,
			}
			if _, err = decide(answer); err == nil {
				t.Fatalf("%s resolved owner question by %s", model.actor, action)
			}
		}
		if got := getGraph(t, store, &v1.DeliveryGetRequest{Design: graphDesignID}); !proto.Equal(got, pending) {
			t.Fatalf("pending question changed: %v", got)
		}
	}
}

func TestDeliveryEffectiveTextAndOwnerSettlement(t *testing.T) {
	t.Parallel()
	store := graphStore(t)
	ctx := t.Context()
	active := beginGraph(t, store)
	if active.GetOwnerVersion() != 1 || active.GetAcceptedPlan() != 1 || active.GetOwnerBody() != graphAgreement ||
		active.GetState() != "active" {
		t.Fatalf("initial acceptance = %v", active)
	}
	revise := &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Version:  1,
		Plan:     1,
		Action:   "revise",
		Reason:   "Make the measured output explicit",
		Body:     strings.ReplaceAll(graphAgreement, "Output agrees", "The two outputs agree"),
		Proposed: active.Plan,
	}
	startGraphOrchestrator(t, store)
	updated, err := store.DecideDelivery(
		ctx,
		revise,
		"orchestrator",
		"step",
		time.Unix(111, 0),
		nil,
		emptyDeliveryStage,
	)
	if err != nil {
		t.Fatal(err)
	}
	if updated.GetVersion() != 2 || updated.GetPlan().GetRevision() != 2 || updated.GetBody() != revise.Body ||
		updated.GetOwnerBody() != graphAgreement ||
		updated.GetOwnerVersion() != 1 ||
		updated.GetAcceptedPlan() != 1 ||
		updated.GetPlan().Changes[0].GetAuthorizedPlan() != 1 {
		t.Fatalf("effective revision replaced owner history: %v", updated)
	}
	ask := &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Version:  2,
		Plan:     2,
		Action:   "ask",
		Reason:   "The expected result would change",
		Body:     strings.ReplaceAll(revise.Body, "two outputs", "three outputs"),
		Proposed: updated.Plan,
	}
	pending := decideGraph(t, store, ask)
	if pending.GetState() != "awaiting_owner" || pending.GetPendingSeq() == 0 || pending.GetBody() != revise.Body ||
		pending.GetPendingBody() != ask.Body ||
		pending.GetPlan().GetRevision() != 2 ||
		pending.GetPendingPlan().GetRevision() != 3 {
		t.Fatalf("pending decision = %v", pending)
	}
	answer := &v1.DeliveryDecideRequest{
		Contract:   graphContractID,
		Version:    2,
		Plan:       2,
		PendingSeq: pending.GetPendingSeq(),
		Action:     "reject",
		Reason:     "Stay at two",
	}
	unchanged, err := store.DecideDelivery(ctx, answer, "owner", "", time.Unix(113, 0), nil, emptyDeliveryStage)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.PendingSeq != 0 || unchanged.Body != revise.Body || unchanged.OwnerBody != graphAgreement ||
		unchanged.Plan.Revision != 2 ||
		unchanged.State != "active" {
		t.Fatalf("rejection changed agreement = %v", unchanged)
	}
	second := decideGraph(t, store, ask)
	answer.Action, answer.Reason = "accept", "Include all three outputs"
	if _, err = store.DecideDelivery(ctx, answer, "owner", "", time.Unix(114, 0), nil, emptyDeliveryStage); err == nil {
		t.Fatal("stale answer accepted the next question")
	}
	answer.PendingSeq = second.PendingSeq
	answer.Body = graphAgreement
	if _, err = store.DecideDelivery(ctx, answer, "owner", "", time.Unix(115, 0), nil, emptyDeliveryStage); err == nil {
		t.Fatal("answer replaced the pending text")
	}
	answer.Body = ""
	settled, err := store.DecideDelivery(ctx, answer, "owner", "", time.Unix(116, 0), nil, emptyDeliveryStage)
	if err != nil {
		t.Fatal(err)
	}
	if settled.GetPendingSeq() != 0 || settled.GetOwnerVersion() != 3 || settled.GetAcceptedPlan() != 3 ||
		settled.GetBody() != ask.Body ||
		settled.GetOwnerBody() != ask.Body ||
		len(settled.Decisions) != 7 {
		t.Fatalf("settlement = %v", settled)
	}
	for i, want := range []string{"", "", "R7", "", "", "", "R7"} {
		decision := settled.Decisions[i]
		if got := strings.Join(decision.GetChangedRows(), ","); got != want || decision.GetSnapshot() != "" {
			t.Fatalf("attribution on decision %d = %v; want changed rows %q only", i, decision, want)
		}
	}
	initial := getGraph(t, store, &v1.DeliveryGetRequest{Contract: graphContractID, Plan: 1})
	if initial.Body != graphAgreement || initial.OwnerBody != graphAgreement || initial.Version != 1 ||
		initial.OwnerVersion != 1 ||
		initial.Plan.Revision != 1 {
		t.Fatalf("initial agreement history = %v", initial)
	}
}

func TestDeliveryPlanOnlySettlementDoesNotRatifyAutonomousText(t *testing.T) {
	t.Parallel()
	store := graphStore(t)
	ctx := t.Context()
	active := beginGraph(t, store)
	revised := decideGraph(
		t,
		store,
		&v1.DeliveryDecideRequest{
			Contract: graphContractID,
			Version:  1,
			Plan:     1,
			Action:   "revise",
			Reason:   "Clarify vocabulary",
			Body:     strings.ReplaceAll(graphAgreement, "Joined result", "Composite result"),
			Proposed: active.Plan,
		},
	)
	pending := decideGraph(
		t,
		store,
		&v1.DeliveryDecideRequest{
			Contract: graphContractID,
			Version:  2,
			Plan:     2,
			Action:   "ask",
			Reason:   "Authorize the execution order",
			Proposed: revised.Plan,
		},
	)
	answer := &v1.DeliveryDecideRequest{
		Contract:   graphContractID,
		Version:    2,
		Plan:       2,
		PendingSeq: pending.GetPendingSeq(),
		Action:     "accept",
		Reason:     "Use that order",
	}
	settled, err := store.DecideDelivery(ctx, answer, "owner", "", time.Unix(113, 0), nil, emptyDeliveryStage)
	if err != nil {
		t.Fatal(err)
	}
	if settled.AcceptedPlan != 3 || settled.OwnerVersion != 1 || settled.OwnerBody != graphAgreement ||
		settled.Version != 2 ||
		len(settled.Decisions[len(settled.Decisions)-1].GetChangedRows()) != 0 ||
		settled.Body != revised.Body {
		t.Fatalf("plan settlement attributed autonomous text to the owner: %v", settled)
	}
	// The two baselines can be from different points in history. The graph
	// must retain the actual version it was proposed against.
	agreement := getGraph(t, store, &v1.DeliveryGetRequest{Contract: graphContractID, Version: settled.OwnerVersion})
	accepted := getGraph(t, store, &v1.DeliveryGetRequest{Contract: graphContractID, Plan: settled.AcceptedPlan})
	if agreement.Body != settled.OwnerBody || accepted.Plan.Version != 2 || !proto.Equal(accepted.Plan, settled.Plan) {
		t.Fatalf("owner baselines not retrievable separately: %v and %v", agreement, accepted)
	}
	pending = decideGraph(
		t,
		store,
		&v1.DeliveryDecideRequest{
			Contract: graphContractID,
			Version:  2,
			Plan:     3,
			Action:   "ask",
			Reason:   "Change the promise?",
			Body:     graphAgreement,
		},
	)
	if pending.PendingPlan.GetVersion() != 3 || pending.PendingBody != graphAgreement {
		t.Fatalf("body-only proposal = %v", pending)
	}
	answer.Action, answer.Plan, answer.PendingSeq, answer.Reason = "reject", 3, pending.PendingSeq, "Continue the agreed work"
	rejected, err := store.DecideDelivery(ctx, answer, "owner", "", time.Unix(114, 0), nil, emptyDeliveryStage)
	if err != nil {
		t.Fatal(err)
	}
	if rejected.OwnerBody != settled.OwnerBody || rejected.OwnerVersion != settled.OwnerVersion ||
		rejected.AcceptedPlan != settled.AcceptedPlan ||
		rejected.Body != settled.Body ||
		!proto.Equal(rejected.Plan, settled.Plan) {
		t.Fatalf("rejection rewrote owner baselines: %v", rejected)
	}
}

func TestDeliveryHistoricalDesignResolvesEachActualAgreement(t *testing.T) {
	t.Parallel()
	store, provider := storeAtVersion(t, 231)
	ctx := t.Context()
	design := Design{ID: graphDesignID, Title: "Shared result", Conversation: "writer", Created: time.Unix(100, 0)}
	historicalDesign(t, store, design)
	for i, id := range []string{graphFirstID, graphSecondID} {
		version := ContractVersion{
			Title:  id,
			Body:   strings.ReplaceAll(graphAgreement, graphContractID, id),
			Writer: "writer",
			At:     101,
		}
		historicalProposal(t, store, "", id, version)
		if _, err := store.db.ExecContext(
			ctx,
			`INSERT INTO design_contracts(contract, design, position, added) VALUES (?, ?, ?, ?)`,
			id,
			graphDesignID,
			i+1,
			version.At,
		); err != nil {
			t.Fatal(err)
		}
	}
	historicalAcceptance(t, store, graphFirstID,
		ContractChange{Words: "Approved as shown", At: 102, Maker: StageMaker{Kind: StageMakerOwnerServe}})
	if _, err := provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	store = migratedAgreementStore(t, store, "delivery_designs")
	if _, err := store.Delivery(
		ctx,
		&v1.DeliveryGetRequest{Design: graphDesignID},
	); err == nil || !strings.Contains(err.Error(), graphFirstID) ||
		!strings.Contains(err.Error(), graphSecondID) {
		t.Fatalf("ambiguous history must identify both contracts: %v", err)
	}
	first := getGraph(t, store, &v1.DeliveryGetRequest{Contract: graphFirstID})
	second := getGraph(t, store, &v1.DeliveryGetRequest{Contract: graphSecondID})
	if first.Design != graphDesignID || first.OwnerVersion != 1 || first.OwnerBody != first.Body || first.Plan != nil ||
		first.AcceptedPlan != 0 ||
		second.Design != graphDesignID ||
		second.OwnerVersion != 0 ||
		second.OwnerBody != "" {
		t.Fatalf("joined unrelated agreement histories: %v, %v", first, second)
	}
}

// createHistoricalChange seeds all sections of a pre-delivery change. Its reviewers
// use the columns that existed before migration 237 added the harness.
func createHistoricalChange(t *testing.T, s *Store, row ChangeRow) {
	t.Helper()
	reviewers := row.Reviewers
	row.Reviewers = nil
	if err := insertEpic(t.Context(), sqlcgen.New(sqliteMigrationFixture{s.db.DB}), row, nil); err != nil {
		t.Fatal(err)
	}
	list := func(items []string) string {
		t.Helper()
		text, err := encodeStrings(items)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	for i, r := range reviewers {
		_, err := s.db.DB.ExecContext(t.Context(), `INSERT INTO epic_reviewers
			(epic, position, name, enabled, stage, must, must_not, prompt, agent, model, tools, effort,
			 limit_seconds, verify, gate_output) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			row.ID, i+1, r.Name, boolInt(r.Enabled), list(r.Stage), list(r.Must), list(r.MustNot),
			r.Prompt, r.Agent, r.Model, list(r.Tools), r.Effort, r.Limit, boolInt(r.Verify), boolInt(r.GateOutput))
		if err != nil {
			t.Fatalf("seed historical reviewer %s: %v", r.Name, err)
		}
	}
}

func TestDeliveryMigrationKeepsHistoryWithoutInventingAssent(t *testing.T) {
	t.Parallel()
	store, provider := storeAtVersion(t, 231)
	ctx := t.Context()
	historicalProposal(t, store, "", graphContractID,
		ContractVersion{Title: "Historical agreement", Body: graphAgreement, Writer: "writer", At: 100})
	historicalAcceptance(t, store, graphContractID, ContractChange{Session: "writer", Words: "delegated", At: 105})
	createHistoricalChange(t, store, fullEpic(graphContractID))
	if _, err := provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	store = migratedAgreementStore(t, store, "delivery_designs", "epics")
	got := getGraph(t, store, &v1.DeliveryGetRequest{Change: graphContractID})
	if got.Contract != graphContractID || got.Design != graphContractID || got.Version != 1 ||
		got.Body != graphAgreement ||
		got.OwnerVersion != 0 ||
		got.AcceptedPlan != 0 ||
		got.Plan != nil ||
		len(got.Decisions) != 0 {
		t.Fatalf("history changed: %v", got)
	}
}

func TestDeliveryClaimReadsOnlyThePinnedAgreement(t *testing.T) {
	t.Parallel()
	st := graphStore(t)
	first := decideGraph(t, st, graphProposal())
	// The contributor's execution text says only "Server half".
	claim, err := st.DeliveryClaim(t.Context(), first.Contract, first.Version, "R7")
	if err != nil || claim != "Joined result" {
		t.Fatalf("combined claim = %q, %v", claim, err)
	}
	if _, err := st.DeliveryClaim(t.Context(), first.Contract, first.Version+1, "R7"); err == nil {
		t.Fatal("missing version used the current claim")
	}
	if _, err := st.DeliveryClaim(t.Context(), first.Contract, first.Version, "R1"); err == nil {
		t.Fatal("unknown requirement selected a claim")
	}
}
