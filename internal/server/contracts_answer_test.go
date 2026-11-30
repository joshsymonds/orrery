package server_test

import (
	"net/http"
	"reflect"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"

	enginev1connect "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
)

// The design, contract and working conversation the answer tests decide. The contract is proposed into the design with
// decision D1 open, which recommends decisionAnswerRecommended and offers decisionAnswerOther as well.
const (
	decisionAnswerDesign       = "design-decision-answer"
	decisionAnswerContract     = "synthetic-repo/decision-answer"
	decisionAnswerConversation = "synthetic-decision-conversation"
	decisionAnswerDecision     = "D1"
	decisionAnswerRecommended  = "Synthetic option one."
	decisionAnswerOther        = "Synthetic option two."
)

// seedDecisionAnswerContract seeds the design decisionAnswerDesign, whose working conversation is the sessions row
// decisionAnswerConversation, and proposes decisionAnswerContract into it with decision D1 open in st.
func seedDecisionAnswerContract(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := t.Context()
	seedContractSession(t, st, decisionAnswerConversation)
	if err := st.CreateDesign(ctx, store.Design{
		ID: decisionAnswerDesign, Title: "Synthetic decision answer", Conversation: decisionAnswerConversation,
		Created: time.Unix(contractTimeA, 0),
	}); err != nil {
		t.Fatalf("CreateDesign: %v", err)
	}
	proposal := contractTestVersion(t, contractTestBody(decisionAnswerContract, "Synthetic answer", "serious"), 1,
		decisionAnswerConversation, "Synthetic proposal.", contractTimeA,
		[]store.ContractDecision{contractTestDecisionD1("")})
	if err := st.ProposeContractInDesign(ctx, decisionAnswerDesign, decisionAnswerContract, proposal); err != nil {
		t.Fatalf("ProposeContractInDesign: %v", err)
	}
}

