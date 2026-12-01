package stage

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// rowBecameSecond is a second contract of stageDesign the became tests write a draft of, beside rowsContract.
const rowBecameSecond = "contract-second"

// rowBecameSetup returns the Stage fixture the became tests run in: the design's conversation, and a research and a
// reproduce step of stageDesign for rows to name.
func rowBecameSetup(t *testing.T) stageResearchFixture {
	t.Helper()
	fx := newStageResearchFixture(t)
	seedRowsSession(t, fx)
	rowBecameAddStep(t, fx, rowStepResearch, store.StepResearch)
	rowBecameAddStep(t, fx, rowStepReproduce, store.StepReproduce)
	return fx
}

// rowBecameAddStep stores step, of kind, against stageDesign in the store of fx, with the step's own row as a started
// step has, so that GetStage can read it.
func rowBecameAddStep(t *testing.T, fx stageResearchFixture, step, kind string) {
	t.Helper()
	ops := []store.EngineOp{store.StepAdd{
		ID: step, Agent: "synthetic-agent", Prompt: "work the packet", Workspace: "/repo", ReadOnly: true,
		DoneValue: "done",
	}}
	if err := fx.store.ApplyEngine(t.Context(), ops, stageResearchNow()); err != nil {
		t.Fatalf("ApplyEngine add %s: %v", step, err)
	}
	addRowStep(t, fx, step, kind)
}

// rowBecameFailure returns the value of a failure row with text, as a row write takes it.
func rowBecameFailure(text string) string {
	return fmt.Sprintf(`{"text":%q,"rating":"serious","response":"prevent"}`, text)
}

// rowBecameRequirement returns the value of a requirement row with text, as a row write takes it.
func rowBecameRequirement(text string) string {
	return fmt.Sprintf(`{"text":%q,"evidence":"Test passes","kind":"test"}`, text)
}

// rowBecameWrite writes row of rowsContract from the design's conversation, naming step, which is "" for none, with value.
func rowBecameWrite(t *testing.T, fx stageResearchFixture, row, value, step string) {
	t.Helper()
	mustWriteRow(t, fx, &v1.WriteRowRequest{
		Row: row, Value: value, Words: "Write " + row, Step: step, Maker: conversationMaker(),
	})
}

// rowBecameBody returns the body the became tests propose: a title, a level of care and an intent, and no rows.
func rowBecameBody() *v1.EpicContract {
	return &v1.EpicContract{Title: "Contract one", Care: "serious", Intent: "Synthetic intent."}
}

// rowBecameLines returns each row a step became as "contract row text", in the order given.
func rowBecameLines(rows []*v1.StageStepBecame) []string {
	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		lines = append(lines, row.GetContract()+" "+row.GetRow()+" "+row.GetText())
	}
	return lines
}

// requireRowBecame fails the test unless the rows the research and reproduce steps of stageDesign became, as GetStage
// reports them, are the ones want gives for each step. A step want names nothing for became none.
func requireRowBecame(t *testing.T, fx stageResearchFixture, want map[string][]string) {
	t.Helper()
	became := make(map[string][]string)
	for _, step := range stageSteps(t, fx.service) {
		became[step.GetStep()] = rowBecameLines(step.GetBecame())
	}
	for _, step := range []string{rowStepResearch, rowStepReproduce} {
		if !slices.Equal(became[step], want[step]) {
			t.Fatalf("step %s became %q, want %q", step, became[step], want[step])
		}
	}
}

