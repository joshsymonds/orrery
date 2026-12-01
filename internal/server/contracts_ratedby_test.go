package server_test

import (
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	enginev1connect "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// ratedServeContract is the proposed contract the rating tests write and read, whose one failure is F1.
const ratedServeContract = "synthetic-repo/rated-serve"

// ratedServeFailure returns the failure F1 of ratedServeContract, rated rating with the response prevent.
func ratedServeFailure(rating string) *enginev1.EpicFailure {
	return &enginev1.EpicFailure{Id: "F1", Text: "Synthetic failure.", Rating: rating, Response: "prevent"}
}

// ratedServeBody returns the body of ratedServeContract whose one failure is failure.
func ratedServeBody(failure *enginev1.EpicFailure) *enginev1.EpicContract {
	body := contractTestBody(ratedServeContract, "Synthetic rated", "serious")
	body.Failures = []*enginev1.EpicFailure{failure}
	return body
}

// writeRatedServeRow stores one write of F1 of ratedServeContract as change describes it, which leaves the working body
// holding failure. The write sets the rating, as a rating change does.
func writeRatedServeRow(
	t *testing.T,
	st *store.Store,
	change store.ContractRowChange,
	failure *enginev1.EpicFailure,
) {
	t.Helper()
	encoded, err := protojson.Marshal(ratedServeBody(failure))
	if err != nil {
		t.Fatalf("Marshal body: %v", err)
	}
	value, err := protojson.Marshal(failure)
	if err != nil {
		t.Fatalf("Marshal failure: %v", err)
	}
	if _, _, err = st.WriteContractRow(t.Context(), change,
		func(current store.ContractBody) (store.ContractBody, error) {
			current.Body = string(encoded)
			current.RowValue = string(value)
			current.SetsRating = true
			return current, nil
		},
	); err != nil {
		t.Fatalf("WriteContractRow %s: %v", change.Row, err)
	}
}

// proposeRatedServe proposes ratedServeContract as version 1 with F1 rated serious, by contractWriterA at contractTimeA.
func proposeRatedServe(t *testing.T, st *store.Store) {
	t.Helper()
	proposal := contractTestVersion(
		t, ratedServeBody(ratedServeFailure("serious")), 1, contractWriterA, "Synthetic proposal.", contractTimeA, nil,
	)
	if err := st.ProposeContract(t.Context(), ratedServeContract, proposal); err != nil {
		t.Fatalf("ProposeContract: %v", err)
	}
}

// reviseRatedServe revises ratedServeContract to version 2, with its one failure rated rating, by contractWriterA, the
// working conversation of the contract, at at.
func reviseRatedServe(t *testing.T, st *store.Store, rating string, at int64) {
	t.Helper()
	revision := contractTestVersion(
		t, ratedServeBody(ratedServeFailure(rating)), 2, contractWriterA, "Synthetic revision.", at, nil,
	)
	if err := st.ReviseContract(t.Context(), ratedServeContract, revision); err != nil {
		t.Fatalf("ReviseContract: %v", err)
	}
}

// ratedServeWrite sends req as a Stage WriteRow of ratedServeContract, made by the owner through serve: the request names
// the contract, the owner_serve maker and words, and no session.
func ratedServeWrite(t *testing.T, client enginev1connect.StageClient, req *enginev1.WriteRowRequest) {
	t.Helper()
	req.Contract = ratedServeContract
	req.Words = "Owner's rating."
	req.Maker = &enginev1.StageMaker{Kind: store.StageMakerOwnerServe}
	if _, err := client.WriteRow(t.Context(), connect.NewRequest(req)); err != nil {
		t.Fatalf("WriteRow %s: %v", req.GetRow(), err)
	}
}

// TestContractFailureRatedByStageWriteSetsRatingOnlyWhenRatingMoves checks that a WriteRow through the Stage service
// stores the write as setting its F row's rating when it adds the row, or changes its rating, verb or response, and
// stores a text-only change, or a removal, as not setting it.
func TestContractFailureRatedByStageWriteSetsRatingOnlyWhenRatingMoves(t *testing.T) {
	t.Parallel()
	st, _ := openContractStore(t)
	proposeRatedServe(t, st)
	client := serveStageEngine(t, st)

	ratedServeWrite(t, client, &enginev1.WriteRowRequest{
		Row: "F2", Value: `{"text":"Synthetic second.","rating":"minor","response":"accept"}`,
	})
	ratedServeWrite(t, client, &enginev1.WriteRowRequest{
		Row: "F1", Value: `{"text":"Synthetic failure, reworded.","rating":"serious","response":"prevent"}`,
	})
	ratedServeWrite(t, client, &enginev1.WriteRowRequest{
		Row: "F1", Value: `{"text":"Synthetic failure, reworded.","rating":"severe","response":"prevent"}`,
	})
	ratedServeWrite(t, client, &enginev1.WriteRowRequest{
		Row:   "F1",
		Value: `{"text":"Synthetic failure, reworded.","rating":"severe","verb":"reduce","response":"prevent"}`,
	})
	ratedServeWrite(t, client, &enginev1.WriteRowRequest{
		Row:   "F1",
		Value: `{"text":"Synthetic failure, reworded.","rating":"severe","verb":"reduce","response":"a new response"}`,
	})
	ratedServeWrite(t, client, &enginev1.WriteRowRequest{Row: "F2", Remove: true})

	writes, err := st.ContractRowWrites(t.Context(), ratedServeContract)
	if err != nil {
		t.Fatalf("ContractRowWrites: %v", err)
	}
	want := []bool{true, false, true, true, true, false}
	if len(writes) != len(want) {
		t.Fatalf("stored %d writes, want %d", len(writes), len(want))
	}
	for i, write := range writes {
		if write.Rated != want[i] {
			t.Fatalf("write %d (%s) Rated = %v, want %v", write.Seq, write.Row, write.Rated, want[i])
		}
	}
}

// TestContractFailureRatedByGetServesOwnerThroughServe checks that Get serves the F row an owner's write through serve
// rated, with the owner_serve maker, no session, and the write's words and time.
func TestContractFailureRatedByGetServesOwnerThroughServe(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	proposeRatedServe(t, st)
	ratedServeWrite(t, serveStageEngine(t, st), &enginev1.WriteRowRequest{
		Row: "F1", Value: `{"text":"Synthetic failure.","rating":"severe","response":"prevent"}`,
	})
	client := contractsClient(t, contractsHandler(t, store.NewReader(path), nil))

	reply, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.ContractsGetRequest{Id: ratedServeContract}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	want := []*orreryv1.ContractFailureRated{{
		Row: "F1", Seq: 1, Version: 1, Maker: &orreryv1.RecordMaker{Kind: store.StageMakerOwnerServe},
		Words: "Owner's rating.", Time: designAnswerTime,
	}}
	if got := reply.Msg.GetRated(); !proto.Equal(&orreryv1.ContractsGetResponse{Rated: got},
		&orreryv1.ContractsGetResponse{Rated: want}) {
		t.Fatalf("rated = %v, want %v", got, want)
	}
}

// TestContractFailureRatedByGetNamesReviserOfRatingChange checks that a revision that changes a rating after the owner's
// row write names the reviser, as a whole version: no seq, no maker, and the revision's version, writer, words and time.
func TestContractFailureRatedByGetNamesReviserOfRatingChange(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	proposeRatedServe(t, st)
	writeRatedServeRow(t, st, store.ContractRowChange{
		Contract: ratedServeContract, Row: "F1", Action: store.RowActionWrite, Words: "Minor is fine.",
		Maker:   store.StageMaker{Kind: store.StageMakerOwnerConversation, Quote: "Minor is fine."},
		Session: contractWriterB, At: contractTimeB,
	}, ratedServeFailure("minor"))
	reviseRatedServe(t, st, "severe", contractTimeBRev)
	client := contractsClient(t, contractsHandler(t, store.NewReader(path), nil))

	reply, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.ContractsGetRequest{Id: ratedServeContract}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	want := []*orreryv1.ContractFailureRated{{
		Row: "F1", Version: 2, Writer: contractWriterA, Words: "Synthetic revision.", Time: contractTimeBRev,
	}}
	if got := reply.Msg.GetRated(); !proto.Equal(&orreryv1.ContractsGetResponse{Rated: got},
		&orreryv1.ContractsGetResponse{Rated: want}) {
		t.Fatalf("rated = %v, want %v", got, want)
	}
}

// TestContractFailureRatedByGetKeepsOwnerRatingOnUnchangedRevision checks that a revision which keeps the owner's rating
// does not move it: Get names the owner's conversation write, with its quote, the session that stored it, and its words.
func TestContractFailureRatedByGetKeepsOwnerRatingOnUnchangedRevision(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	proposeRatedServe(t, st)
	writeRatedServeRow(t, st, store.ContractRowChange{
		Contract: ratedServeContract, Row: "F1", Action: store.RowActionWrite, Words: "Minor is fine.",
		Maker:   store.StageMaker{Kind: store.StageMakerOwnerConversation, Quote: "Minor is fine."},
		Session: contractWriterB, At: contractTimeB,
	}, ratedServeFailure("minor"))
	reviseRatedServe(t, st, "minor", contractTimeBRev)
	client := contractsClient(t, contractsHandler(t, store.NewReader(path), nil))

	reply, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.ContractsGetRequest{Id: ratedServeContract}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	want := []*orreryv1.ContractFailureRated{{
		Row: "F1", Seq: 1, Version: 1,
		Maker: &orreryv1.RecordMaker{
			Kind: store.StageMakerOwnerConversation, Quote: "Minor is fine.", Session: contractWriterB,
		},
		Writer: contractWriterB, Words: "Minor is fine.", Time: contractTimeB,
	}}
	if got := reply.Msg.GetRated(); !proto.Equal(&orreryv1.ContractsGetResponse{Rated: got},
		&orreryv1.ContractsGetResponse{Rated: want}) {
		t.Fatalf("rated = %v, want %v", got, want)
	}
}

// TestContractFailureRatedByGetServesConversationWithReason checks that Get serves a rating a conversation made for the
// owner with the conversation's reason and delegation, and the session that made it.
func TestContractFailureRatedByGetServesConversationWithReason(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	proposeRatedServe(t, st)
	writeRatedServeRow(t, st, store.ContractRowChange{
		Contract: ratedServeContract, Row: "F1", Action: store.RowActionWrite, Words: "Decided for the owner.",
		Maker: store.StageMaker{
			Kind: store.StageMakerConversation, Reason: "The owner left the rating to us.",
			Delegation: "Rate the failures as you see fit.",
		},
		Session: contractWriterB, At: contractTimeB,
	}, ratedServeFailure("severe"))
	client := contractsClient(t, contractsHandler(t, store.NewReader(path), nil))

	reply, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.ContractsGetRequest{Id: ratedServeContract}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	want := []*orreryv1.ContractFailureRated{{
		Row: "F1", Seq: 1, Version: 1,
		Maker: &orreryv1.RecordMaker{
			Kind: store.StageMakerConversation, Reason: "The owner left the rating to us.",
			Delegation: "Rate the failures as you see fit.", Session: contractWriterB,
		},
		Writer: contractWriterB, Words: "Decided for the owner.", Time: contractTimeB,
	}}
	if got := reply.Msg.GetRated(); !proto.Equal(&orreryv1.ContractsGetResponse{Rated: got},
		&orreryv1.ContractsGetResponse{Rated: want}) {
		t.Fatalf("rated = %v, want %v", got, want)
	}
}

// TestContractFailureRatedByGetNamesProposerOfFirstVersion checks that a failure first proposed in version 1, with no row
// write, is served rated by its proposer: no seq and no maker, with the proposal's writer, words and time.
func TestContractFailureRatedByGetNamesProposerOfFirstVersion(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	proposeRatedServe(t, st)
	client := contractsClient(t, contractsHandler(t, store.NewReader(path), nil))

	reply, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.ContractsGetRequest{Id: ratedServeContract}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	want := []*orreryv1.ContractFailureRated{{
		Row: "F1", Version: 1, Writer: contractWriterA, Words: "Synthetic proposal.", Time: contractTimeA,
	}}
	if got := reply.Msg.GetRated(); !proto.Equal(&orreryv1.ContractsGetResponse{Rated: got},
		&orreryv1.ContractsGetResponse{Rated: want}) {
		t.Fatalf("rated = %v, want %v", got, want)
	}
}

// TestContractFailureRatedByEngineGetContractGivesRated checks that orreryd's GetContract gives the same rating Get
// serves, the owner's conversation write with its quote, on the stored contract's rated list.
func TestContractFailureRatedByEngineGetContractGivesRated(t *testing.T) {
	t.Parallel()
	st, _ := openContractStore(t)
	proposeRatedServe(t, st)
	writeRatedServeRow(t, st, store.ContractRowChange{
		Contract: ratedServeContract, Row: "F1", Action: store.RowActionWrite, Words: "Minor is fine.",
		Maker:   store.StageMaker{Kind: store.StageMakerOwnerConversation, Quote: "Minor is fine."},
		Session: contractWriterB, At: contractTimeB,
	}, ratedServeFailure("minor"))
	engine := serveContractEngine(t, st)

	reply, err := engine.GetContract(t.Context(), connect.NewRequest(&enginev1.GetContractRequest{
		Id: ratedServeContract,
	}))
	if err != nil {
		t.Fatalf("GetContract: %v", err)
	}
	want := []*enginev1.StageFailureRated{{
		Row: "F1", Seq: 1, Version: 1,
		Maker: &enginev1.StageMaker{
			Kind: store.StageMakerOwnerConversation, Quote: "Minor is fine.",
		},
		Writer: contractWriterB, Words: "Minor is fine.", At: contractTimeB,
	}}
	got := reply.Msg.GetContract().GetRated()
	if !proto.Equal(&enginev1.StoredContract{Rated: got}, &enginev1.StoredContract{Rated: want}) {
		t.Fatalf("rated = %v, want %v", got, want)
	}
}