// answerContractsHandler returns the guarded handler of a server reading contracts from reader, forwarding the commands
// to commands and the answers to stages. Either client may be nil.
func answerContractsHandler(
	t *testing.T,
	reader *store.Reader,
	commands enginev1connect.ContractsClient,
	stages enginev1connect.StageClient,
) http.Handler {
	t.Helper()
	handler, err := server.New(server.Config{
		Logins:           []string{allowedLogin},
		Tmux:             newTmuxClient(t),
		Push:             newPushStore(t),
		Sessions:         reader,
		ContractCommands: commands,
		StageCommands:    stages,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return handler
}

// answerDecisionThrough answers decision D1 of decisionAnswerContract through client by words or, when accept is set,
// by the recommendation, and returns the contract the reply names.
func answerDecisionThrough(
	t *testing.T,
	client orreryv1connect.ContractsClient,
	answer string,
	accept bool,
) *orreryv1.Contract {
	t.Helper()
	reply, err := client.Answer(t.Context(), connect.NewRequest(&orreryv1.ContractsAnswerRequest{
		Id: decisionAnswerContract, Decision: decisionAnswerDecision, Answer: answer, Accept: accept,
	}))
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	return reply.Msg.GetContract()
}

// TestContractDecisionAnswerByWordsMakesNextVersionAcceptable checks that an open decision answered through
// Contracts.Answer makes the contract's next version with the answer, made by the owner, and that Contracts.Accept is
// refused for the decision before the answer and succeeds after it.
func TestContractDecisionAnswerByWordsMakesNextVersionAcceptable(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, path := openContractStore(t)
	seedDecisionAnswerContract(t, st)
	client := contractsClient(t, answerContractsHandler(t, store.NewReader(path),
		serveContractEngine(t, st), serveStageEngine(t, st)))

	_, err := client.Accept(ctx, connect.NewRequest(&orreryv1.ContractsAcceptRequest{
		Id: decisionAnswerContract, Words: "Synthetic accept.",
	}))
	if code := connect.CodeOf(err); code != connect.CodeFailedPrecondition {
		t.Fatalf("Accept before the answer code = %v, want %v (err %v)", code, connect.CodeFailedPrecondition, err)
	}

	answered := answerDecisionThrough(t, client, decisionAnswerOther, false)
	if answered.GetVersion() != 2 || answered.GetOpenDecisions() != 0 {
		t.Fatalf("Answer replied version %d with %d open decisions, want version 2 with none",
			answered.GetVersion(), answered.GetOpenDecisions())
	}
	record, err := st.Contract(ctx, decisionAnswerContract)
	if err != nil {
		t.Fatalf("Contract: %v", err)
	}
	if len(record.Versions) != 2 {
		t.Fatalf("contract has %d versions, want 2", len(record.Versions))
	}
	next := record.Versions[1]
	wantDecisions := []store.ContractDecision{contractTestDecisionD1(decisionAnswerOther)}
	if next.Version != 2 || next.Writer != "" || next.Words != decisionAnswerOther ||
		next.At != designAnswerTime || !slices.Equal(next.ChangedRows, []string{decisionAnswerDecision}) ||
		len(next.ChangedSections) != 0 || !reflect.DeepEqual(next.Decisions, wantDecisions) ||
		next.Repository != record.Versions[0].Repository || next.Title != record.Versions[0].Title ||
		next.Care != record.Versions[0].Care || next.Body != record.Versions[0].Body {
		t.Fatalf("version 2 = %+v, want the newest version's body with D1 answered by the owner", next)
	}

	accepted, err := client.Accept(ctx, connect.NewRequest(&orreryv1.ContractsAcceptRequest{
		Id: decisionAnswerContract, Words: "Synthetic accept.",
	}))
	if err != nil {
		t.Fatalf("Accept after the answer: %v", err)
	}
	if got := accepted.Msg.GetContract().GetState(); got != "accepted" {
		t.Fatalf("Accept state = %q, want accepted", got)
	}
}

// TestContractDecisionAnswerAcceptTakesRecommendation checks that accepting the recommendation through Contracts.Answer
// stores the decision's recommendation as its answer and as the version's words.
func TestContractDecisionAnswerAcceptTakesRecommendation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, path := openContractStore(t)
	seedDecisionAnswerContract(t, st)
	client := contractsClient(t, answerContractsHandler(t, store.NewReader(path), nil, serveStageEngine(t, st)))

	answered := answerDecisionThrough(t, client, "", true)
	if answered.GetVersion() != 2 {
		t.Fatalf("Answer version = %d, want 2", answered.GetVersion())
	}
	record, err := st.Contract(ctx, decisionAnswerContract)
	if err != nil {
		t.Fatalf("Contract: %v", err)
	}
	next := record.Versions[1]
	if next.Words != decisionAnswerRecommended || next.Decisions[0].Answer != decisionAnswerRecommended {
		t.Fatalf("version 2 = %+v, want D1 answered with the recommendation %q", next, decisionAnswerRecommended)
	}
}

// TestContractDecisionAnswerRefusedWhenAnswered checks that answering a decision that already has an answer is refused
// through Contracts.Answer as a failed precondition, and stores nothing.
func TestContractDecisionAnswerRefusedWhenAnswered(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, path := openContractStore(t)
	seedDecisionAnswerContract(t, st)
	client := contractsClient(t, answerContractsHandler(t, store.NewReader(path), nil, serveStageEngine(t, st)))
	answerDecisionThrough(t, client, decisionAnswerOther, false)

	_, err := client.Answer(ctx, connect.NewRequest(&orreryv1.ContractsAnswerRequest{
		Id: decisionAnswerContract, Decision: decisionAnswerDecision, Answer: decisionAnswerRecommended,
	}))
	if code := connect.CodeOf(err); code != connect.CodeFailedPrecondition {
		t.Fatalf("second Answer code = %v, want %v (err %v)", code, connect.CodeFailedPrecondition, err)
	}
	record, err := st.Contract(ctx, decisionAnswerContract)
	if err != nil {
		t.Fatalf("Contract: %v", err)
	}
	if len(record.Versions) != 2 || record.Versions[1].Decisions[0].Answer != decisionAnswerOther {
		t.Fatalf("versions = %+v, want the first answer kept on version 2", record.Versions)
	}
}

// TestContractDecisionAnswerWorkingCopyTakesSameAnswer checks that a contract with a working copy has the same answer
// on the copy's decision, and that the copy keeps its version, writer and row writes.
func TestContractDecisionAnswerWorkingCopyTakesSameAnswer(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, path := openContractStore(t)
	seedDecisionAnswerContract(t, st)
	if _, _, err := st.WriteContractRow(ctx, store.ContractRowChange{
		Contract: decisionAnswerContract, Row: "R1", Action: store.RowActionWrite, Session: decisionAnswerConversation,
		At: contractTimeA,
	}, func(current store.ContractBody) (store.ContractBody, error) {
		return current, nil
	}); err != nil {
		t.Fatalf("WriteContractRow: %v", err)
	}
	client := contractsClient(t, answerContractsHandler(t, store.NewReader(path), nil, serveStageEngine(t, st)))

	answerDecisionThrough(t, client, decisionAnswerOther, false)

	working, err := st.ContractWorkingCopy(ctx, decisionAnswerContract)
	if err != nil {
		t.Fatalf("ContractWorkingCopy: %v", err)
	}
	if working.Version != 1 || working.Writer != decisionAnswerConversation ||
		!slices.Equal(working.ChangedRows, []string{"R1"}) || len(working.Decisions) != 1 ||
		working.Decisions[0].Answer != decisionAnswerOther {
		t.Fatalf("working copy = %+v, want version 1 kept with D1 answered %q", working, decisionAnswerOther)
	}
	writes, err := st.ContractRowWrites(ctx, decisionAnswerContract)
	if err != nil {
		t.Fatalf("ContractRowWrites: %v", err)
	}
	if len(writes) != 1 || writes[0].Row != "R1" || writes[0].Version != 1 {
		t.Fatalf("row writes = %+v, want the one write to R1 over version 1 kept", writes)
	}
}

// TestContractDecisionAnswerTellsWorkingConversation checks that the answer is logged as an answered line the design's
// working conversation is owed, as a caller event.
func TestContractDecisionAnswerTellsWorkingConversation(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedDecisionAnswerContract(t, st)
	client := contractsClient(t, answerContractsHandler(t, store.NewReader(path), nil, serveStageEngine(t, st)))

	answerDecisionThrough(t, client, decisionAnswerOther, false)

	events, err := st.DesignEvents(t.Context())
	if err != nil {
		t.Fatalf("DesignEvents: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("design events = %+v, want the one answered line", events)
	}
	event := events[0]
	if event.ID != store.DesignLineEvent(decisionAnswerDesign, 1) || event.Recipient.ID != decisionAnswerConversation ||
		event.Line.What != "answered" || event.Line.Maker != store.LogMakerOwner || event.Line.Session != "" ||
		!slices.Equal(event.Line.IDs, []string{decisionAnswerContract, decisionAnswerDecision}) ||
		event.Line.Words != decisionAnswerOther {
		t.Fatalf("design event = %+v, want the owner's answered line owed to %s", event, decisionAnswerConversation)
	}
}
