package store

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// refuseOtherWritesNothing checks that an answer in other to question of claimEpic is ErrNoChoice, that its text names
// the choices offered, and that the refusal writes nothing.
func refuseOtherWritesNothing(t *testing.T, s *Store, question int64, offered string) {
	t.Helper()
	before := answerRowsOf(t, s)
	_, err := s.AnswerQuestion(
		context.Background(), claimEpic, "D9", "Keep the words", question, ChoiceOther, Maker{}, claimedAt(),
	)
	if !errors.Is(err, ErrNoChoice) {
		t.Fatalf("AnswerQuestion other err = %v, want ErrNoChoice", err)
	}
	if want := "choices offered are " + offered; !strings.Contains(err.Error(), want) {
		t.Errorf("AnswerQuestion other err = %q, want it to name %q", err, want)
	}
	if got := answerRowsOf(t, s); !reflect.DeepEqual(got, before) {
		t.Errorf("refused AnswerQuestion other changed the store:\n got %v\nwant %v", got, before)
	}
}

// otherQuestionOf returns the only question of claimEpic, which must be open, labeled label and offering other as
// offersOther says.
func otherQuestionOf(t *testing.T, s *Store, label string, offersOther bool) {
	t.Helper()
	questions := questionsOf(t, s)
	if len(questions) != 1 || questions[0].Label != label || questions[0].State != QuestionOpen ||
		questions[0].OffersOther != offersOther {
		t.Fatalf("questions = %+v, want one open %q question with OffersOther %t", questions, label, offersOther)
	}
}

// openGapsOf returns a store whose claimEpic ended with gaps and holds the open gaps question, and the choices it
// offers.
func openGapsOf(t *testing.T) (*Store, string) {
	t.Helper()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	endClaimEpicWithGaps(t, s)
	return s, "release, correct, close"
}

// openHeldOf returns a store whose claimEpic is held and holds the open held question, and the choices it offers.
func openHeldOf(t *testing.T) (*Store, string) {
	t.Helper()
	s, _ := openPendingStore(t)
	addPendingEngines(t, s, "engine-1")
	createHeldEpic(t, s)
	if err := s.AskHeldEpic(
		context.Background(),
		claimEpic,
		HeldQuestion{},
		heldQuestionText,
		claimedAt(),
	); err != nil {
		t.Fatalf("AskHeldEpic: %v", err)
	}
	return s, "start, close"
}

// openBranchParkOf returns a store whose claimEpic holds a branch park, a question park, on an epic with no plan run and
// no planner park to read it, and the choice its question offers.
func openBranchParkOf(t *testing.T) (*Store, string) {
	t.Helper()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	if err := s.ParkEpic(
		context.Background(), claimEpic, ParkClassBranch, "the epic's branch moved", completedAt(),
	); err != nil {
		t.Fatalf("ParkEpic: %v", err)
	}
	return s, "retry"
}

// TestOtherWhereReadOffered checks which questions read back as offering other, that an answer in other to a question
// that offers it is carried out, and that an answer in other to one that does not offer it is refused.
func TestOtherWhereReadOffered(t *testing.T) {
	t.Parallel()
	t.Run("planner_question", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openEpicStore(t)
		questionedEpic(t, s, shapedQuestion("which-store", "Which store?"))
		otherQuestionOf(t, s, "which-store", true)

		if _, err := s.AnswerQuestion(
			ctx, claimEpic, "D3", "Use the store", 1, ChoiceOther, Maker{}, claimedAt(),
		); err != nil {
			t.Fatalf("AnswerQuestion other: %v", err)
		}
	})

	t.Run("gaps_question", func(t *testing.T) {
		t.Parallel()
		s, _ := openGapsOf(t)
		otherQuestionOf(t, s, GapsLabel, false)
	})

	t.Run("held_question", func(t *testing.T) {
		t.Parallel()
		s, _ := openHeldOf(t)
		otherQuestionOf(t, s, HeldLabel, false)
	})

	t.Run("park_with_plan_run", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openEpicStore(t)
		createEpic(t, s, fullEpic(claimEpic))
		plan := []NodeRun{{Path: "plan", ID: "id-plan", Node: "plan", Kind: "plan", Attempt: 1}}
		if err := s.StartNodes(ctx, claimEpic, plan, nil, claimedAt()); err != nil {
			t.Fatalf("StartNodes: %v", err)
		}
		if err := s.ParkEpic(ctx, claimEpic, ParkClassBranch, "credit ran out", completedAt()); err != nil {
			t.Fatalf("ParkEpic: %v", err)
		}
		otherQuestionOf(t, s, ParkLabel, true)

		if _, err := s.AnswerQuestion(
			ctx, claimEpic, "D3", "Keep it parked", 1, ChoiceOther, Maker{}, claimedAt(),
		); err != nil {
			t.Fatalf("AnswerQuestion other: %v", err)
		}
	})

	t.Run("park_with_planner_park", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openEpicStore(t)
		createEpic(t, s, fullEpic(claimEpic))
		if err := s.ParkEpic(ctx, claimEpic, ParkClassNode, "node run failed", completedAt()); err != nil {
			t.Fatalf("ParkEpic node: %v", err)
		}
		if err := s.ParkEpic(
			ctx, claimEpic, ParkClassBranch, "credit ran out", completedAt().Add(time.Minute),
		); err != nil {
			t.Fatalf("ParkEpic branch: %v", err)
		}
		otherQuestionOf(t, s, ParkLabel, true)

		if _, err := s.AnswerQuestion(
			ctx, claimEpic, "D3", "Keep it parked", 1, ChoiceOther, Maker{}, claimedAt(),
		); err != nil {
			t.Fatalf("AnswerQuestion other: %v", err)
		}
	})

	t.Run("branch_park_without_plan_run", func(t *testing.T) {
		t.Parallel()
		s, _ := openBranchParkOf(t)
		otherQuestionOf(t, s, ParkLabel, false)
	})

	t.Run("refused_where_not_offered", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			open func(t *testing.T) (*Store, string)
		}{
			{"gaps question", openGapsOf},
			{"held question", openHeldOf},
			{"branch park without plan run", openBranchParkOf},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				s, offered := c.open(t)
				refuseOtherWritesNothing(t, s, 1, offered)
			})
		}
	})
}
