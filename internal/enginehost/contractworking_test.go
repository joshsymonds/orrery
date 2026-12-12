package enginehost

import (
	"errors"
	"net/http"
	"slices"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/store"
)

// contractWorkingRating is a failure rating that is no level, so a propose or revise of a body whose first failure has
// it is refused by the body's checks; contractWorkingRefusal is that refusal's message, and contractWorkingField is the
// field it names.
const (
	contractWorkingRating  = "dire"
	contractWorkingField   = "failures[0].rating"
	contractWorkingRefusal = contractWorkingField + ": not limited, serious or severe"
)

// bodyEdit returns the edit that sets the body of a draft or working copy to body, with decisions, as a row write of the
// stage leaves it. It fails the test when body does not encode.
func bodyEdit(t *testing.T, body *v1.EpicContract, decisions []*v1.ContractDecision) store.ContractEdit {
	t.Helper()
	encoded, err := protojson.Marshal(body)
	if err != nil {
		t.Fatalf("Marshal body: %v", err)
	}
	return func(current store.ContractBody) (store.ContractBody, error) {
		current.Body = string(encoded)
		current.Decisions = storeDecisions(decisions)
		current.Repository, current.Title = body.GetRepository(), body.GetTitle()
		return current, nil
	}
}

// writeContractRow writes row of the contract id into st through edit, from the headless session at hours after
// contractTestAt, into design when the id is a new draft's. It fails the test on error.
func writeContractRow(t *testing.T, st *store.Store, design, id, row string, edit store.ContractEdit, hours int64) {
	t.Helper()
	if _, _, err := st.WriteContractRow(t.Context(), store.ContractRowChange{
		Contract: id, Design: design, Row: row, Action: store.RowActionWrite, Session: contractTestHeadless,
		At: contractHour(hours),
	}, edit); err != nil {
		t.Fatalf("WriteContractRow %s of %s: %v", row, id, err)
	}
}

// proposeWorking sends a ProposeWorking of id with words from the caller headers set, and returns the reply's contract.
func proposeWorking(
	t *testing.T,
	client enginev1connect.ContractsClient,
	headers func(http.Header),
	id, words string,
) (*v1.StoredContract, error) {
	t.Helper()
	call := connect.NewRequest(&v1.ProposeWorkingRequest{Id: id, Words: words})
	headers(call.Header())
	reply, err := client.ProposeWorking(t.Context(), call)
	if err != nil {
		return nil, err
	}
	if warnings := reply.Msg.GetWarnings(); len(warnings) != 0 {
		t.Errorf("ProposeWorking warnings = %q, want none", warnings)
	}
	return reply.Msg.GetContract(), nil
}

// wantContractRefusals fails the test unless got holds the refusals of want, in order.
func wantContractRefusals(t *testing.T, got, want []*v1.ContractRefusal) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("refusals = %v, want %v", got, want)
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Errorf("refusal %d = %v, want %v", i, got[i], want[i])
		}
	}
}

// TestRecordsRowsWorkingDraftWrittenByRowsProposedAsVersionOne checks that rows written one at a time into a draft make
// the draft's body and decisions the contract's version 1 when ProposeWorking proposes it, into the draft's design, and
// that the draft is gone after the propose.
func TestRecordsRowsWorkingDraftWrittenByRowsProposedAsVersionOne(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := startDesignServer(t, st)
	createDesign(t, server.designs, draftTestDesign, "Design one")
	body := longContract(stepGitTestRepo(t))
	decisions := contractTestDecisions()
	writeContractRow(t, st, draftTestDesign, epicServiceID, "F1", bodyEdit(t, body, nil), 0)
	writeContractRow(t, st, draftTestDesign, epicServiceID, "D1", bodyEdit(t, body, decisions), 1)

	got, err := proposeWorking(t, server.contracts, headlessCaller, epicServiceID, contractTestWords)
	if err != nil {
		t.Fatalf("ProposeWorking: %v", err)
	}
	want := wantStoredContract(body, decisions, contractTestHeadless)
	if !proto.Equal(got, want) {
		t.Errorf("ProposeWorking reply = %v, want %v", got, want)
	}
	if _, err = st.ContractDraft(t.Context(), epicServiceID); !errors.Is(err, store.ErrNoDraft) {
		t.Errorf("ContractDraft after ProposeWorking: error %v, want one that matches ErrNoDraft", err)
	}
}

