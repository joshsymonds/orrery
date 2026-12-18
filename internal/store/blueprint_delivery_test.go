package store

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

func TestBlueprintPinFollowsRequirementAcrossRecut(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := graphStore(t)
	proposal := graphProposal()
	first := decideGraph(t, s, proposal)
	pin := &v1.BlueprintPin{Number: 12, Sheet: "result", Region: "client", Words: "Both match", Requirement: "R7"}
	if err := s.PutPins(ctx, graphDesignID, []*v1.BlueprintPin{pin}); err != nil {
		t.Fatal(err)
	}
	if pin.GetEpic() != "" || pin.GetContract() != "" {
		t.Fatalf("write changed caller's pin: %v", pin)
	}
	want := proto.CloneOf(pin)
	want.Contract, want.ContractVersion, want.PlanRevision = graphContractID, 1, 1
	want.Epic, want.CurrentChange = graphSecondID, graphSecondID
	assertDeliveryPin(t, s, want)

	const replacement = "client-1234567/replacement"
	proposal.Plan, proposal.Reason = 1, "Replace the client while keeping the interface"
	client := proposal.Proposed.Changes[1]
	client.Id = replacement
	client.Specification = strings.ReplaceAll(client.Specification, graphSecondID, replacement)
	second := decideGraph(t, s, proposal)
	want.CurrentChange = replacement
	assertDeliveryPin(t, s, want)

	// Saving a later drawing must not rebase its pin onto today's Plan, even
	// when the caller sends the original input without the read-only fields.
	pin.MovedAtRevision = 3
	if err := s.PutPins(ctx, graphDesignID, []*v1.BlueprintPin{pin}); err != nil {
		t.Fatal(err)
	}
	want.MovedAtRevision = 3
	assertDeliveryPin(t, s, want)
	origin := getGraph(
		t,
		s,
		&v1.DeliveryGetRequest{Contract: want.Contract, Version: want.ContractVersion, Plan: want.PlanRevision},
	)
	if !proto.Equal(origin.Plan, first.Plan) || origin.Plan.Changes[1].GetNumber() != 2 ||
		origin.Plan.Changes[1].GetColourIndex() != 1 || second.Plan.Changes[1].GetNumber() == 2 {
		t.Fatalf("lost original plan or reused its frozen identity: %v -> %v", origin.Plan, second.Plan)
	}
}

func assertDeliveryPin(t *testing.T, s *Store, want *v1.BlueprintPin) {
	t.Helper()
	got, err := s.Pins(t.Context(), graphDesignID)
	if err != nil || len(got) != 1 || !proto.Equal(got[0], want) {
		t.Fatalf("Pins = %v, %v; want %v", got, err, want)
	}
	record, err := s.BlueprintRecord(t.Context(), graphDesignID)
	if err != nil || len(record.GetPins()) != 1 || !proto.Equal(record.GetPins()[0], want) {
		t.Fatalf("BlueprintRecord = %v, %v; want pin %v", record, err, want)
	}
}

func TestBlueprintPinKeepsContributorAndNeverUsesStalePlan(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := graphStore(t)
	decideGraph(t, s, graphProposal())
	pin := &v1.BlueprintPin{Number: 4, Requirement: "R7", Epic: graphFirstID}
	if err := s.PutPins(ctx, graphDesignID, []*v1.BlueprintPin{pin}); err != nil {
		t.Fatal(err)
	}
	want := &v1.BlueprintPin{Number: 4, Requirement: "R7", Epic: graphFirstID, Contract: graphContractID,
		ContractVersion: 1, PlanRevision: 1, CurrentChange: graphSecondID}
	assertDeliveryPin(t, s, want)
	revision := ContractVersion{Version: 2, Repository: "/work/example", Title: "Revised", Writer: "writer", At: 103,
		Body: strings.ReplaceAll(graphAgreement, "R7", "R8")}
	if err := s.ReviseContract(ctx, graphContractID, revision); err != nil {
		t.Fatal(err)
	}
	want.CurrentChange = ""
	assertDeliveryPin(t, s, want)
}