func TestRowBecameFromStepWriteStoresStepAndReplies(t *testing.T) {
	t.Parallel()
	fx := rowBecameSetup(t)

	failure, err := writeRowFrom(t, fx, rowsSession, &v1.WriteRowRequest{
		Row: "F1", Value: rowBecameFailure("First"), Words: "First failure", Step: rowStepResearch,
		Maker: conversationMaker(),
	})
	if err != nil {
		t.Fatalf("WriteRow F1 naming a research step: %v", err)
	}
	requirement, err := writeRowFrom(t, fx, rowsSession, &v1.WriteRowRequest{
		Row: "R1", Value: rowBecameRequirement("First requirement"), Words: "First requirement",
		Step: rowStepReproduce, Maker: conversationMaker(),
	})
	if err != nil {
		t.Fatalf("WriteRow R1 naming a reproduce step: %v", err)
	}
	if failure.GetStep() != rowStepResearch || requirement.GetStep() != rowStepReproduce {
		t.Fatalf("replies name steps %q and %q, want %q and %q",
			failure.GetStep(), requirement.GetStep(), rowStepResearch, rowStepReproduce)
	}

	writes := rowWritesOf(t, fx)
	if len(writes) != 2 || writes[0].Step != rowStepResearch || writes[1].Step != rowStepReproduce {
		t.Fatalf("stored writes = %+v, want F1 from %s and R1 from %s", writes, rowStepResearch, rowStepReproduce)
	}
}

func TestRowBecameFromStepWriteRefusesStepsOutsideResearchAndReproduce(t *testing.T) {
	t.Parallel()
	fx := rowBecameSetup(t)
	rowBecameAddStep(t, fx, rowStepDiscovery, store.StepDiscovery)

	for _, step := range []string{rowStepDiscovery, "step-missing-one"} {
		_, err := writeRowFrom(t, fx, rowsSession, &v1.WriteRowRequest{
			Row: "R1", Value: rowBecameRequirement("Refused"), Words: "Refused", Step: step, Maker: conversationMaker(),
		})
		requireRefusal(t, "WriteRow naming "+step, err, connect.CodeInvalidArgument,
			"may be named", rowStepResearch, rowStepReproduce)
	}
	if _, err := fx.store.ContractDraft(t.Context(), rowsContract); !errors.Is(err, store.ErrNoDraft) {
		t.Fatalf("refused writes left a draft: %v", err)
	}
}

func TestRowBecameFromStepNewerWriteMovesRowToItsStep(t *testing.T) {
	t.Parallel()
	fx := rowBecameSetup(t)

	rowBecameWrite(t, fx, "F1", rowBecameFailure("First"), rowStepResearch)
	requireRowBecame(t, fx, map[string][]string{rowStepResearch: {"contract-rows F1 First"}})

	rowBecameWrite(t, fx, "F1", rowBecameFailure("Second"), rowStepReproduce)
	requireRowBecame(t, fx, map[string][]string{rowStepReproduce: {"contract-rows F1 Second"}})

	rowBecameWrite(t, fx, "F1", rowBecameFailure("Third"), "")
	requireRowBecame(t, fx, nil)
}

func TestRowBecameFromStepKeepAndStrikeLeaveRowStep(t *testing.T) {
	t.Parallel()
	fx := rowBecameSetup(t)
	proposeRowsContract(t, fx, rowBecameBody())
	rowBecameWrite(t, fx, "A1", additionValue("first"), rowStepResearch)
	rowBecameWrite(t, fx, "A2", additionValue("second"), rowStepReproduce)

	if _, err := keepFrom(t, fx, &v1.KeepRequest{
		Contract: rowsContract, Addition: "A1", Words: "Keep the first", Maker: conversationMaker(),
	}); err != nil {
		t.Fatalf("Keep A1: %v", err)
	}
	if _, err := strikeFrom(t, fx, &v1.StrikeRequest{
		Contract: rowsContract, Addition: "A2", Words: "Strike the second", Maker: conversationMaker(),
	}); err != nil {
		t.Fatalf("Strike A2: %v", err)
	}
	requireRowBecame(t, fx, map[string][]string{rowStepResearch: {"contract-rows A1 first"}})
}

