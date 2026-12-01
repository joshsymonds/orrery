package stage

import (
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The steps of stageDesign the row step tests add: a research step and a reproduce step, which a row may name, and a
// discovery step, which none may.
const (
	rowStepResearch  = "step-research-one"
	rowStepReproduce = "step-reproduce-one"
	rowStepDiscovery = "step-discovery-one"
)

// addRowStep stores the step of kind, with the id step, against stageDesign in the store of fx.
func addRowStep(t *testing.T, fx stageResearchFixture, step, kind string) {
	t.Helper()
	if err := fx.store.AddDesignStep(t.Context(), store.DesignStep{
		Step: step, Design: stageDesign, Kind: kind, Subject: "Synthetic subject", Repository: "/repo",
		Revision: "abc1234", Created: stageResearchNow(),
	}); err != nil {
		t.Fatalf("AddDesignStep %s: %v", step, err)
	}
}

func TestRecordsRowStepWriteStoresRowValue(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	seedRowsSession(t, fx)
	writeRowAs(t, fx, "F1",
		`{"text":"The page drew a stand-in","rating":"serious","response":"prevent"}`, "First failure")
	if _, err := writeRowFrom(t, fx, rowsSession, &v1.WriteRowRequest{
		Row: "F1", Remove: true, Words: "Strike the failure", Maker: conversationMaker(),
	}); err != nil {
		t.Fatalf("WriteRow remove F1: %v", err)
	}

	writes, err := fx.store.ContractRowWrites(t.Context(), rowsContract)
	if err != nil || len(writes) != 2 {
		t.Fatalf("stored writes = %+v, %v, want two", writes, err)
	}
	var stored v1.EpicFailure
	if err = protojson.Unmarshal([]byte(writes[0].Value), &stored); err != nil {
		t.Fatalf("decode value %q of the write: %v", writes[0].Value, err)
	}
	want := &v1.EpicFailure{Id: "F1", Text: "The page drew a stand-in", Rating: "serious", Response: "prevent"}
	if !proto.Equal(&stored, want) {
		t.Fatalf("stored value = %v, want the failure with its id as %v", &stored, want)
	}
	if writes[1].Action != store.RowActionRemove || writes[1].Value != "" {
		t.Fatalf("removal = %+v, want a remove with no value", writes[1])
	}
}

func TestRecordsRowStepWriteRefusesStepInDesignWithNone(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	seedRowsSession(t, fx)

	_, err := writeRowFrom(t, fx, rowsSession, &v1.WriteRowRequest{
		Row: "R1", Value: `{"text":"Refused","kind":"test"}`, Words: "Refused", Step: rowStepResearch,
		Maker: conversationMaker(),
	})
	if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "none may be named") {
		t.Fatalf("WriteRow naming a step of a design with none = %v, want an invalid argument saying none may be named",
			err)
	}
}

func TestRecordsRowStepWriteRefusesStepOnContractInNoDesign(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	addRowStep(t, fx, rowStepResearch, store.StepResearch)
	encoded, err := protojson.Marshal(&v1.EpicContract{Title: "Settled", Care: "serious"})
	if err != nil {
		t.Fatalf("Marshal body: %v", err)
	}
	if err = fx.store.ProposeContract(t.Context(), rowsContract, store.ContractVersion{
		Version: 1, Repository: "/repo", Title: "Settled", Care: "serious", Body: string(encoded),
		Words: "Propose the contract", Writer: rowsSession, At: stageResearchNow().Unix(),
	}); err != nil {
		t.Fatalf("ProposeContract: %v", err)
	}

	_, err = writeRowFrom(t, fx, "", &v1.WriteRowRequest{
		Row: "title", Value: `"Changed"`, Words: "Rename it", Step: rowStepResearch,
	})
	if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "none may be named") {
		t.Fatalf("WriteRow naming a step of a contract in no design = %v, "+
			"want an invalid argument saying none may be named", err)
	}
}
