package enginehost

import (
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/contracttext"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// steelmanTestFirstIntent and steelmanTestSecondIntent are the intents of the two versions the newest-version test
// stores. They are distinct, so a text that carries the earlier version shows the first intent.
const (
	steelmanTestFirstIntent  = "Synthetic first intent."
	steelmanTestSecondIntent = "Synthetic second intent."
)

// TestSteelmanStandaloneContractGetNewestRendersOnlyNewestVersion checks that GetContract with newest carries the text
// of a revised contract's newest version: the rendering of the stored newest body with its open decisions, which are D1
// alone since D2 is answered. The text holds the revision's intent and not the first version's.
func TestSteelmanStandaloneContractGetNewestRendersOnlyNewestVersion(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := startContractServer(t, st, contractTestContracts(st))
	first := contractTestBody(server.repo)
	first.Intent = steelmanTestFirstIntent
	if _, err := proposeContract(t, server.contracts, headlessCaller, first, contractTestDecisions()); err != nil {
		t.Fatalf("ProposeContract: %v", err)
	}
	revision := reviseRequest(server.repo)
	revision.Contract.Intent = steelmanTestSecondIntent
	if _, err := reviseContract(t.Context(), server.contracts, headlessCaller, revision); err != nil {
		t.Fatalf("ReviseContract: %v", err)
	}

	got, err := server.contracts.GetContract(
		t.Context(), connect.NewRequest(&v1.GetContractRequest{Id: epicServiceID, Newest: true}))
	if err != nil {
		t.Fatalf("GetContract newest: %v", err)
	}
	versions := got.Msg.GetContract().GetVersions()
	if len(versions) != 2 {
		t.Fatalf("GetContract carries %d versions, want 2", len(versions))
	}
	newest := versions[1]
	open := contractTestDecisions()[:1]
	want := contracttext.Render(newest.GetContract(), open)
	if got.Msg.GetText() != want {
		t.Errorf("GetContract text = %q, want the newest version with its open decisions %q",
			got.Msg.GetText(), want)
	}
	if !strings.Contains(got.Msg.GetText(), steelmanTestSecondIntent) {
		t.Errorf("GetContract text does not hold the newest version's intent %q", steelmanTestSecondIntent)
	}
	if strings.Contains(got.Msg.GetText(), steelmanTestFirstIntent) {
		t.Errorf("GetContract text holds the earlier version's intent %q", steelmanTestFirstIntent)
	}
}

// TestSteelmanStandaloneContractGetNewestRendersDraft checks that GetContract with newest, for an id that only a draft
// holds, carries no contract and carries the draft's text: the rendering of the draft's body with its open decisions.
// An id that neither a contract nor a draft holds is still not found with newest.
func TestSteelmanStandaloneContractGetNewestRendersDraft(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := startContractServer(t, st, contractTestContracts(st))
	body := contractTestBody(server.repo)
	body.Intent = steelmanTestFirstIntent
	reply, err := server.contracts.DraftContract(
		t.Context(), draftTestRequest(body, contractTestDecisions(), contractTestWords, ""))
	if err != nil {
		t.Fatalf("DraftContract: %v", err)
	}
	draft := reply.Msg.GetDraft()

	got, err := server.contracts.GetContract(
		t.Context(), connect.NewRequest(&v1.GetContractRequest{Id: body.GetId(), Newest: true}))
	if err != nil {
		t.Fatalf("GetContract newest of a draft: %v", err)
	}
	if got.Msg.GetContract() != nil {
		t.Errorf("GetContract of a draft carries a contract %v, want none", got.Msg.GetContract())
	}
	want := contracttext.Render(draft.GetContract(), contractTestDecisions()[:1])
	if got.Msg.GetText() != want {
		t.Errorf("GetContract text = %q, want the draft rendered with its open decisions %q", got.Msg.GetText(), want)
	}

	_, err = server.contracts.GetContract(
		t.Context(), connect.NewRequest(&v1.GetContractRequest{Id: "synthetic-missing/none", Newest: true}))
	wantContractRefusal(t, err, connect.CodeNotFound, "contract synthetic-missing/none not found")
}
