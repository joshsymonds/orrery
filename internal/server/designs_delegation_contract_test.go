package server_test

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/stage"
	"github.com/joshsymonds/orrery/internal/store"
)

// delegationNamesDesign is the design the contract delegation test delegates on, which holds two contracts.
// delegationNamesFirst and delegationNamesSecond are the contracts, in position order, and the conversation is
// designSession.
const (
	delegationNamesDesign = "design-delegation-names"
	delegationNamesFirst  = "synthetic-repo/names-first"
	delegationNamesSecond = "synthetic-repo/names-second"
)

// delegationNamesTime is the unix seconds the contract delegation test creates its design at, and the time of its
// delegation.
const delegationNamesTime int64 = 1_700_000_600

// delegationNamesBody returns the body of a proposed contract id with the additions A1 and A2, which the keep and the
// strike of the test name.
func delegationNamesBody(id string) *enginev1.EpicContract {
	body := contractTestBody(id, "Synthetic names", "serious")
	body.Additions = []*enginev1.EpicAddition{
		{Location: "internal/stage", What: "first", Why: "Needed", Cost: "None"},
		{Location: "internal/store", What: "second", Why: "Needed", Cost: "None"},
	}
	return body
}

// TestDelegationNamesContractOfKeepAndStrike checks that a keep and a strike of an added row, made by the design's
// conversation under a delegation, are stored with the row's contract and that Designs.Get serves that contract on each
// decision. The design holds two contracts and the rows are of the second, so each decision must name the second, not
// the design's first contract and not no contract.
func TestDelegationNamesContractOfKeepAndStrike(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, path := openContractStore(t)
	if err := st.CreateDesign(ctx, store.Design{
		ID: delegationNamesDesign, Title: "Design delegation names", Conversation: designSession,
		Created: time.Unix(delegationNamesTime, 0),
	}); err != nil {
		t.Fatalf("CreateDesign: %v", err)
	}
	seedContractSession(t, st, designSession)
	// The design's working conversation proposes both contracts, as a proposal into a design must come from it.
	for _, id := range []string{delegationNamesFirst, delegationNamesSecond} {
		proposal := contractTestVersion(t, delegationNamesBody(id), 1, designSession, "Synthetic proposal.",
			delegationNamesTime, nil)
		if err := st.ProposeContractInDesign(ctx, delegationNamesDesign, id, proposal); err != nil {
			t.Fatalf("ProposeContractInDesign %s: %v", id, err)
		}
	}
	now := delegationNamesTime
	stages := stage.NewService(stage.Config{
		Store: st,
		Now:   func() time.Time { return time.Unix(now, 0) },
	})
	maker := &enginev1.StageMaker{
		Kind:       store.StageMakerConversation,
		Reason:     "Decided under the delegation.",
		Delegation: "Decide the rows yourself.",
	}

	now = delegationNamesTime + 10
	if _, err := stages.Delegate(ctx, delegationFromConversation(connect.NewRequest(&enginev1.DelegateRequest{
		Design:  delegationNamesDesign,
		Kinds:   []string{store.RowActionKeep, store.RowActionStrike},
		Message: "Decide the rows yourself.",
	}))); err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	now = delegationNamesTime + 20
	if _, err := stages.Keep(ctx, delegationFromConversation(connect.NewRequest(&enginev1.KeepRequest{
		Contract: delegationNamesSecond, Addition: "A1", Words: "Keep the first.", Maker: maker,
	}))); err != nil {
		t.Fatalf("Keep A1 of the second contract: %v", err)
	}
	now = delegationNamesTime + 30
	if _, err := stages.Strike(ctx, delegationFromConversation(connect.NewRequest(&enginev1.StrikeRequest{
		Contract: delegationNamesSecond, Addition: "A2", Words: "Strike the second.", Maker: maker,
	}))); err != nil {
		t.Fatalf("Strike A2 of the second contract: %v", err)
	}

	stored, err := st.DesignDelegations(ctx, delegationNamesDesign)
	if err != nil {
		t.Fatalf("DesignDelegations: %v", err)
	}
	if len(stored) != 1 || len(stored[0].Decisions) != 2 {
		t.Fatalf("stored delegations = %+v, want one delegation with the keep and the strike", stored)
	}
	for _, decision := range stored[0].Decisions {
		if decision.Contract != delegationNamesSecond {
			t.Fatalf("stored decision %s of %s names contract %q, want %q",
				decision.Kind, decision.Ref, decision.Contract, delegationNamesSecond)
		}
	}

	client := designsClient(t, contractsHandler(t, store.NewReader(path), nil))
	get, err := client.Get(ctx, connect.NewRequest(&orreryv1.DesignsGetRequest{Id: delegationNamesDesign}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	want := &orreryv1.DesignDelegation{
		Seq: 1, Kinds: []string{store.RowActionKeep, store.RowActionStrike}, Message: "Decide the rows yourself.",
		Session: designSession, Time: delegationNamesTime + 10,
		Decisions: []*orreryv1.DesignDecision{
			{
				Kind: store.RowActionKeep, Ref: "A1", Text: "Keep the first.", Reason: maker.GetReason(),
				Time: delegationNamesTime + 20, Contract: delegationNamesSecond,
			},
			{
				Kind: store.RowActionStrike, Ref: "A2", Text: "Strike the second.", Reason: maker.GetReason(),
				Time: delegationNamesTime + 30, Contract: delegationNamesSecond,
			},
		},
	}
	got := get.Msg.GetDelegations()
	if len(got) != 1 || !proto.Equal(got[0], want) {
		t.Fatalf("Get delegations = %v, want [%v]", got, want)
	}
}
