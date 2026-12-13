package enginehost

import (
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestDeliveryStepAmendmentPointsToAgreementInsteadOfPlannerAction(t *testing.T) {
	fixture := newDeliveryFixture(t, false)
	ctx := t.Context()
	if _, err := fixture.owner.Decide(ctx, connect.NewRequest(fixture.plan(t))); err != nil {
		t.Fatal(err)
	}
	fixture.prepare(t)
	id := fixture.proposal.Proposed.Changes[0].Id
	steps := amendSteps{rows: map[string]store.StepRow{"implementation": {ID: "implementation", Epic: id, Task: "T1"}}}
	service := &epicService{epics: fixture.store, delivery: fixture.store, steps: steps}
	request := connect.NewRequest(
		&v1.AmendEvidenceRequest{Id: id, Requirement: "R1", Item: amendTestItem(), Reason: "Move the check"},
	)
	request.Header().Set(protocol.HeaderSession, "implementation")
	_, err := service.AmendEvidence(ctx, request)
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "plan_decide revise") ||
		!strings.Contains(err.Error(), epicServiceID) || strings.Contains(err.Error(), "amend_evidence") {
		t.Fatalf("planned step amendment: %v", err)
	}
	if row, readErr := fixture.store.Epic(ctx, id); readErr != nil || len(row.Amendments) != 0 {
		t.Fatalf("refused step changed requirements: %v, %v", row.Amendments, readErr)
	}
}
