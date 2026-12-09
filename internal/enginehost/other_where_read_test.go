package enginehost

import (
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// otherWhereQuestionWithID returns the question of questions with id, and fails the test when none has it.
func otherWhereQuestionWithID(t *testing.T, questions []*v1.EpicQuestion, id string) *v1.EpicQuestion {
	t.Helper()
	for _, question := range questions {
		if question.GetId() == id {
			return question
		}
	}
	t.Fatalf("questions = %v, want one with id %s", questions, id)
	return nil
}

// TestOtherWhereReadEpicsServiceQuestion checks that the engine's Epics service reads each open question's offers other
// exactly as the store holds it: a planner question offers other, and the question of a park with no plan run, which
// declares retry alone, does not.
func TestOtherWhereReadEpicsServiceQuestion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, _ := openPlannerStore(t)
	client := newEpicsClient(t, startEpicServer(t, st))
	createEpicOK(t, st, client, fullEpicRequest(stepGitTestRepo(t), epicServiceID))
	turn, err := st.ClaimTurn(ctx, epicServiceID, time.Unix(turnStarted, 0))
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	if err = st.CompleteTurn(ctx, epicServiceID, turn.Seq, plannedReturn(), time.Unix(turnCompleted, 0)); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	if err = st.ParkEpic(
		ctx, epicServiceID, store.ParkClassHandedOver, "the planner handed the epic over", time.Unix(turnFreed, 0),
	); err != nil {
		t.Fatalf("ParkEpic: %v", err)
	}

	questions := getEpicOK(t, client).GetQuestions()
	if len(questions) != 2 {
		t.Fatalf("questions = %v, want 2 open questions", questions)
	}
	t.Run("offers_other", func(t *testing.T) {
		t.Parallel()
		if question := otherWhereQuestionWithID(t, questions, "Q1"); !question.GetOffersOther() {
			t.Errorf("question Q1 offers other = false, want true")
		}
	})
	t.Run("does_not_offer_other", func(t *testing.T) {
		t.Parallel()
		if question := otherWhereQuestionWithID(t, questions, "Q2"); question.GetOffersOther() {
			t.Errorf("question Q2 offers other = true, want false")
		}
	})
}
