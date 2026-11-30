package stage

import (
	"reflect"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// explainContract is the contract of stageDesign the question-options tests concern.
const explainContract = "contract-one"

// explainReason is the reason the question-options tests give the recommendation.
const explainReason = "The scout answers the question the steps leave open."

// explainChoices returns the choices the question-options tests ask between, as a fresh slice.
func explainChoices() []*v1.StageOption {
	return []*v1.StageOption{
		{Label: "Keep the scout", Description: "The scout reads the store for each answer."},
		{Label: "Drop the scout", Description: "The steps read the store directly."},
	}
}

// explainConcerns returns the contract rows the question-options tests say the question concerns, as a fresh slice.
func explainConcerns() []*v1.StageRowRef {
	return []*v1.StageRowRef{{Contract: explainContract, Row: "R1"}}
}

// proposeExplainContract proposes explainContract in stageDesign through the store of fx.
func proposeExplainContract(t *testing.T, fx stageResearchFixture) {
	t.Helper()
	if err := fx.store.ProposeContractInDesign(t.Context(), stageDesign, explainContract, store.ContractVersion{
		Version: 1, Repository: "/repo", Title: "Contract one", Care: "serious", Body: `{"id":"contract-one"}`,
		Words: "words", Writer: "conversation-one", At: stageResearchNow().Unix(),
	}); err != nil {
		t.Fatalf("ProposeContractInDesign: %v", err)
	}
}

// askExplained asks a question of stageDesign through the service of fx with the request req, and returns the question
// Ask replies with. It fails the test when Ask refuses the request.
func askExplained(t *testing.T, fx stageResearchFixture, req *v1.AskRequest) *v1.StageQuestion {
	t.Helper()
	reply, err := fx.service.Ask(t.Context(), connect.NewRequest(req))
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	return reply.Msg.GetQuestion()
}

func TestStageQuestionOptionsExplainAskStoresChoicesReasonAndConcerns(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	proposeExplainContract(t, fx)
	got := askExplained(t, fx, &v1.AskRequest{
		Design: stageDesign, Contract: explainContract, Text: questionText, Choices: explainChoices(),
		Recommendation: questionRecommendation, Reason: explainReason, Concerns: explainConcerns(),
	})
	want := &v1.StageQuestion{
		Id: 1, Contract: explainContract, Text: questionText, Options: questionOptions(),
		Choices: explainChoices(), Recommendation: questionRecommendation, Reason: explainReason,
		Concerns: explainConcerns(), Asked: stageResearchNow().Unix(),
	}
	if !proto.Equal(got, want) {
		t.Fatalf("Ask = %v, want %v", got, want)
	}

	stored := storedQuestions(t, fx)
	if len(stored) != 1 || !reflect.DeepEqual(stored[0].Options, questionOptions()) ||
		!reflect.DeepEqual(stored[0].Choices, []store.QuestionChoice{
			{Label: "Keep the scout", Description: "The scout reads the store for each answer."},
			{Label: "Drop the scout", Description: "The steps read the store directly."},
		}) || stored[0].Reason != explainReason ||
		!reflect.DeepEqual(stored[0].Concerns, []store.QuestionRow{{Contract: explainContract, Row: "R1"}}) {
		t.Fatalf("stored questions = %+v, want one question with its choices, reason and concerns", stored)
	}

	reply, err := fx.service.GetStage(t.Context(), connect.NewRequest(&v1.GetStageRequest{Design: stageDesign}))
	if err != nil {
		t.Fatalf("GetStage: %v", err)
	}
	questions := reply.Msg.GetStage().GetQuestions()
	if len(questions) != 1 || !proto.Equal(questions[0], want) {
		t.Fatalf("GetStage questions = %v, want the question %v", questions, want)
	}
}

func TestStageQuestionOptionsExplainBareOptionsStoreAndServeWithoutChoices(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	want := &v1.StageQuestion{
		Id: 1, Text: questionText, Options: questionOptions(), Recommendation: questionRecommendation,
		Asked: stageResearchNow().Unix(),
	}
	if got := askQuestion(t, fx); !proto.Equal(got, want) {
		t.Fatalf("Ask = %v, want %v", got, want)
	}

	stored := storedQuestions(t, fx)
	if len(stored) != 1 || !reflect.DeepEqual(stored[0].Options, questionOptions()) || len(stored[0].Choices) != 0 ||
		stored[0].Reason != "" || len(stored[0].Concerns) != 0 {
		t.Fatalf(
			"stored questions = %+v, want one question with its options and no choices, reason or concerns",
			stored,
		)
	}

	reply, err := fx.service.GetStage(t.Context(), connect.NewRequest(&v1.GetStageRequest{Design: stageDesign}))
	if err != nil {
		t.Fatalf("GetStage: %v", err)
	}
	questions := reply.Msg.GetStage().GetQuestions()
	if len(questions) != 1 || !proto.Equal(questions[0], want) {
		t.Fatalf("GetStage questions = %v, want the question %v", questions, want)
	}
}

func TestStageQuestionOptionsExplainRefusesInvalidAsks(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		mutate func(*v1.AskRequest)
	}{
		{name: "options and choices", mutate: func(req *v1.AskRequest) {
			req.Options = questionOptions()
		}},
		{name: "neither options nor choices", mutate: func(req *v1.AskRequest) {
			req.Choices = nil
		}},
		{name: "blank choice label", mutate: func(req *v1.AskRequest) {
			req.Choices[1].Label = " "
		}},
		{name: "recommendation not a choice label", mutate: func(req *v1.AskRequest) {
			req.Recommendation = "Maybe"
		}},
		{name: "concern contract not of the design", mutate: func(req *v1.AskRequest) {
			req.Concerns = []*v1.StageRowRef{{Contract: "contract-missing", Row: "R1"}}
		}},
		{name: "concern with no contract", mutate: func(req *v1.AskRequest) {
			req.Concerns = []*v1.StageRowRef{{Row: "R1"}}
		}},
		{name: "concern with blank row", mutate: func(req *v1.AskRequest) {
			req.Concerns = []*v1.StageRowRef{{Contract: explainContract, Row: " "}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fx := newStageResearchFixture(t)
			proposeExplainContract(t, fx)
			req := &v1.AskRequest{
				Design: stageDesign, Text: questionText, Choices: explainChoices(),
				Recommendation: questionRecommendation, Reason: explainReason,
			}
			tc.mutate(req)
			_, err := fx.service.Ask(t.Context(), connect.NewRequest(req))
			if code := connect.CodeOf(err); code != connect.CodeInvalidArgument {
				t.Fatalf("Ask code = %v, want %v (err %v)", code, connect.CodeInvalidArgument, err)
			}
			if stored := storedQuestions(t, fx); len(stored) != 0 {
				t.Fatalf("stored questions = %+v, want none after a refused Ask", stored)
			}
		})
	}
}
