package enginehost

import (
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// draftInDesign drafts the contract id into design through the Contracts service, from the headless session, and
// returns the body it drafted. It fails the test on error.
func draftInDesign(t *testing.T, server designTestServer, design, id string) *v1.EpicContract {
	t.Helper()
	body := contractTestBody(stepGitTestRepo(t))
	body.Id = id
	if _, err := server.contracts.DraftContract(
		t.Context(), draftTestRequest(body, nil, contractTestWords, design)); err != nil {
		t.Fatalf("DraftContract %s into %s: %v", id, design, err)
	}
	return body
}

// proposeDrafted proposes body, the body of a draft, under its id with no design named, so it joins the draft's design.
func proposeDrafted(t *testing.T, server designTestServer, body *v1.EpicContract) {
	t.Helper()
	req := connect.NewRequest(&v1.ProposeContractRequest{Id: body.GetId(), Contract: body, Words: contractTestWords})
	headlessCaller(req.Header())
	if _, err := server.contracts.ProposeContract(t.Context(), req); err != nil {
		t.Fatalf("ProposeContract %s: %v", body.GetId(), err)
	}
}

// designDraft returns the draft with id that design holds, or nil when it holds none.
func designDraft(design *v1.StoredDesign, id string) *v1.StoredDesignDraft {
	for _, draft := range design.GetDrafts() {
		if draft.GetId() == id {
			return draft
		}
	}
	return nil
}

// TestDesignOrderRecordsEdgesOfDrafts checks that OrderDesign records a starts-after edge between two drafts of a
// design before either is proposed, replies with the design's drafts and what each starts after, and logs 'ordered';
// that GetDesign serves the edge on the draft once its predecessor is proposed; and that the draft proposed under its
// id is a contract that starts after the same contract for the same reason.
func TestDesignOrderRecordsEdgesOfDrafts(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := startDesignServer(t, st)
	const design = "design-draft-order"
	createDesign(t, server.designs, design, "Design draft order")
	const (
		first  = "synthetic-repo-1c2d3e4/draft-first"
		second = "synthetic-repo-2d3e4f5/draft-second"
	)
	const reason = "Second reads the table first adds"
	firstBody := draftInDesign(t, server, design, first)
	secondBody := draftInDesign(t, server, design, second)
	logged, err := st.DesignLog(t.Context(), design)
	if err != nil {
		t.Fatalf("DesignLog: %v", err)
	}

	order := connect.NewRequest(&v1.OrderDesignRequest{
		Design: design, Contract: second, After: []string{first}, Reason: reason,
	})
	headlessCaller(order.Header())
	reply, err := server.designs.OrderDesign(t.Context(), order)
	if err != nil {
		t.Fatalf("OrderDesign between drafts: %v", err)
	}
	wantEdge := []*v1.StoredDesignEdge{{After: first, Reason: reason}}
	wantSecond := &v1.StoredDesignDraft{
		Id: second, Title: secondBody.GetTitle(), Repository: secondBody.GetRepository(),
		After: []string{first}, StartsAfter: wantEdge,
	}
	if got := designDraft(reply.Msg.GetDesign(), second); !proto.Equal(got, wantSecond) {
		t.Errorf("OrderDesign reply serves draft %s as %v, want %v", second, got, wantSecond)
	}
	wantFirst := &v1.StoredDesignDraft{Id: first, Title: firstBody.GetTitle(), Repository: firstBody.GetRepository()}
	if got := designDraft(reply.Msg.GetDesign(), first); !proto.Equal(got, wantFirst) {
		t.Errorf("OrderDesign reply serves draft %s as %v, want %v", first, got, wantFirst)
	}
	ordered := store.DesignLogLine{
		Design: design, Seq: int64(len(logged)) + 1, At: designTestAt().Unix(), Maker: store.LogMakerConversation,
		Session: contractTestHeadless, What: "ordered", IDs: []string{second, first},
	}
	wantDesignLog(t, st, design, append(logged, ordered))

	proposeDrafted(t, server, firstBody)
	got, err := server.designs.GetDesign(t.Context(), connect.NewRequest(&v1.GetDesignRequest{Id: design}))
	if err != nil {
		t.Fatalf("GetDesign once the predecessor is proposed: %v", err)
	}
	if designContract(got.Msg.GetDesign(), first) == nil || designDraft(got.Msg.GetDesign(), first) != nil {
		t.Errorf("design serves %s as %v, want it a contract and no draft", first, got.Msg.GetDesign())
	}
	if draft := designDraft(got.Msg.GetDesign(), second); !proto.Equal(draft, wantSecond) {
		t.Errorf("draft %s once its predecessor is proposed = %v, want %v", second, draft, wantSecond)
	}

	proposeDrafted(t, server, secondBody)
	got, err = server.designs.GetDesign(t.Context(), connect.NewRequest(&v1.GetDesignRequest{Id: design}))
	if err != nil {
		t.Fatalf("GetDesign once both are proposed: %v", err)
	}
	if drafts := got.Msg.GetDesign().GetDrafts(); len(drafts) != 0 {
		t.Errorf("design serves drafts %v once both are proposed, want none", drafts)
	}
	contract := designContract(got.Msg.GetDesign(), second)
	if len(contract.GetAfter()) != 1 || contract.GetAfter()[0] != first {
		t.Errorf("contract %s starts after %v, want [%s]", second, contract.GetAfter(), first)
	}
	if starts := contract.GetStartsAfter(); len(starts) != 1 || !proto.Equal(starts[0], wantEdge[0]) {
		t.Errorf("contract %s starts after %v, want %v", second, starts, wantEdge)
	}
}

// TestDesignOrderRefusesADraftOutsideTheDesign checks that OrderDesign refuses an edge to a draft that joins no design
// as a failed precondition whose message names the draft and the design, and logs nothing.
func TestDesignOrderRefusesADraftOutsideTheDesign(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := startDesignServer(t, st)
	const design = "design-draft-outside"
	createDesign(t, server.designs, design, "Design draft outside")
	const (
		member = "synthetic-repo-3e4f5a6/draft-member"
		lone   = "synthetic-repo-4f5a6b7/draft-lone"
	)
	draftInDesign(t, server, design, member)
	draftInDesign(t, server, "", lone)
	logged, err := st.DesignLog(t.Context(), design)
	if err != nil {
		t.Fatalf("DesignLog: %v", err)
	}

	order := connect.NewRequest(&v1.OrderDesignRequest{Design: design, Contract: member, After: []string{lone}})
	headlessCaller(order.Header())
	_, err = server.designs.OrderDesign(t.Context(), order)
	wantContractRefusal(t, err, connect.CodeFailedPrecondition,
		"contract "+lone+" is not in design "+design+": contract not in design")
	wantDesignLog(t, st, design, logged)
}