// TestRecordsRowsWorkingRowsInWorkingCopyProposedAsVersionTwo checks that rows written one at a time into the working
// copy of a proposed contract are the body ProposeWorking stores as version 2, with the words and writer it is given,
// the changed rows and sections that differ from version 1, and that the working copy is gone after it.
func TestRecordsRowsWorkingRowsInWorkingCopyProposedAsVersionTwo(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := startContractServer(t, st, contractTestContracts(st))
	body := longContract(server.repo)
	if _, err := proposeContract(t, server.contracts, headlessCaller, body, contractTestDecisions()); err != nil {
		t.Fatalf("seed ProposeContract: %v", err)
	}
	revised := longContract(server.repo)
	revised.Title = "Synthetic revised title"
	answered := contractTestDecisions()
	answered[0].Answer = "Synthetic option one."
	writeContractRow(t, st, "", epicServiceID, "F1", bodyEdit(t, revised, contractTestDecisions()), 1)
	writeContractRow(t, st, "", epicServiceID, "D1", bodyEdit(t, revised, answered), 2)

	before, err := server.contracts.GetContract(
		t.Context(), connect.NewRequest(&v1.GetContractRequest{Id: epicServiceID}))
	if err != nil {
		t.Fatalf("GetContract before ProposeWorking: %v", err)
	}
	working := before.Msg.GetContract().GetWorking()
	if working.GetVersion() != 1 || working.GetContract().GetTitle() != revised.GetTitle() ||
		!slices.Equal(working.GetChangedRows(), []string{"F1", "D1"}) {
		t.Fatalf("working copy = %v, want version 1 with the revised title and rows F1 and D1", working)
	}

	got, err := proposeWorking(t, server.contracts, headlessCaller, epicServiceID, contractTestReviseWords)
	if err != nil {
		t.Fatalf("ProposeWorking: %v", err)
	}
	if n := len(got.GetVersions()); n != 2 {
		t.Fatalf("ProposeWorking reply holds %d versions, want 2", n)
	}
	wantFirst := wantStoredContract(body, contractTestDecisions(), contractTestHeadless).GetVersions()[0]
	if !proto.Equal(got.GetVersions()[0], wantFirst) {
		t.Errorf("version 1 = %v, want it untouched: %v", got.GetVersions()[0], wantFirst)
	}
	second := got.GetVersions()[1]
	if second.GetVersion() != 2 || second.GetContract().GetTitle() != revised.GetTitle() ||
		second.GetWords() != contractTestReviseWords || second.GetWriter() != contractTestHeadless ||
		!slices.Equal(second.GetChangedRows(), []string{"D1"}) ||
		!slices.Equal(second.GetChangedSections(), []string{"title", "decisions"}) {
		t.Errorf("version 2 = %v, want the working copy's title and decisions, with changed rows D1 and changed "+
			"sections title and decisions", second)
	}

	after, err := server.contracts.GetContract(
		t.Context(), connect.NewRequest(&v1.GetContractRequest{Id: epicServiceID}))
	if err != nil {
		t.Fatalf("GetContract after ProposeWorking: %v", err)
	}
	if after.Msg.GetContract().GetWorking() != nil || after.Msg.GetContract().GetVersion() != 2 {
		t.Errorf("contract after ProposeWorking = %v, want version 2 with no working copy", after.Msg.GetContract())
	}
	if _, err = st.ContractWorkingCopy(t.Context(), epicServiceID); !errors.Is(err, store.ErrNoWorking) {
		t.Errorf("ContractWorkingCopy after ProposeWorking: error %v, want one that matches ErrNoWorking", err)
	}
}

