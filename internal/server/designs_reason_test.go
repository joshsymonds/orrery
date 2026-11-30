package server_test

import (
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestStartAfterReasonServed checks that Designs.Get and Designs.List serve each starts-after edge with the reason it
// was stored with, and serve "" for an edge stored with none.
func TestStartAfterReasonServed(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, path := openContractStore(t)
	const (
		designID   = "synthetic-design-reason"
		alpha      = "synthetic-repo/reason-alpha"
		beta       = "synthetic-repo/reason-beta"
		gamma      = "synthetic-repo/reason-gamma"
		betaReason = "Beta reads alpha's output"
	)
	if err := st.CreateDesign(ctx, store.Design{
		ID: designID, Title: "Synthetic reason design", Conversation: designSession, Created: time.Unix(designTime, 0),
	}); err != nil {
		t.Fatalf("CreateDesign: %v", err)
	}
	for _, id := range []string{alpha, beta, gamma} {
		proposal := contractTestVersion(t, contractTestBody(id, "Synthetic "+id, "serious"), 1,
			designSession, "Synthetic proposal.", designTime, nil)
		if err := st.ProposeContractInDesign(ctx, designID, id, proposal); err != nil {
			t.Fatalf("ProposeContractInDesign %s: %v", id, err)
		}
	}
	if err := st.AddDesignEdge(ctx, designID, beta, alpha, betaReason, time.Unix(designTime, 0)); err != nil {
		t.Fatalf("AddDesignEdge %s after %s with a reason: %v", beta, alpha, err)
	}
	if err := st.AddDesignEdge(ctx, designID, gamma, alpha, "", time.Unix(designTime, 0)); err != nil {
		t.Fatalf("AddDesignEdge %s after %s with no reason: %v", gamma, alpha, err)
	}

	want := map[string][]*orreryv1.DesignStartAfter{
		alpha: nil,
		beta:  {{After: alpha, Reason: betaReason}},
		gamma: {{After: alpha}},
	}
	client := designsClient(t, contractsHandler(t, store.NewReader(path), nil))
	got, err := client.Get(ctx, connect.NewRequest(&orreryv1.DesignsGetRequest{Id: designID}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	checkReasonStarts(t, "Get", got.Msg.GetDesign().GetContracts(), want)

	listed, err := client.List(ctx, connect.NewRequest(&orreryv1.DesignsListRequest{}))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	var listedDesign *orreryv1.Design
	for _, design := range listed.Msg.GetDesigns() {
		if design.GetId() == designID {
			listedDesign = design
		}
	}
	if listedDesign == nil {
		t.Fatalf("List does not carry design %s: %v", designID, listed.Msg)
	}
	checkReasonStarts(t, "List", listedDesign.GetContracts(), want)
}

// checkReasonStarts fails the test unless contracts holds one contract for each id want names, and each serves, as its
// starts-after edges, the edges want names for it, each with its reason. stage names the read the contracts came from.
func checkReasonStarts(
	t *testing.T,
	stage string,
	contracts []*orreryv1.DesignContract,
	want map[string][]*orreryv1.DesignStartAfter,
) {
	t.Helper()
	if len(contracts) != len(want) {
		t.Fatalf("%s carries %d contracts, want %d", stage, len(contracts), len(want))
	}
	for _, contract := range contracts {
		starts := contract.GetStartsAfter()
		if !slices.EqualFunc(starts, want[contract.GetId()], func(a, b *orreryv1.DesignStartAfter) bool {
			return proto.Equal(a, b)
		}) {
			t.Errorf("%s serves %s starts after %v, want %v", stage, contract.GetId(), starts, want[contract.GetId()])
		}
	}
}