func TestRowBecameFromStepStrikeMovesLaterAdditionDown(t *testing.T) {
	t.Parallel()
	fx := rowBecameSetup(t)
	proposeRowsContract(t, fx, rowBecameBody())
	rowBecameWrite(t, fx, "A1", additionValue("first"), rowStepResearch)
	rowBecameWrite(t, fx, "A2", additionValue("second"), rowStepReproduce)

	if _, err := strikeFrom(t, fx, &v1.StrikeRequest{
		Contract: rowsContract, Addition: "A1", Words: "Strike the first", Maker: conversationMaker(),
	}); err != nil {
		t.Fatalf("Strike A1: %v", err)
	}
	requireRowBecame(t, fx, map[string][]string{rowStepReproduce: {"contract-rows A1 second"}})
}

func TestRowBecameFromStepRemoveMovesLaterAdditionDown(t *testing.T) {
	t.Parallel()
	fx := rowBecameSetup(t)
	proposeRowsContract(t, fx, rowBecameBody())
	rowBecameWrite(t, fx, "A1", additionValue("first"), rowStepResearch)
	rowBecameWrite(t, fx, "A2", additionValue("second"), rowStepReproduce)

	mustWriteRow(t, fx, &v1.WriteRowRequest{
		Row: "A1", Remove: true, Words: "Remove the first", Maker: conversationMaker(),
	})
	requireRowBecame(t, fx, map[string][]string{rowStepReproduce: {"contract-rows A1 second"}})
}

func TestRowBecameFromStepStrikeRemovesDependentsInListOrder(t *testing.T) {
	t.Parallel()
	fx := rowBecameSetup(t)
	proposeRowsContract(t, fx, rowBecameBody())
	rowBecameWrite(t, fx, "A1", additionValue("first"), rowStepResearch)
	mustWriteRow(t, fx, &v1.WriteRowRequest{
		Row: "A2", Value: additionValue("second"), Words: "Second depends on first", Depends: "A1",
		Step: rowStepReproduce, Maker: conversationMaker(),
	})
	rowBecameWrite(t, fx, "A3", additionValue("third"), rowStepResearch)

	if _, err := strikeFrom(t, fx, &v1.StrikeRequest{
		Contract: rowsContract, Addition: "A1", Words: "Strike the first", Maker: conversationMaker(),
	}); err != nil {
		t.Fatalf("Strike A1: %v", err)
	}
	requireRowBecame(t, fx, map[string][]string{rowStepResearch: {"contract-rows A1 third"}})
}

func TestRowBecameFromStepVersionRewritingOrRemovingRowDropsIt(t *testing.T) {
	t.Parallel()
	fx := rowBecameSetup(t)
	rowBecameWrite(t, fx, "F1", rowBecameFailure("Draft failure"), rowStepResearch)
	rowBecameWrite(t, fx, "R1", rowBecameRequirement("Draft requirement"), rowStepResearch)
	proposed := rowBecameBody()
	proposed.Failures = []*v1.EpicFailure{{Id: "F1", Text: "Draft failure", Rating: "serious", Response: "prevent"}}
	proposed.Requirements = []*v1.EpicRequirement{{
		Id: "R1", Text: "Draft requirement", Evidence: "Test passes", Kind: "test",
	}}
	proposeRowsContract(t, fx, proposed)
	requireRowBecame(t, fx, map[string][]string{rowStepResearch: {
		"contract-rows F1 Draft failure", "contract-rows R1 Draft requirement",
	}})

	revised := rowBecameBody()
	revised.Failures = []*v1.EpicFailure{{Id: "F1", Text: "Revised failure", Rating: "serious", Response: "prevent"}}
	encoded, err := protojson.Marshal(revised)
	if err != nil {
		t.Fatalf("Marshal revised body: %v", err)
	}
	if err = fx.store.ReviseContract(t.Context(), rowsContract, store.ContractVersion{
		Version: 2, Repository: "/repo", Title: revised.GetTitle(), Care: revised.GetCare(), Body: string(encoded),
		Words: "Revise the contract", Writer: rowsSession, At: stageResearchNow().Unix(),
	}); err != nil {
		t.Fatalf("ReviseContract: %v", err)
	}
	requireRowBecame(t, fx, nil)
}