// TestRecordsRowsWorkingContinuedConversationRevisesAndProposes checks that once the owner continues a contract's
// design in a new session, that session revises the contract and proposes its working copy, each written by it, while
// the conversation it replaced is refused with a message that names the new working conversation.
func TestRecordsRowsWorkingContinuedConversationRevisesAndProposes(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := startContractServer(t, st, contractTestContracts(st))
	seedProposed(t, server)
	if err := st.ContinueDesign(t.Context(), epicServiceID, contractTestPane, contractTestAt()); err != nil {
		t.Fatalf("ContinueDesign: %v", err)
	}

	_, err := reviseContract(t.Context(), server.contracts, headlessCaller, reviseRequest(server.repo))
	wantContractRefusal(t, err, connect.CodePermissionDenied,
		WorkingConversationRefusal(contractTestHeadless, contractTestPane, epicServiceID))
	revised, err := reviseContract(t.Context(), server.contracts, paneCaller, reviseRequest(server.repo))
	if err != nil {
		t.Fatalf("ReviseContract by the continued conversation: %v", err)
	}
	if newest := revised.GetVersions()[len(revised.GetVersions())-1]; newest.GetVersion() != 2 ||
		newest.GetWriter() != contractTestPane {
		t.Fatalf("newest version after the revise = %v, want version 2 written by %s", newest, contractTestPane)
	}

	retitled := contractTestBody(server.repo)
	retitled.Title = "Synthetic continued title"
	writeContractRow(t, st, "", epicServiceID, "F1", bodyEdit(t, retitled, contractTestDecisions()), 1)
	_, err = proposeWorking(t, server.contracts, headlessCaller, epicServiceID, contractTestReviseWords)
	wantContractRefusal(t, err, connect.CodePermissionDenied,
		WorkingConversationRefusal(contractTestHeadless, contractTestPane, epicServiceID))
	proposed, err := proposeWorking(t, server.contracts, paneCaller, epicServiceID, contractTestReviseWords)
	if err != nil {
		t.Fatalf("ProposeWorking by the continued conversation: %v", err)
	}
	if newest := proposed.GetVersions()[len(proposed.GetVersions())-1]; newest.GetVersion() != 3 ||
		newest.GetWriter() != contractTestPane || newest.GetContract().GetTitle() != retitled.GetTitle() {
		t.Fatalf("newest version after ProposeWorking = %v, want version 3 with the working title, written by %s",
			newest, contractTestPane)
	}
}

// TestRecordsRowsWorkingContinuedDesignRefusesTheReplacedSession checks that once the owner continues a design in a new
// session, the session it replaced can no longer propose a contract into the design, draft one into it, or propose a
// draft of it, each refused with a message that names the new working conversation, and that the new session proposes
// the draft as the writer of its version 1.
func TestRecordsRowsWorkingContinuedDesignRefusesTheReplacedSession(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := startDesignServer(t, st)
	createDesign(t, server.designs, draftTestDesign, "Design one")
	if err := st.ContinueDesign(t.Context(), draftTestDesign, contractTestPane, contractTestAt()); err != nil {
		t.Fatalf("ContinueDesign: %v", err)
	}
	refusal := WorkingConversationRefusal(contractTestHeadless, contractTestPane, draftTestDesign)

	body := contractTestBody(stepGitTestRepo(t))
	wantContractRefusal(t, proposeIntoDesign(t, server.contracts, draftTestDesign, body),
		connect.CodePermissionDenied, refusal)
	drafted := connect.NewRequest(&v1.DraftContractRequest{
		Id: body.GetId(), Contract: body, Words: contractTestWords, Design: draftTestDesign,
	})
	headlessCaller(drafted.Header())
	_, err := server.contracts.DraftContract(t.Context(), drafted)
	wantContractRefusal(t, err, connect.CodePermissionDenied, refusal)

	writeContractRow(t, st, draftTestDesign, body.GetId(), "F1", bodyEdit(t, body, nil), 1)
	_, err = proposeWorking(t, server.contracts, headlessCaller, body.GetId(), contractTestWords)
	wantContractRefusal(t, err, connect.CodePermissionDenied, refusal)
	proposed, err := proposeWorking(t, server.contracts, paneCaller, body.GetId(), contractTestWords)
	if err != nil {
		t.Fatalf("ProposeWorking of the draft by the continued conversation: %v", err)
	}
	if writer := proposed.GetVersions()[0].GetWriter(); writer != contractTestPane {
		t.Fatalf("version 1 written by %s, want the continued conversation %s", writer, contractTestPane)
	}
}

