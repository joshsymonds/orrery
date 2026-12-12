package enginehost

import (
	"errors"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestDeliveryOneAgreementAcrossProposalAndWorkingDraft(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := httptest.NewServer(NewHandler(ServeConfig{
		Contracts: contractTestContracts(st), Designs: &Designs{Store: st, Now: designTestAt}, Delivery: st,
	}))
	t.Cleanup(server.Close)
	client := enginev1connect.NewContractsClient(server.Client(), server.URL)
	designs := enginev1connect.NewDesignsClient(server.Client(), server.URL)
	const id = "joined-output"
	createDesign(t, designs, id, "Joined output")
	first := contractTestBody(stepGitTestRepo(t))
	second := contractTestBody(stepGitTestRepo(t))
	second.Id = designTestSecondID
	if err := proposeIntoDesign(t, client, id, first); err != nil {
		t.Fatal(err)
	}
	if err := proposeIntoDesign(t, client, id, second); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("second agreement: %v", err)
	}
	if _, err := st.Contract(ctx, second.GetId()); !errors.Is(err, store.ErrNoContract) {
		t.Fatalf("refusal stored a second contract: %v", err)
	}
	draft := connect.NewRequest(&v1.DraftContractRequest{Id: second.Id, Design: id, Contract: second})
	headlessCaller(draft.Header())
	if _, err := client.DraftContract(ctx, draft); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("second draft: %v", err)
	}
	if _, err := client.AcceptContract(ctx, connect.NewRequest(&v1.AcceptContractRequest{
		Id: first.Id, Words: "Run without the plan",
	})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("direct accept: %v", err)
	}
	if got, readErr := st.Contract(ctx, first.Id); readErr != nil || got.State != store.ContractProposed {
		t.Fatalf("direct acceptance bypassed the Plan: %+v, %v", got, readErr)
	}
	// A draft left by an earlier stage must not bypass the single-agreement write.
	fixture := newDeliveryFixture(t, false)
	version, err := contractVersionOf(
		second.Id,
		second,
		nil,
		contractTestWords,
		contractTestHeadless,
		designTestAt().Unix(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err = fixture.store.DraftContract(ctx, store.ContractDraft{
		ID:      second.Id,
		Design:  deliveryDesign,
		Body:    version.Body,
		Writer:  contractTestHeadless,
		Created: designTestAt(),
		Updated: designTestAt(),
	}); err != nil {
		t.Fatal(err)
	}
	fixture.plan(t)
	previous := &contractService{contracts: contractTestContracts(fixture.store), delivery: true}
	working := connect.NewRequest(&v1.ProposeWorkingRequest{Id: second.Id, Words: contractTestWords})
	headlessCaller(working.Header())
	if _, err = previous.ProposeWorking(ctx, working); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("second agreement from working draft: %v", err)
	}
	if got, readErr := fixture.store.ContractDraft(ctx, second.Id); readErr != nil || got.Body != version.Body {
		t.Fatalf("refusal lost the working draft: %+v, %v", got, readErr)
	}
	if got, readErr := st.Design(
		ctx,
		id,
	); readErr != nil || len(got.Contracts) != 1 ||
		got.Contracts[0].ID != first.Id {
		t.Fatalf("agreement changed: %+v, %v", got, readErr)
	}
}
