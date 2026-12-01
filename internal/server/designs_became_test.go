package server_test

import (
	"slices"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The became tests' invented design, the contract they propose into it, and the research and reproduce steps they seed.
// Their rows are written at becameServeStart and the seconds after it, a fixed clock, so no test reads the wall clock.
const (
	becameServeDesign    = "synthetic-became-design"
	becameServeContract  = "synthetic-became-contract"
	becameServeResearch  = "step-became-research"
	becameServeReproduce = "step-became-reproduce"
	becameServeStart     = int64(1_700_000_600)
)

// becameServeBody returns the body the became tests propose and write: contractTestBody's failure and requirement, with the
// additions it is given.
func becameServeBody(additions []*enginev1.EpicAddition) *enginev1.EpicContract {
	body := contractTestBody(becameServeContract, "Synthetic became contract", "serious")
	body.Additions = additions
	return body
}

// becameServeValue returns message in protobuf JSON, as a row write stores the element it names.
func becameServeValue(t *testing.T, message proto.Message) string {
	t.Helper()
	encoded, err := protojson.Marshal(message)
	if err != nil {
		t.Fatalf("Marshal row value: %v", err)
	}
	return string(encoded)
}

// proposeBecameContract proposes becameServeContract into becameServeDesign in st, with body as its first version.
func proposeBecameContract(t *testing.T, st *store.Store, body *enginev1.EpicContract) {
	t.Helper()
	proposal := contractTestVersion(t, body, 1, designSession, "Propose the contract.", becameServeStart, nil)
	if err := st.ProposeContractInDesign(t.Context(), becameServeDesign, becameServeContract, proposal); err != nil {
		t.Fatalf("ProposeContractInDesign: %v", err)
	}
}

// storeBecameRow stores one write to row of becameServeContract in st, from the design's conversation, `offset` seconds
// after becameServeStart, naming step (empty for none). The write sets the row to value, and the body it leaves is body.
func storeBecameRow(t *testing.T, st *store.Store, row, value, step string, body *enginev1.EpicContract, offset int64) {
	t.Helper()
	encoded, err := protojson.Marshal(body)
	if err != nil {
		t.Fatalf("Marshal body: %v", err)
	}
	if _, _, err = st.WriteContractRow(t.Context(), store.ContractRowChange{
		Contract: becameServeContract, Row: row, Action: store.RowActionWrite, Step: step, Session: designSession,
		At: becameServeStart + offset,
	}, func(current store.ContractBody) (store.ContractBody, error) {
		return store.ContractBody{Body: string(encoded), Decisions: current.Decisions, RowValue: value}, nil
	}); err != nil {
		t.Fatalf("WriteContractRow %s: %v", row, err)
	}
}

// becameServeGet returns the rows each step of design became as Designs.Get serves them, through the stage st serves, keyed
// by step, each row as "contract row text".
func becameServeGet(t *testing.T, st *store.Store, path, design string) map[string][]string {
	t.Helper()
	client := designsClient(t, designsAnswerHandler(t, store.NewReader(path), serveStageEngine(t, st)))
	get, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.DesignsGetRequest{Id: design}))
	if err != nil {
		t.Fatalf("Get %s: %v", design, err)
	}
	became := make(map[string][]string)
	for _, step := range get.Msg.GetStage().GetSteps() {
		lines := make([]string, 0, len(step.GetBecame()))
		for _, row := range step.GetBecame() {
			lines = append(lines, row.GetContract()+" "+row.GetRow()+" "+row.GetText())
		}
		became[step.GetStep()] = lines
	}
	return became
}

// requireBecameServed fails the test unless the rows the research and reproduce steps became, as becameServeGet gives
// them, are the ones want gives for each step.
func requireBecameServed(t *testing.T, got, want map[string][]string) {
	t.Helper()
	for _, step := range []string{becameServeResearch, becameServeReproduce} {
		if !slices.Equal(got[step], want[step]) {
			t.Fatalf("Get served step %s became %q, want %q", step, got[step], want[step])
		}
	}
}

func TestRowBecameFromStepDesignsGetServesEachStepsBecame(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedStepEndsDesign(t, st, becameServeDesign)
	seedStepEndsStep(t, st, becameServeDesign, stepEndsStep{id: becameServeResearch, kind: store.StepResearch})
	seedStepEndsStep(t, st, becameServeDesign, stepEndsStep{id: becameServeReproduce, kind: store.StepReproduce})
	body := becameServeBody(nil)
	proposeBecameContract(t, st, body)
	storeBecameRow(t, st, "F1", becameServeValue(t, body.GetFailures()[0]), becameServeResearch, body, 1)
	storeBecameRow(t, st, "R1", becameServeValue(t, body.GetRequirements()[0]), becameServeReproduce, body, 2)

	requireBecameServed(t, becameServeGet(t, st, path, becameServeDesign), map[string][]string{
		becameServeResearch:  {becameServeContract + " F1 Synthetic failure."},
		becameServeReproduce: {becameServeContract + " R1 Synthetic requirement."},
	})
}