// TestRecordsRowsWorkingRefusedProposalKeptWithItsRefusals checks that a ProposeWorking whose working copy fails the
// checks is refused with the checks' message, that the refusal is kept as a refusal of version 2 with its field and
// text, and logged as 'refused' in the contract's design. The contract stays at version 1 and the working copy stays.
func TestRecordsRowsWorkingRefusedProposalKeptWithItsRefusals(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := startDesignServer(t, st)
	createDesign(t, server.designs, draftTestDesign, "Design one")
	body := contractTestBody(stepGitTestRepo(t))
	if err := proposeIntoDesign(t, server.contracts, draftTestDesign, body); err != nil {
		t.Fatalf("ProposeContract into %s: %v", draftTestDesign, err)
	}
	unrated := contractTestBody(body.GetRepository())
	unrated.Failures[0].Rating = contractWorkingRating
	writeContractRow(t, st, draftTestDesign, body.GetId(), "F1", bodyEdit(t, unrated, nil), 1)
	writeContractRow(t, st, draftTestDesign, body.GetId(), "R1", bodyEdit(t, unrated, nil), 2)

	_, err := proposeWorking(t, server.contracts, headlessCaller, body.GetId(), contractTestReviseWords)
	wantContractRefusal(t, err, connect.CodeInvalidArgument, contractWorkingRefusal)

	got, err := server.contracts.GetContract(
		t.Context(), connect.NewRequest(&v1.GetContractRequest{Id: body.GetId()}))
	if err != nil {
		t.Fatalf("GetContract: %v", err)
	}
	stored := got.Msg.GetContract()
	if stored.GetVersion() != 1 || len(stored.GetVersions()) != 1 {
		t.Errorf("contract after the refused ProposeWorking = %v, want version 1 alone", stored)
	}
	wantContractRefusals(t, stored.GetRefusals(), []*v1.ContractRefusal{{
		Seq: 1, Version: 2, Field: contractWorkingField, Text: contractWorkingRefusal, Session: contractTestHeadless,
		Time: contractTestAt().Unix(),
	}})
	if !slices.Equal(stored.GetWorking().GetChangedRows(), []string{"F1", "R1"}) {
		t.Errorf("working copy after the refusal = %v, want rows F1 and R1 kept", stored.GetWorking())
	}
	wantDesignLog(t, st, draftTestDesign, []store.DesignLogLine{
		{
			Design: draftTestDesign, Seq: 1, At: designTestAt().Unix(), Maker: store.LogMakerConversation,
			Session: contractTestHeadless, What: "created", IDs: []string{draftTestDesign}, Words: designTestIdea,
		},
		{
			Design: draftTestDesign, Seq: 2, At: contractHour(0), Maker: store.LogMakerConversation,
			Session: contractTestHeadless, What: "proposed", IDs: []string{body.GetId()}, Words: contractTestWords,
		},
		{
			Design: draftTestDesign, Seq: 3, At: contractHour(0), Maker: store.LogMakerConversation,
			Session: contractTestHeadless, What: "refused", IDs: []string{body.GetId()}, Words: contractWorkingRefusal,
		},
	})
}

// TestRecordsRowsWorkingRefusedNewProposeKeptUnderItsID checks that a ProposeContract of an id no contract holds, whose
// checks refuse it, keeps the refusal as a refusal of version 1 under that id, and logs it as 'refused' in the design it
// names. No contract is stored.
func TestRecordsRowsWorkingRefusedNewProposeKeptUnderItsID(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := startDesignServer(t, st)
	createDesign(t, server.designs, draftTestDesign, "Design one")
	body := contractTestBody(stepGitTestRepo(t))
	body.Failures[0].Rating = contractWorkingRating
	req := connect.NewRequest(&v1.ProposeContractRequest{
		Id: body.GetId(), Contract: body, Decisions: contractTestDecisions(), Words: contractTestWords,
		Design: draftTestDesign,
	})
	headlessCaller(req.Header())

	_, err := server.contracts.ProposeContract(t.Context(), req)
	wantContractRefusal(t, err, connect.CodeInvalidArgument, contractWorkingRefusal)
	refusals, err := st.ContractRefusals(t.Context(), body.GetId())
	if err != nil {
		t.Fatalf("ContractRefusals: %v", err)
	}
	wantRefusals := []store.ContractRefusal{{
		Contract: body.GetId(), Seq: 1, Version: 1, Field: contractWorkingField, Text: contractWorkingRefusal,
		Session: contractTestHeadless, At: contractTestAt().Unix(),
	}}
	if !slices.Equal(refusals, wantRefusals) {
		t.Errorf("refusals of %s = %+v, want %+v", body.GetId(), refusals, wantRefusals)
	}
	wantDesignLog(t, st, draftTestDesign, []store.DesignLogLine{
		{
			Design: draftTestDesign, Seq: 1, At: designTestAt().Unix(), Maker: store.LogMakerConversation,
			Session: contractTestHeadless, What: "created", IDs: []string{draftTestDesign}, Words: designTestIdea,
		},
		{
			Design: draftTestDesign, Seq: 2, At: contractHour(0), Maker: store.LogMakerConversation,
			Session: contractTestHeadless, What: "refused", IDs: []string{body.GetId()}, Words: contractWorkingRefusal,
		},
	})
	_, err = server.contracts.GetContract(
		t.Context(), connect.NewRequest(&v1.GetContractRequest{Id: body.GetId()}))
	wantContractRefusal(t, err, connect.CodeNotFound, "contract "+body.GetId()+" not found")
}