func TestRowBecameFromStepRowsOfEveryContractOfDesign(t *testing.T) {
	t.Parallel()
	fx := rowBecameSetup(t)
	rowBecameWrite(t, fx, "F1", rowBecameFailure("First"), rowStepResearch)
	mustWriteRow(t, fx, &v1.WriteRowRequest{
		Contract: rowBecameSecond, Row: "F1", Value: rowBecameFailure("Second"), Words: "Second contract's failure",
		Step: rowStepResearch, Maker: conversationMaker(),
	})
	requireRowBecame(t, fx, map[string][]string{rowStepResearch: {
		"contract-rows F1 First", "contract-second F1 Second",
	}})
}

func TestRowBecameFromStepGetStageListsRowsInWriteOrder(t *testing.T) {
	t.Parallel()
	fx := rowBecameSetup(t)
	rowBecameWrite(t, fx, "R1", rowBecameRequirement("Requirement"), rowStepResearch)
	rowBecameWrite(t, fx, "F1", rowBecameFailure("Failure"), rowStepResearch)
	rowBecameWrite(t, fx, "F2", rowBecameFailure("Second failure"), rowStepReproduce)
	rowBecameWrite(t, fx, "F3", rowBecameFailure("Third failure"), rowStepResearch)

	requireRowBecame(t, fx, map[string][]string{
		rowStepResearch: {
			"contract-rows R1 Requirement", "contract-rows F1 Failure", "contract-rows F3 Third failure",
		},
		rowStepReproduce: {"contract-rows F2 Second failure"},
	})
}

// rowBecameAdditions returns the additions of rowsContract whose whats are given, in order, as a body holds them.
func rowBecameAdditions(whats ...string) []*v1.EpicAddition {
	additions := make([]*v1.EpicAddition, 0, len(whats))
	for _, what := range whats {
		additions = append(additions, &v1.EpicAddition{
			Location: "internal/stage", What: what, Why: "Needed", Cost: "None",
		})
	}
	return additions
}

// rowBecameBodyWith returns the body the became tests propose, with the additions whats name in it.
func rowBecameBodyWith(whats ...string) *v1.EpicContract {
	body := rowBecameBody()
	body.Additions = rowBecameAdditions(whats...)
	return body
}

// rowBecameDraft stores a draft of rowsContract under stageDesign in the store of fx, with body as its body, the way a
// maker's draft of a contract that already holds rows is stored.
func rowBecameDraft(t *testing.T, fx stageResearchFixture, body *v1.EpicContract) {
	t.Helper()
	encoded, err := protojson.Marshal(body)
	if err != nil {
		t.Fatalf("Marshal draft body: %v", err)
	}
	if err = fx.store.DraftContract(t.Context(), store.ContractDraft{
		ID: rowsContract, Design: stageDesign, Repository: "/repo", Title: body.GetTitle(), Body: string(encoded),
		Words: "Draft the contract", Writer: rowsSession, Created: stageResearchNow(),
	}); err != nil {
		t.Fatalf("DraftContract: %v", err)
	}
}

func TestRowBecameFromStepAppendAfterHeldAdditionsNamesItsPosition(t *testing.T) {
	t.Parallel()
	fx := rowBecameSetup(t)
	proposeRowsContract(t, fx, rowBecameBodyWith("first", "second"))

	rowBecameWrite(t, fx, "A3", additionValue("third"), rowStepResearch)
	requireRowBecame(t, fx, map[string][]string{rowStepResearch: {"contract-rows A3 third"}})
}

func TestRowBecameFromStepSetOverHeldAdditionNamesItsStep(t *testing.T) {
	t.Parallel()
	fx := rowBecameSetup(t)
	proposeRowsContract(t, fx, rowBecameBodyWith("first", "second"))

	rowBecameWrite(t, fx, "A2", additionValue("second again"), rowStepReproduce)
	requireRowBecame(t, fx, map[string][]string{rowStepReproduce: {"contract-rows A2 second again"}})
}

