package stage

import (
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// reasonedMakerReason is the reason a conversation gives in the reasoned maker tests, which give no delegation.
const reasonedMakerReason = "The owner left it to the conversation."

// reasonedMakerDelegation is the delegation the reasoned maker tests give where one is given.
const reasonedMakerDelegation = "Decide it yourself."

// reasonedMakerOf returns the maker of a conversation that gives reason and no delegation.
func reasonedMakerOf(reason string) *v1.StageMaker {
	return &v1.StageMaker{Kind: store.StageMakerConversation, Reason: reason}
}

// reasonedCall is one call a conversation makes for the owner with its maker. setup stores what the call needs, call
// makes it with maker and returns its error, and stored returns the kind, reason and delegation of the maker the call
// stored.
type reasonedCall struct {
	name   string
	setup  func(t *testing.T, fx stageResearchFixture)
	call   func(t *testing.T, fx stageResearchFixture, maker *v1.StageMaker) error
	stored func(t *testing.T, fx stageResearchFixture) (kind, reason, delegation string)
}

// reasonedCalls returns the calls the reasoned maker tests make: design_answer, design_dispose, design_choose, a
// contract row write, a keep and a strike.
func reasonedCalls() []reasonedCall {
	return []reasonedCall{
		{
			name: "design_answer",
			setup: func(t *testing.T, fx stageResearchFixture) {
				t.Helper()
				seedQuestionSession(t, fx)
				askQuestion(t, fx)
			},
			call: func(t *testing.T, fx stageResearchFixture, maker *v1.StageMaker) error {
				t.Helper()
				_, err := answer(t, fx, questionSession, &v1.StageAnswerRequest{
					Question: 1, Answer: questionRecommendation, Maker: maker,
				})
				return err
			},
			stored: func(t *testing.T, fx stageResearchFixture) (string, string, string) {
				t.Helper()
				questions := storedQuestions(t, fx)
				if len(questions) != 1 {
					t.Fatalf("stored questions = %+v, want the one answered question", questions)
				}
				return questions[0].Maker.Kind, questions[0].Maker.Reason, questions[0].Maker.Delegation
			},
		},
		{
			name: "design_dispose",
			setup: func(t *testing.T, fx stageResearchFixture) {
				t.Helper()
				seedQuestionSession(t, fx)
				seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, ledgerDiscoveryReturn(t))
			},
			call: func(t *testing.T, fx stageResearchFixture, maker *v1.StageMaker) error {
				t.Helper()
				_, err := disposeLedger(t, fx, questionSession, &v1.DisposeRequest{
					Item: "S1", Disposition: store.DispositionAdopted, Maker: maker,
				})
				return err
			},
			stored: func(t *testing.T, fx stageResearchFixture) (string, string, string) {
				t.Helper()
				dispositions, err := fx.store.DesignDispositions(t.Context(), stageDesign)
				if err != nil {
					t.Fatalf("DesignDispositions: %v", err)
				}
				if len(dispositions) != 1 {
					t.Fatalf("stored dispositions = %+v, want the one disposition", dispositions)
				}
				return dispositions[0].Maker.Kind, dispositions[0].Maker.Reason, dispositions[0].Maker.Delegation
			},
		},
		{
			name: "design_choose",
			setup: func(t *testing.T, fx stageResearchFixture) {
				t.Helper()
				seedApproachConversation(t, fx)
				recordApproach(t, fx, approachRequestOf(approachKeep, false))
				recordApproach(t, fx, approachRequestOf(approachDrop, true))
			},
			call: func(t *testing.T, fx stageResearchFixture, maker *v1.StageMaker) error {
				t.Helper()
				_, err := chooseApproach(t, fx, &v1.ChooseRequest{
					Design: stageDesign, Approach: 2, Words: approachDrop, Maker: maker,
				})
				return err
			},
			stored: func(t *testing.T, fx stageResearchFixture) (string, string, string) {
				t.Helper()
				choice, err := fx.store.DesignApproachChoice(t.Context(), stageDesign)
				if err != nil {
					t.Fatalf("DesignApproachChoice: %v", err)
				}
				return choice.Maker, choice.MakerReason, choice.Delegation
			},
		},
		{
			name: "contract row write",
			setup: func(t *testing.T, fx stageResearchFixture) {
				t.Helper()
				seedRowsSession(t, fx)
			},
			call: func(t *testing.T, fx stageResearchFixture, maker *v1.StageMaker) error {
				t.Helper()
				_, err := writeRowFrom(t, fx, rowsSession, &v1.WriteRowRequest{
					Row: "title", Value: `"Draft"`, Words: "Title the draft", Maker: maker,
				})
				return err
			},
			stored: func(t *testing.T, fx stageResearchFixture) (string, string, string) {
				t.Helper()
				writes := rowWritesOf(t, fx)
				if len(writes) != 1 {
					t.Fatalf("row writes = %+v, want the one write", writes)
				}
				return writes[0].Maker, writes[0].MakerReason, writes[0].Delegation
			},
		},
		{
			name: "keep",
			setup: func(t *testing.T, fx stageResearchFixture) {
				t.Helper()
				seedRowsSession(t, fx)
				keepStrikeProposal(t, fx)
			},
			call: func(t *testing.T, fx stageResearchFixture, maker *v1.StageMaker) error {
				t.Helper()
				_, err := keepFrom(t, fx, &v1.KeepRequest{
					Contract: rowsContract, Addition: "A1", Words: "Keep the first", Maker: maker,
				})
				return err
			},
			stored: func(t *testing.T, fx stageResearchFixture) (string, string, string) {
				t.Helper()
				writes := rowWritesOf(t, fx)
				if len(writes) != 1 {
					t.Fatalf("row writes = %+v, want the one keep", writes)
				}
				return writes[0].Maker, writes[0].MakerReason, writes[0].Delegation
			},
		},
		{
			name: "strike",
			setup: func(t *testing.T, fx stageResearchFixture) {
				t.Helper()
				seedRowsSession(t, fx)
				keepStrikeProposal(t, fx)
			},
			call: func(t *testing.T, fx stageResearchFixture, maker *v1.StageMaker) error {
				t.Helper()
				_, err := strikeFrom(t, fx, &v1.StrikeRequest{
					Contract: rowsContract, Addition: "A2", Words: "Strike the second", Maker: maker,
				})
				return err
			},
			stored: func(t *testing.T, fx stageResearchFixture) (string, string, string) {
				t.Helper()
				writes := rowWritesOf(t, fx)
				if len(writes) != 1 {
					t.Fatalf("row writes = %+v, want the one strike", writes)
				}
				return writes[0].Maker, writes[0].MakerReason, writes[0].Delegation
			},
		},
	}
}