// TestRecordsRowsWorkingRefusedDraftProposalKeptUnderVersionOne checks that a ProposeWorking of a draft whose checks
// refuse it keeps the refusal as a refusal of version 1, and leaves the draft in place.
func TestRecordsRowsWorkingRefusedDraftProposalKeptUnderVersionOne(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := startDesignServer(t, st)
	createDesign(t, server.designs, draftTestDesign, "Design one")
	body := contractTestBody(stepGitTestRepo(t))
	body.Failures[0].Rating = contractWorkingRating
	if _, err := server.contracts.DraftContract(
		t.Context(), draftTestRequest(body, contractTestDecisions(), contractTestWords, draftTestDesign)); err != nil {
		t.Fatalf("DraftContract into %s: %v", draftTestDesign, err)
	}

	_, err := proposeWorking(t, server.contracts, headlessCaller, body.GetId(), contractTestReviseWords)
	wantContractRefusal(t, err, connect.CodeInvalidArgument, contractWorkingRefusal)
	refusals, err := st.ContractRefusals(t.Context(), body.GetId())
	if err != nil {
		t.Fatalf("ContractRefusals: %v", err)
	}
	if len(refusals) != 1 || refusals[0].Version != 1 || refusals[0].Field != contractWorkingField ||
		refusals[0].Text != contractWorkingRefusal {
		t.Errorf("refusals of the draft = %+v, want one refusal of version 1 on the failure rating", refusals)
	}
	if _, err = st.ContractDraft(t.Context(), body.GetId()); err != nil {
		t.Errorf("ContractDraft after the refused ProposeWorking: %v, want the draft kept", err)
	}
}

// TestRecordsRowsWorkingRefusedReviseKept checks that a ReviseContract whose checks refuse it keeps the refusal as a
// refusal of the version after the newest, with the caller's session, and that a refusal that is not a check, such as a
// revise from another conversation, keeps nothing.
func TestRecordsRowsWorkingRefusedReviseKept(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := startContractServer(t, st, contractTestContracts(st))
	seedProposed(t, server)

	checked := reviseRequest(server.repo)
	checked.Contract.Failures[0].Rating = contractWorkingRating
	_, err := reviseContract(t.Context(), server.contracts, headlessCaller, checked)
	wantContractRefusal(t, err, connect.CodeInvalidArgument, contractWorkingRefusal)
	_, err = reviseContract(t.Context(), server.contracts, paneCaller, reviseRequest(server.repo))
	wantContractRefusal(t, err, connect.CodePermissionDenied,
		WorkingConversationRefusal(contractTestPane, contractTestHeadless, epicServiceID))

	got, err := server.contracts.GetContract(
		t.Context(), connect.NewRequest(&v1.GetContractRequest{Id: epicServiceID}))
	if err != nil {
		t.Fatalf("GetContract: %v", err)
	}
	if version := got.Msg.GetContract().GetVersion(); version != 1 {
		t.Errorf("contract is at version %d after the refused revise, want 1", version)
	}
	wantContractRefusals(t, got.Msg.GetContract().GetRefusals(), []*v1.ContractRefusal{{
		Seq: 1, Version: 2, Field: contractWorkingField, Text: contractWorkingRefusal, Session: contractTestHeadless,
		Time: contractTestAt().Unix(),
	}})
}

// TestRecordsRowsWorkingProposeWithNoWorkingRefused checks that a ProposeWorking of a proposed contract with no working
// copy is refused as failed precondition, with 'working: none', and that an id no contract or draft holds is not found.
// Neither stores a version or a refusal.
func TestRecordsRowsWorkingProposeWithNoWorkingRefused(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := startContractServer(t, st, contractTestContracts(st))
	seedProposed(t, server)

	_, err := proposeWorking(t, server.contracts, headlessCaller, epicServiceID, contractTestReviseWords)
	wantContractRefusal(t, err, connect.CodeFailedPrecondition, "working: none")
	_, err = proposeWorking(t, server.contracts, headlessCaller, contractTestMissing, contractTestReviseWords)
	wantContractRefusal(t, err, connect.CodeNotFound, "contract "+contractTestMissing+" not found")

	got, err := server.contracts.GetContract(
		t.Context(), connect.NewRequest(&v1.GetContractRequest{Id: epicServiceID}))
	if err != nil {
		t.Fatalf("GetContract: %v", err)
	}
	stored := got.Msg.GetContract()
	if stored.GetVersion() != 1 || len(stored.GetVersions()) != 1 || stored.GetWorking() != nil ||
		len(stored.GetRefusals()) != 0 {
		t.Errorf("contract after the refused ProposeWorking = %v, want version 1 with no working copy or refusal",
			stored)
	}
}
