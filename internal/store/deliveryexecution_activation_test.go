package store

import (
	"errors"
	"strings"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

func TestDeliveryHoldsMigrationLeavesHistoricalHoldsAlone(t *testing.T) {
	t.Parallel()
	s, provider := storeAtVersion(t, 233)
	row := fullEpic("repo/held")
	row.Phase = PhaseHeld
	createHistoricalChange(t, s, row)
	if _, err := provider.UpTo(t.Context(), 234); err != nil {
		t.Fatal(err)
	}
	held, err := s.HeldEpics(t.Context())
	if err != nil || len(held) != 1 || held[0].ID != row.ID || held[0].Plan != 0 {
		t.Fatalf("historical holds: %+v, %v", held, err)
	}
}

func TestDeliveryExecutionRetainedSpecIsImmutableAcrossReplans(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := graphStore(t)
	plan := decideGraph(t, s, graphProposal()).GetPlan()
	begin := &v1.DeliveryDecideRequest{
		Contract: graphContractID, Version: 1, Plan: plan.Revision, Action: "begin", Reason: "Build both as shown.",
	}
	if _, err := s.DecideDelivery(
		ctx,
		begin,
		"owner",
		"",
		epicCreated(),
		executionRows(t, plan.Changes...),
		emptyDeliveryStage,
	); err != nil {
		t.Fatal(err)
	}
	recut := graphProposal()
	recut.Plan = 1
	recut.Proposed.Changes[1].After = nil
	recut.Proposed.Changes[0].Specification = "\n" + recut.Proposed.Changes[0].Specification
	accepted := decideGraph(t, s, recut)
	if accepted.GetPlan().GetRevision() != 2 || accepted.GetPlan().Changes[0].GetAuthorizedPlan() != 1 {
		t.Fatalf("lost the original authorization: %v", accepted)
	}
	recut.Plan = 2
	recut.Proposed.Changes[0].Workflow = "replacement-workflow"
	if _, err := s.DecideDelivery(
		ctx,
		recut,
		"director",
		"writer",
		epicCreated(),
		nil,
		emptyDeliveryStage,
	); err == nil {
		t.Fatal("retained change accepted a different workflow")
	}
	recut.Proposed.Changes[0].Workflow = plan.Changes[0].Workflow
	spec := recut.Proposed.Changes[0].Specification
	recut.Proposed.Changes[0].Specification = strings.ReplaceAll(spec, "Shared interface", "Different proof")
	if _, err := s.DecideDelivery(
		ctx,
		recut,
		"director",
		"writer",
		epicCreated(),
		nil,
		emptyDeliveryStage,
	); err == nil {
		t.Fatal("retained change accepted a different specification")
	}
	if got := getGraph(t, s, &v1.DeliveryGetRequest{Contract: graphContractID}); got.GetPlan().GetRevision() != 2 {
		t.Fatalf("failed recut advanced the plan: %v", got)
	}
}

func TestDeliveryExecutionThroughAgreementCannotBeBypassed(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := graphStore(t)
	plan := decideGraph(t, s, graphProposal()).GetPlan()
	begin := &v1.DeliveryDecideRequest{
		Contract: graphContractID, Version: 1, Plan: plan.Revision, Action: "begin", Reason: "Build both as shown.",
	}
	if _, err := s.DecideDelivery(
		ctx,
		begin,
		"owner",
		"",
		time.Unix(110, 0),
		executionRows(t, plan.Changes...),
		emptyDeliveryStage,
	); err != nil {
		t.Fatal(err)
	}
	executionHead(t, s, graphFirstID, phaseAccepted)
	executionHead(t, s, graphSecondID, PhaseHeld)
	if _, err := s.ClaimTurn(ctx, graphSecondID, epicCreated()); !errors.Is(err, ErrNotClaimable) {
		t.Fatalf("planner claimed the held change: %v, want ErrNotClaimable", err)
	}
	if err := s.CreateContractEpic(ctx, fullEpic(graphContractID), 1); !errors.Is(err, ErrContractState) {
		t.Fatalf("CreateContractEpic bypass: %v, want ErrContractState", err)
	}
	if _, err := s.Epic(ctx, graphContractID); !errors.Is(err, ErrNoEpic) {
		t.Fatalf("agreement executed as its own change: %v", err)
	}
}