// requireReasonedRecord fails the test unless the stored maker of what is a conversation that gives reason and no
// delegation.
func requireReasonedRecord(t *testing.T, what, kind, reason, delegation string) {
	t.Helper()
	if kind != store.StageMakerConversation || reason != reasonedMakerReason || delegation != "" {
		t.Fatalf("stored %s maker = %q with reason %q and delegation %q, want a conversation with its reason and none",
			what, kind, reason, delegation)
	}
}

// TestReasonedMakerNoDelegation checks that a conversation maker needs only its reason: each call a conversation makes
// with a reason and no delegation goes through and stores no delegation, a delegation that is given is stored and
// shown, and a blank reason is refused naming the reason.
func TestReasonedMakerNoDelegation(t *testing.T) {
	t.Parallel()
	calls := reasonedCalls()

	t.Run("goes through with no delegation stored", func(t *testing.T) {
		t.Parallel()
		for _, c := range calls {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				fx := newStageResearchFixture(t)
				c.setup(t, fx)
				if err := c.call(t, fx, reasonedMakerOf(reasonedMakerReason)); err != nil {
					t.Fatalf("%s with a reason and no delegation: %v", c.name, err)
				}
				kind, reason, delegation := c.stored(t, fx)
				requireReasonedRecord(t, c.name, kind, reason, delegation)
			})
		}
	})

	t.Run("delegation given is stored and shown", func(t *testing.T) {
		t.Parallel()
		fx := newStageResearchFixture(t)
		seedQuestionSession(t, fx)
		askQuestion(t, fx)
		maker := &v1.StageMaker{
			Kind: store.StageMakerConversation, Reason: reasonedMakerReason, Delegation: reasonedMakerDelegation,
		}
		got, err := answer(t, fx, questionSession, &v1.StageAnswerRequest{
			Question: 1, Answer: questionRecommendation, Maker: maker,
		})
		if err != nil {
			t.Fatalf("Answer with a delegation: %v", err)
		}
		if !proto.Equal(got.GetMaker(), maker) {
			t.Fatalf("Answer maker = %v, want %v", got.GetMaker(), maker)
		}
		stored := storedQuestions(t, fx)
		if len(stored) != 1 || stored[0].Maker.Delegation != reasonedMakerDelegation {
			t.Fatalf("stored questions = %+v, want the delegation stored", stored)
		}
	})

	t.Run("blank reason refused naming reason", func(t *testing.T) {
		t.Parallel()
		for _, c := range calls {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				fx := newStageResearchFixture(t)
				c.setup(t, fx)
				err := c.call(t, fx, reasonedMakerOf("  "))
				requireRefusal(t, c.name+" with a blank reason", err, connect.CodeInvalidArgument, "reason")
			})
		}
	})
}
