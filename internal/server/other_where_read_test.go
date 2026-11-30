package server

import (
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// otherWhereQuestionOf returns the question of questions with id, and fails the test when none has it.
func otherWhereQuestionOf(t *testing.T, questions []*orreryv1.EpicQuestion, id string) *orreryv1.EpicQuestion {
	t.Helper()
	for _, question := range questions {
		if question.GetId() == id {
			return question
		}
	}
	t.Fatalf("questions = %v, want one with id %s", questions, id)
	return nil
}

// checkOtherWhereQuestion fails the test unless question offers other exactly when offers is set and declares the
// choices want, in order.
func checkOtherWhereQuestion(
	t *testing.T, question *orreryv1.EpicQuestion, offers bool, want []*orreryv1.EpicQuestionChoice,
) {
	t.Helper()
	if question.GetOffersOther() != offers {
		t.Errorf("question %s offers other = %t, want %t", question.GetId(), question.GetOffersOther(), offers)
	}
	got := question.GetChoices()
	if len(got) != len(want) {
		t.Fatalf("question %s choices = %v, want %v", question.GetId(), got, want)
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Errorf("question %s choice %d = %v, want %v", question.GetId(), i, got[i], want[i])
		}
	}
}

// TestOtherWhereReadEpicsServiceGet checks that Epics.Get carries each open question's offers_other exactly as stored: a
// planner question stored offering other reads back offering it, and a park question stored offering none reads back
// not offering it, and each keeps its declared choices.
func TestOtherWhereReadEpicsServiceGet(t *testing.T) {
	t.Parallel()
	stored := storedEpicOf("repoa/shared", "accepted", epicsAgo(2*time.Hour))
	stored.Turns = []*enginev1.EpicTurn{{Seq: 1, State: "succeeded", Ended: epicsAgo(3 * time.Hour)}}
	stored.Questions = []*enginev1.EpicQuestion{
		{
			Id: "Q1", Turn: 1, Text: "synthetic planner question", State: "open", Label: "synthetic-planner",
			Choices: []*enginev1.EpicQuestionChoice{
				{Id: "synthetic-a", Does: "Synthetic choice A."},
				{Id: "synthetic-b", Does: "Synthetic choice B."},
			},
			OffersOther: true,
		},
		{
			Id: "Q2", Turn: 1, Text: "synthetic park question", State: "open", Label: "park",
			Choices:     []*enginev1.EpicQuestionChoice{{Id: "retry", Does: "Synthetic retry."}},
			OffersOther: false,
		},
	}
	store := &epicStoreFake{stored: []*enginev1.StoredEpic{stored}}
	client := epicStoreServe(t, &epicsFake{}, store)

	got := epicsGet(t, client, "repoa/shared").GetQuestions()
	if len(got) != 2 {
		t.Fatalf("questions = %v, want 2 open questions", got)
	}
	t.Run("offers_other", func(t *testing.T) {
		t.Parallel()
		checkOtherWhereQuestion(t, otherWhereQuestionOf(t, got, "Q1"), true, []*orreryv1.EpicQuestionChoice{
			{Id: "synthetic-a", Does: "Synthetic choice A."},
			{Id: "synthetic-b", Does: "Synthetic choice B."},
		})
	})
	t.Run("does_not_offer_other", func(t *testing.T) {
		t.Parallel()
		checkOtherWhereQuestion(t, otherWhereQuestionOf(t, got, "Q2"), false, []*orreryv1.EpicQuestionChoice{
			{Id: "retry", Does: "Synthetic retry."},
		})
	})
}