func TestRowBecameFromStepRemoveOfHeldAdditionMovesLaterRowDown(t *testing.T) {
	t.Parallel()
	fx := rowBecameSetup(t)
	proposeRowsContract(t, fx, rowBecameBodyWith("first", "second"))

	mustWriteRow(t, fx, &v1.WriteRowRequest{
		Row: "A1", Remove: true, Words: "Remove the first", Maker: conversationMaker(),
	})
	rowBecameWrite(t, fx, "A2", additionValue("third"), rowStepReproduce)
	requireRowBecame(t, fx, map[string][]string{rowStepReproduce: {"contract-rows A2 third"}})
}

func TestRowBecameFromStepDraftWritesOverHeldBodyKeepTheirPositions(t *testing.T) {
	t.Parallel()
	fx := rowBecameSetup(t)
	rowBecameDraft(t, fx, rowBecameBodyWith("first", "second"))

	rowBecameWrite(t, fx, "A3", additionValue("third"), rowStepResearch)
	requireRowBecame(t, fx, map[string][]string{rowStepResearch: {"contract-rows A3 third"}})
}

func TestRowBecameFromStepProposalKeepsDraftRowAtItsPosition(t *testing.T) {
	t.Parallel()
	fx := rowBecameSetup(t)
	rowBecameDraft(t, fx, rowBecameBodyWith("first", "second"))
	rowBecameWrite(t, fx, "A3", additionValue("third"), rowStepResearch)

	proposeRowsContract(t, fx, rowBecameBodyWith("first", "second", "third"))
	requireRowBecame(t, fx, map[string][]string{rowStepResearch: {"contract-rows A3 third"}})
}

func TestRowBecameFromStepRevisionKeepingRowAtItsPositionListsIt(t *testing.T) {
	t.Parallel()
	fx := rowBecameSetup(t)
	proposeRowsContract(t, fx, rowBecameBodyWith("first", "second"))
	rowBecameWrite(t, fx, "A3", additionValue("third"), rowStepResearch)

	revised := rowBecameBodyWith("first", "second", "third")
	encoded, err := protojson.Marshal(revised)
	if err != nil {
		t.Fatalf("Marshal revised body: %v", err)
	}
	if err = fx.store.ReviseContract(t.Context(), rowsContract, store.ContractVersion{
		Version: 2, Repository: "/repo", Title: revised.GetTitle(), Care: revised.GetCare(), Body: string(encoded),
		Words: "Revise the contract", Writer: rowsSession, At: stageResearchNow().Unix(),
	}); err != nil {
		t.Fatalf("ReviseContract: %v", err)
	}
	requireRowBecame(t, fx, map[string][]string{rowStepResearch: {"contract-rows A3 third"}})
}

func TestRowBecameFromStepRevisionMovingRowDropsIt(t *testing.T) {
	t.Parallel()
	fx := rowBecameSetup(t)
	proposeRowsContract(t, fx, rowBecameBodyWith("first", "second"))
	rowBecameWrite(t, fx, "A3", additionValue("third"), rowStepResearch)

	revised := rowBecameBodyWith("third", "first", "second")
	encoded, err := protojson.Marshal(revised)
	if err != nil {
		t.Fatalf("Marshal revised body: %v", err)
	}
	if err = fx.store.ReviseContract(t.Context(), rowsContract, store.ContractVersion{
		Version: 2, Repository: "/repo", Title: revised.GetTitle(), Care: revised.GetCare(), Body: string(encoded),
		Words: "Revise the contract", Writer: rowsSession, At: stageResearchNow().Unix(),
	}); err != nil {
		t.Fatalf("ReviseContract: %v", err)
	}
	requireRowBecame(t, fx, nil)
}
