package server_test

import (
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// explainQuestionText is the question the question-options server test asks of designTwoID.
const explainQuestionText = "Should the first contract keep its rows?"

// TestDesignsGetQuestionOptionsExplainServesChoicesReasonAndConcerns checks that Designs.Get serves a question asked
// with choices, the reason for its recommendation and the contract rows it concerns: each choice with its description,
// and each row by its contract id and row id.
func TestDesignsGetQuestionOptionsExplainServesChoicesReasonAndConcerns(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedDesignOfTwo(t, st)
	stages := serveStageEngine(t, st)
	if _, err := stages.Ask(t.Context(), connect.NewRequest(&enginev1.AskRequest{
		Design: designTwoID, Contract: designFirstID, Text: explainQuestionText,
		Choices: []*enginev1.StageOption{
			{Label: "Keep the rows", Description: "The first contract keeps every row it has."},
			{Label: "Drop the rows", Description: "The first contract keeps its summary only."},
		},
		Recommendation: "Keep the rows",
		Reason:         "Both contracts read the rows.",
		Concerns: []*enginev1.StageRowRef{
			{Contract: designFirstID, Row: "R1"},
			{Contract: designSecondID, Row: "P1"},
		},
	})); err != nil {
		t.Fatalf("Ask: %v", err)
	}
	client := designsClient(t, designsAnswerHandler(t, store.NewReader(path), stages))

	get, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.DesignsGetRequest{Id: designTwoID}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	want := &orreryv1.DesignStage{Questions: []*orreryv1.DesignQuestion{{
		Id: 1, Contract: designFirstID, Text: explainQuestionText,
		Options:        []string{"Keep the rows", "Drop the rows"},
		Recommendation: "Keep the rows", Asked: designAnswerTime,
		Choices: []*orreryv1.DesignOption{
			{Label: "Keep the rows", Description: "The first contract keeps every row it has."},
			{Label: "Drop the rows", Description: "The first contract keeps its summary only."},
		},
		Reason: "Both contracts read the rows.",
		Concerns: []*orreryv1.DesignRowRef{
			{Contract: designFirstID, Row: "R1"},
			{Contract: designSecondID, Row: "P1"},
		},
	}}}
	if !proto.Equal(get.Msg.GetStage(), want) {
		t.Fatalf("Get stage = %v, want %v", get.Msg.GetStage(), want)
	}
}
