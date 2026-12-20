package store

import (
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

func TestBlueprintContextFollowsActivePlanAndCombinedWake(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := graphStore(t)
	const drawings = `"blueprints":[{"id":"search","revision":4,"title":"Search",
		"references":[{"path":"search.txt","commit":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}],
		"clarifications":["Preserve empty state"],
		"scenarios":[{"id":"query","stimulus":"type","expected":"show matches","requirements":["R7"]},
			{"id":"api","stimulus":"fetch","expected":"return rows","requirements":["R3"]},
			{"id":"future","open":"ranking"}]}],`
	body := strings.Replace(graphAgreement, "{", "{"+drawings, 1)
	if err := s.ReviseContract(ctx, graphContractID, ContractVersion{
		Version: 2, Title: "Joined result", Repository: "/work/example", Body: body, Writer: "writer", At: 102,
	}); err != nil {
		t.Fatal(err)
	}
	request := graphProposal()
	request.Version = 2
	proposal := decideGraph(t, s, request)
	if got, err := s.ChangeBlueprints(ctx, graphFirstID); err != nil || len(got.Blueprints) != 0 {
		t.Fatalf("proposal presented as accepted: %+v, %v", got, err)
	}
	begin := &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Version:  2,
		Plan:     1,
		Action:   "begin",
		Reason:   "As drawn",
	}
	if _, err := s.DecideDelivery(ctx, begin, "owner", "", time.Unix(110, 0),
		executionRows(t, proposal.Plan.Changes...), emptyDeliveryStage); err != nil {
		t.Fatal(err)
	}
	replan := compactGraphRevision()
	replan.Version = 2
	replan.Action = "revise"
	replan.Body = strings.Replace(body, "Two repositories", "The two connected repositories", 1)
	decideGraph(t, s, replan)
	for change, ids := range map[string][]string{graphFirstID: {"R3", "R7"}, graphSecondID: {"R7"}} {
		got, err := s.ChangeBlueprints(ctx, change)
		if err != nil || got.Contract != graphContractID || got.Version != 3 || got.Plan != 2 ||
			got.Original != 2 || !slices.Equal(got.Requirements, ids) || len(got.Blueprints) != 1 ||
			got.Blueprints[0].GetRevision() != 4 || got.Blueprints[0].GetScenarios()[0].GetExpected() != "show matches" {
			t.Fatalf("context for %s = %+v, %v", change, got, err)
		}
	}
	for _, change := range []string{graphFirstID, graphSecondID} {
		if err := s.EndEpic(ctx, change, phaseDone, "Shipped", nil, time.Unix(113, 0)); err != nil {
			t.Fatal(err)
		}
	}
	events, err := s.DesignEvents(ctx)
	if err != nil || len(events) != 1 {
		t.Fatalf("combined wake = %+v, %v", events, err)
	}
	got, err := s.FulfillmentBlueprints(ctx, graphContractID, events[0].ID)
	if err != nil || got.Original != 2 || got.Version != 3 || got.Plan != 2 ||
		len(got.Requirements) != 0 || len(got.Blueprints) != 1 {
		t.Fatalf("combined context = %+v, %v", got, err)
	}
	if stale, err := s.FulfillmentBlueprints(
		ctx,
		graphContractID,
		"delivery:old:1",
	); err != nil ||
		len(stale.Blueprints) != 0 {
		t.Fatalf("unrelated wake = %+v, %v", stale, err)
	}
}

func TestBlueprintContextAbsentForPlainChanges(t *testing.T) {
	t.Parallel()
	s := graphStore(t)
	beginGraph(t, s)
	for _, change := range []string{graphFirstID, "standalone"} {
		if got, err := s.ChangeBlueprints(t.Context(), change); err != nil || len(got.Blueprints) != 0 {
			t.Fatalf("%s = %+v, %v", change, got, err)
		}
	}
}