func TestBlueprintPinBeforePlanAndInvalidAssociations(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := graphStore(t)
	pin := &v1.BlueprintPin{Number: 5, Requirement: "R3", Contract: graphContractID, CurrentChange: "forged"}
	if err := s.PutPins(ctx, graphDesignID, []*v1.BlueprintPin{pin}); err != nil {
		t.Fatal(err)
	}
	want := &v1.BlueprintPin{Number: 5, Requirement: "R3", Contract: graphContractID, ContractVersion: 1}
	assertDeliveryPin(t, s, want)
	decideGraph(t, s, graphProposal())
	want.CurrentChange = graphFirstID
	assertDeliveryPin(t, s, want)
	for _, invalid := range []*v1.BlueprintPin{
		{Number: 1, Requirement: "R1"},
		{Number: 2, Requirement: "R3", Contract: "other"},
		{Number: 3, Requirement: "R3", Epic: graphSecondID},
		{Number: 4, Requirement: "R3", ContractVersion: 9},
		{Number: 5, Requirement: "R7"},
		{Number: 6, Requirement: "R3", PlanRevision: 9},
	} {
		if err := s.PutPins(ctx, graphDesignID, []*v1.BlueprintPin{invalid}); err == nil {
			t.Errorf("accepted invalid pin %v", invalid)
		}
		assertDeliveryPin(t, s, want)
	}
}

func TestBlueprintPinDrawnBeforeAgreementBindsOnlyToMatchingWork(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openBlueprintStore(t)
	pins := []*v1.BlueprintPin{
		{Number: 1, Requirement: "R3"},
		{Number: 2, Requirement: "R7", Epic: graphFirstID},
		{Number: 3, Requirement: "R7", Epic: "unrelated"},
		{Number: 4, Requirement: "R4"},
	}
	if err := s.PutPins(ctx, graphDesignID, pins); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateDesign(
		ctx,
		Design{ID: graphDesignID, Title: "Result", Conversation: "writer", Created: epicCreated()},
	); err != nil {
		t.Fatal(err)
	}
	proposal := ContractVersion{
		Title:      "Joined result",
		Repository: "/work/example",
		Body:       graphAgreement,
		Writer:     "writer",
		At:         101,
	}
	if err := s.ProposeContractInDesign(ctx, graphDesignID, graphContractID, proposal); err != nil {
		t.Fatal(err)
	}
	decideGraph(t, s, graphProposal())
	got, err := s.Pins(ctx, graphDesignID)
	if err != nil || len(got) != len(pins) {
		t.Fatalf("read pins: %v, %v", got, err)
	}
	for i, owner := range []string{graphFirstID, graphSecondID, "", ""} {
		want := proto.CloneOf(pins[i])
		if owner != "" {
			want.Contract, want.ContractVersion, want.CurrentChange = graphContractID, 1, owner
		}
		if !proto.Equal(got[i], want) {
			t.Errorf("pin %d = %v, want %v", i, got[i], want)
		}
	}
}

func TestBlueprintPinMigrationPreservesHistoricalAssociation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, provider := storeAtVersion(t, 234)
	historicalProposal(t, s, "", graphContractID, ContractVersion{Body: graphAgreement, Writer: "writer", At: 1})
	if _, err := s.db.ExecContext(ctx, `INSERT INTO blueprint_pins
		(design,number,sheet,region,words,requirement,epic,moved_at_revision) VALUES
		(?,8,'screen','heading','Joined','R7',?,2), (?,9,'screen','heading','Other','R7','unrelated',0)`,
		graphContractID, graphContractID, graphContractID); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatal(err)
	}
	s = migratedAgreementStore(t, s, "blueprint_pins")
	pins, err := s.Pins(ctx, graphContractID)
	if err != nil || len(pins) != 2 {
		t.Fatalf("read migrated pins: %v, %v", pins, err)
	}
	want := &v1.BlueprintPin{Number: 8, Sheet: "screen", Region: "heading", Words: "Joined", Requirement: "R7",
		Epic: graphContractID, MovedAtRevision: 2, Contract: graphContractID, ContractVersion: 1}
	if !proto.Equal(pins[0], want) || pins[1].GetEpic() != "unrelated" || pins[1].GetContract() != "" ||
		pins[1].GetCurrentChange() != "" {
		t.Fatalf("lost history or guessed a match by requirement alone: %v", pins)
	}
}
