package store

import (
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

func setExecutionProof(t *testing.T, change *v1.DeliveryChange, text string, item evidence.Item) {
	t.Helper()
	spec, err := DeliverySpecification(change)
	if err != nil {
		t.Fatal(err)
	}
	requirement := spec.Requirements[0]
	requirement.Text = text
	requirement.Item = &enginev1.EvidenceItem{
		Kind: string(
			item.Kind,
		),
		Capture:      item.Capture,
		Limit:        item.Limit,
		Judge:        item.Judge,
		Conclusion:   item.Conclusion,
		Tests:        item.Tests,
		AfterRelease: item.AfterRelease,
	}
	body, err := protojson.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	change.Specification = string(body)
}

func revisionWorld(t *testing.T) (*Store, *v1.DeliveryDecideRequest) {
	t.Helper()
	s := graphStore(t)
	request := graphProposal()
	setExecutionProof(t, request.Proposed.Changes[0], "Shared interface", oldAmendItem())
	plan := decideGraph(t, s, request).GetPlan()
	rows := executionRows(t, plan.Changes...)
	rows[0].Requirements[0].Text = "Shared interface"
	rows[0].Requirements[0].Item = oldAmendItem()
	begin := &v1.DeliveryDecideRequest{
		Contract: graphContractID, Version: 1, Plan: 1, Action: "begin", Reason: "Deliver the interface and client",
	}
	if _, err := s.DecideDelivery(
		t.Context(),
		begin,
		"owner",
		"",
		epicCreated(),
		rows,
		emptyDeliveryStage,
	); err != nil {
		t.Fatal(err)
	}
	request.Plan, request.Action, request.Reason = 1, "revise", "Move the proof with the shared package"
	request.Body = strings.ReplaceAll(graphAgreement, "Shared interface", "Published interface")
	setExecutionProof(t, request.Proposed.Changes[0], "Published interface", captureAmendItem())
	return s, request
}

func TestDeliveryRevisionAmendsRetainedProofAndClaimAtomically(t *testing.T) {
	t.Parallel()
	s, request := revisionWorld(t)
	original := getGraph(t, s, &v1.DeliveryGetRequest{Contract: graphContractID})
	updated := decideGraph(t, s, request)
	if updated.Version != 2 || updated.Plan.Revision != 2 || updated.OwnerBody != graphAgreement ||
		updated.Body != request.Body {
		t.Fatalf("agreement after revision: %v", updated)
	}
	head := executionHead(t, s, graphFirstID, phaseAccepted)
	if head.Requirements[0].Text != "Published interface" ||
		!evidence.Current(head.Requirements[0].Item, captureAmendItem()) ||
		len(head.Amendments) != 1 {
		t.Fatalf("retained requirements: %+v; amendments: %+v", head.Requirements, head.Amendments)
	}
	amendment := head.Amendments[0]
	if amendment.State != AmendmentApplied || !evidence.Current(amendment.Prior, oldAmendItem()) ||
		!strings.Contains(amendment.Reason, request.Reason) {
		t.Fatalf("amendment missing history: %+v", amendment)
	}
	if state, _ := triggerRow(t, s, graphFirstID, "amend-1"); state != triggerPending {
		t.Fatalf("new evidence did not wake planning: %s", state)
	}
	prior := getGraph(t, s, &v1.DeliveryGetRequest{Contract: graphContractID, Plan: 1})
	if !proto.Equal(prior.Plan, original.Plan) || prior.Body != original.Body {
		t.Fatalf("revised original execution: %v", prior)
	}
}

func TestDeliveryRevisionRefusesUnsettledRedAndPreservesAgreement(t *testing.T) {
	t.Parallel()
	s, request := revisionWorld(t)
	setExecutionProof(t, request.Proposed.Changes[0], "Published interface", newAmendItem())
	initial := getGraph(t, s, &v1.DeliveryGetRequest{Contract: graphContractID})
	_, err := s.DecideDelivery(t.Context(), request, "director", "writer", amendAt(), nil, emptyDeliveryStage)
	if err == nil || !strings.Contains(err.Error(), "new id") || !strings.Contains(err.Error(), "red") {
		t.Fatalf("claim requiring fresh red did not direct a replacement: %v", err)
	}
	if got := getGraph(t, s, &v1.DeliveryGetRequest{Contract: graphContractID}); !proto.Equal(initial, got) {
		t.Fatalf("failed revision changed agreement: %v", got)
	}
	head := executionHead(t, s, graphFirstID, phaseAccepted)
	if len(head.Amendments) != 0 || head.Requirements[0].Text != "Shared interface" {
		t.Fatalf("failed revision changed execution: %+v", head)
	}
}

func TestDeliveryDirectAmendmentsCannotDriftFromPlan(t *testing.T) {
	t.Parallel()
	s, _ := revisionWorld(t)
	ctx := t.Context()
	for _, item := range []evidence.Item{captureAmendItem(), newAmendItem()} {
		_, err := s.AmendEvidence(
			ctx,
			graphFirstID,
			Amendment{Requirement: "R3", Item: item, Reason: "move proof"},
			Maker{By: MakerOwner},
			amendAt(),
		)
		var refused RefusalError
		if !errors.As(err, &refused) || !strings.Contains(err.Error(), "plan_decide") ||
			!strings.Contains(err.Error(), graphContractID) {
			t.Fatalf("direct amendment not routed to agreement: %v", err)
		}
	}
	input := amendAction(captureAmendItem())
	input.Requirement = "R3"
	action := storeActions(t, s, graphFirstID, input)[0]
	if _, err := s.CarryOutAction(ctx, action, amendAt()); err != nil {
		t.Fatal(err)
	}
	if state, why := actionState(t, s, action); state != "refused" || !strings.Contains(why, "plan_decide") {
		t.Fatalf("planner amendment: %s %q", state, why)
	}
	if got := executionHead(
		t,
		s,
		graphFirstID,
		phaseAccepted,
	); len(got.Amendments) != 0 ||
		!evidence.Current(got.Requirements[0].Item, oldAmendItem()) {
		t.Fatalf("execution drift: %+v", got.Amendments)
	}
	if err := s.RecaptureEvidence(ctx, graphFirstID, []string{"R3"}, amendAt()); err != nil {
		t.Fatalf("recapturing unchanged evidence: %v", err)
	}
}

func TestDeliveryRevisionDropsShippedRequirementWithoutRewritingRelease(t *testing.T) {
	t.Parallel()
	s, request := revisionWorld(t)
	if err := s.EndEpic(t.Context(), graphFirstID, phaseDone, "Interface delivered", nil, amendAt()); err != nil {
		t.Fatal(err)
	}
	shipped := executionHead(t, s, graphFirstID, phaseDone)
	original := getGraph(t, s, &v1.DeliveryGetRequest{Contract: graphContractID})
	request.Proposed = proto.CloneOf(original.Plan)
	request.Proposed.Changes[0].Owns = nil
	request.Body = `{"id":"example-1234567/agreement","title":"Joined result","repository":"/work/example","requirements":[{"id":"R7","text":"Joined result","item":{"conclusion":"Output agrees"}}]}`
	request.Reason = "Only the end-to-end result remains a separate requirement"
	updated := decideGraph(t, s, request)
	first := updated.Plan.Changes[0]
	if len(updated.Requirements) != 1 || first.AuthorizedVersion != 1 || first.AuthorizedPlan != 1 ||
		first.Phase != phaseDone ||
		first.Specification != original.Plan.Changes[0].Specification {
		t.Fatalf("shipped work lost its authorization: %v", updated)
	}
	if got := executionHead(
		t,
		s,
		graphFirstID,
		phaseDone,
	); got.Revision != shipped.Revision ||
		!got.Landing.Equal(shipped.Landing) {
		t.Fatalf("revised shipped execution: %+v", got)
	}
}