func TestRowBecameFromStepDesignsGetKeepsKeptAdditionAndOmitsStruckRow(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedStepEndsDesign(t, st, becameServeDesign)
	seedStepEndsStep(t, st, becameServeDesign, stepEndsStep{id: becameServeResearch, kind: store.StepResearch})
	seedStepEndsStep(t, st, becameServeDesign, stepEndsStep{id: becameServeReproduce, kind: store.StepReproduce})
	additions := []*enginev1.EpicAddition{
		{Location: "internal/stage", What: "first", Why: "Needed", Cost: "None"},
		{Location: "internal/store", What: "second", Why: "Needed", Cost: "None"},
	}
	body := becameServeBody(additions)
	proposeBecameContract(t, st, body)
	storeBecameRow(t, st, "A1", becameServeValue(t, additions[0]), becameServeResearch, body, 1)
	storeBecameRow(t, st, "A2", becameServeValue(t, additions[1]), becameServeResearch, body, 2)
	storeBecameRow(t, st, "F1", becameServeValue(t, body.GetFailures()[0]), becameServeReproduce, body, 3)

	if _, _, err := st.KeepContractAddition(t.Context(), store.ContractRowChange{
		Contract: becameServeContract, Row: "A1", Action: store.RowActionKeep, Session: designSession,
		At: becameServeStart + 4,
	}, func(store.ContractBody) error { return nil }); err != nil {
		t.Fatalf("KeepContractAddition A1: %v", err)
	}
	struck := becameServeBody(additions[:1])
	if _, _, err := st.StrikeContractAddition(t.Context(), store.ContractRowChange{
		Contract: becameServeContract, Row: "A2", Action: store.RowActionStrike, Session: designSession,
		At: becameServeStart + 5,
	}, func(current store.ContractBody, _ string, _ []string) (store.ContractBody, error) {
		encoded, err := protojson.Marshal(struck)
		if err != nil {
			return store.ContractBody{}, err
		}
		return store.ContractBody{Body: string(encoded), Decisions: current.Decisions}, nil
	}); err != nil {
		t.Fatalf("StrikeContractAddition A2: %v", err)
	}

	requireBecameServed(t, becameServeGet(t, st, path, becameServeDesign), map[string][]string{
		becameServeResearch:  {becameServeContract + " A1 first"},
		becameServeReproduce: {becameServeContract + " F1 Synthetic failure."},
	})
}

func TestRowBecameFromStepContractsGetServesStepOnRowWrite(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedStepEndsDesign(t, st, becameServeDesign)
	seedStepEndsStep(t, st, becameServeDesign, stepEndsStep{id: becameServeResearch, kind: store.StepResearch})
	body := becameServeBody(nil)
	proposeBecameContract(t, st, body)
	storeBecameRow(t, st, "F1", becameServeValue(t, body.GetFailures()[0]), becameServeResearch, body, 1)
	storeBecameRow(t, st, "R1", becameServeValue(t, body.GetRequirements()[0]), "", body, 2)
	client := contractsClient(t, contractsHandler(t, store.NewReader(path), nil))

	got, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.ContractsGetRequest{Id: becameServeContract}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	rows := got.Msg.GetRows()
	if len(rows) != 2 || rows[0].GetRow() != "F1" || rows[0].GetStep() != becameServeResearch ||
		rows[1].GetRow() != "R1" || rows[1].GetStep() != "" {
		t.Fatalf("rows = %v, want F1 from step %s and R1 from no step", rows, becameServeResearch)
	}
}

func TestRowBecameFromStepDesignsGetServesRowsBodyHeldBeforeWrites(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedStepEndsDesign(t, st, becameServeDesign)
	seedStepEndsStep(t, st, becameServeDesign, stepEndsStep{id: becameServeResearch, kind: store.StepResearch})
	seedStepEndsStep(t, st, becameServeDesign, stepEndsStep{id: becameServeReproduce, kind: store.StepReproduce})
	additions := []*enginev1.EpicAddition{
		{Location: "internal/stage", What: "first", Why: "Needed", Cost: "None"},
		{Location: "internal/store", What: "second", Why: "Needed", Cost: "None"},
	}
	proposeBecameContract(t, st, becameServeBody(additions))
	grown := append(slices.Clone(additions), &enginev1.EpicAddition{
		Location: "internal/server", What: "third", Why: "Needed", Cost: "None",
	})
	storeBecameRow(t, st, "A3", becameServeValue(t, grown[2]), becameServeResearch, becameServeBody(grown), 1)

	requireBecameServed(t, becameServeGet(t, st, path, becameServeDesign), map[string][]string{
		becameServeResearch: {becameServeContract + " A3 third"},
	})
}
