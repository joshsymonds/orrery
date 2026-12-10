package store

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// otherWhereCase is one kind of question the rule for other covers: open returns a store that holds one question of the
// kind, the epic that holds it and the question's seq, and declared is the ids of the choices the question declares
// beside other, in order. offers is whether the rule gives the question other.
type otherWhereCase struct {
	name     string
	offers   bool
	declared []string
	open     func(t *testing.T) (*Store, string, int64)
}

// openPlannerQuestionOf returns a store whose claimEpic holds a planner turn's question, asked by turn 1.
func openPlannerQuestionOf(t *testing.T) (*Store, string, int64) {
	t.Helper()
	s := openEpicStore(t)
	questionedEpic(t, s, shapedQuestion("which-store", "Which store?"))
	return s, claimEpic, 1
}

// openOrchestratorAskOf returns a store whose sendBackEpic holds the question an orchestrator asked the owner on task 1.
func openOrchestratorAskOf(t *testing.T) (*Store, string, int64) {
	t.Helper()
	s := sendBackStore(t)
	from := TaskBuild{Stage: "orchestrate", Base: sendBackBase, Attempt: 1, Step: "step-orchestrate"}
	if err := s.SetTaskBuild(context.Background(), sendBackEpic, 1, TaskBuild{}, from); err != nil {
		t.Fatalf("SetTaskBuild: %v", err)
	}
	return s, sendBackEpic, askTask1(t, s, sendBackEpic, from)
}

// openParkWithPlanRunOf returns a store whose claimEpic holds a running plan run when it is parked on a question.
func openParkWithPlanRunOf(t *testing.T) (*Store, string, int64) {
	t.Helper()
	ctx := context.Background()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	plan := []NodeRun{{Path: "plan", ID: "id-plan", Node: "plan", Kind: "plan", Attempt: 1}}
	if err := s.StartNodes(ctx, claimEpic, plan, nil, claimedAt()); err != nil {
		t.Fatalf("StartNodes: %v", err)
	}
	if err := s.ParkEpic(ctx, claimEpic, ParkClassHandedOver, "credit ran out", completedAt()); err != nil {
		t.Fatalf("ParkEpic: %v", err)
	}
	return s, claimEpic, 1
}

// openParkWithPlannerParkOf returns a store whose claimEpic is parked with a question park while a planner park, a node
// run that failed, is held.
func openParkWithPlannerParkOf(t *testing.T) (*Store, string, int64) {
	t.Helper()
	ctx := context.Background()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	if err := s.ParkEpic(ctx, claimEpic, ParkClassNode, "node run failed", completedAt()); err != nil {
		t.Fatalf("ParkEpic node: %v", err)
	}
	if err := s.ParkEpic(
		ctx, claimEpic, ParkClassHandedOver, "credit ran out", completedAt().Add(time.Minute),
	); err != nil {
		t.Fatalf("ParkEpic question park: %v", err)
	}
	return s, claimEpic, 1
}

// openWaitDeadlineKind returns the opener of a store whose choiceEpic holds a wait its hold choice made and has reached
// the wait's deadline, so its deadline question is open. A plan run is running on the epic when runPlan is set.
func openWaitDeadlineKind(runPlan bool) func(t *testing.T) (*Store, string, int64) {
	return func(t *testing.T) (*Store, string, int64) {
		t.Helper()
		ctx := context.Background()
		s := openEpicStore(t)
		askChoiceEpic(t, s, choiceEpic, holdingQuestion("hold-epic", holdWaits))
		if _, err := s.AnswerQuestion(ctx, choiceEpic, "D3", "Hold it", 1, "hold", Maker{}, answeredAt()); err != nil {
			t.Fatalf("AnswerQuestion of the hold choice: %v", err)
		}
		if runPlan {
			plan := []NodeRun{{Path: "plan", ID: "id-plan", Node: "plan", Kind: "plan", Attempt: 1}}
			if err := s.StartNodes(ctx, choiceEpic, plan, nil, answeredAt()); err != nil {
				t.Fatalf("StartNodes: %v", err)
			}
		}
		wait := choiceWaitOf(t, s, choiceEpic)
		if err := s.ReachWaitDeadline(ctx, choiceEpic, wait.Seq, wait.Deadline); err != nil {
			t.Fatalf("ReachWaitDeadline: %v", err)
		}
		return s, choiceEpic, choiceWaitOf(t, s, choiceEpic).DeadlineQuestion
	}
}

// otherWhereCases returns one case per kind of question the rule for other covers, in the order the rule states them.
func otherWhereCases() []otherWhereCase {
	return []otherWhereCase{
		{"planner question", true, []string{"first", "second"}, openPlannerQuestionOf},
		{"orchestrator ask", true, []string{"edit", "end"}, openOrchestratorAskOf},
		{"park with a running plan run", true, []string{ChoiceRetry}, openParkWithPlanRunOf},
		{"park with a planner park", true, []string{ChoiceRetry}, openParkWithPlannerParkOf},
		{"wait deadline with a running plan run", true, []string{ChoiceWait, ChoiceRetry, ChoiceClose},
			openWaitDeadlineKind(true)},
		{"gaps question", true, []string{ChoiceRelease, ChoiceCorrect, ChoiceClose}, openGapsKind},
		{"held question", false, []string{ChoiceStart, ChoiceClose}, openHeldKind},
		{"question park without a plan run", false, []string{ChoiceRetry}, openQuestionParkKind},
		{"wait deadline with no plan run", false, []string{ChoiceWait, ChoiceRetry, ChoiceClose},
			openWaitDeadlineKind(false)},
	}
}

// openGapsKind returns the store openGapsOf returns, with its epic and the seq of its gaps question.
func openGapsKind(t *testing.T) (*Store, string, int64) {
	t.Helper()
	return openGapsOf(t), claimEpic, 1
}

// openHeldKind returns the store openHeldOf returns, with its epic and the seq of its held question.
func openHeldKind(t *testing.T) (*Store, string, int64) {
	t.Helper()
	s, _ := openHeldOf(t)
	return s, claimEpic, 1
}

// openQuestionParkKind returns the store openQuestionParkOf returns, with its epic and the seq of its park question.
func openQuestionParkKind(t *testing.T) (*Store, string, int64) {
	t.Helper()
	s, _ := openQuestionParkOf(t)
	return s, claimEpic, 1
}

// declaredIDsOf returns the ids of the choices question declares, in order.
func declaredIDsOf(question EpicQuestion) []string {
	ids := make([]string, 0, len(question.Choices))
	for _, choice := range question.Choices {
		ids = append(ids, choice.ID)
	}
	return ids
}

// requireOtherRefusedAs answers other to question seq of epic and checks that the answer is ErrNoChoice, naming the
// declared choices, and that it writes nothing.
func requireOtherRefusedAs(t *testing.T, s *Store, epic string, seq int64, declared []string) {
	t.Helper()
	before := answerRowsOf(t, s)
	_, err := s.AnswerQuestion(context.Background(), epic, "D9", "Keep the words", seq, ChoiceOther, Maker{},
		answeredAt())
	if !errors.Is(err, ErrNoChoice) {
		t.Fatalf("AnswerQuestion other of question %d err = %v, want ErrNoChoice", seq, err)
	}
	if want := "choices offered are " + strings.Join(declared, ", "); !strings.Contains(err.Error(), want) {
		t.Errorf("AnswerQuestion other of question %d err = %q, want it to name %q", seq, err, want)
	}
	if got := answerRowsOf(t, s); !reflect.DeepEqual(got, before) {
		t.Errorf("refused AnswerQuestion other changed the store:\n got %v\nwant %v", got, before)
	}
}

// TestOtherWhereReadAcrossKinds checks, for each kind of question the rule covers, that the question reads back as
// offering other exactly when the rule gives it, that an answer in other to a question that offers it is carried out,
// and that one to a question that does not is refused, naming its declared choices, and writes nothing.
func TestOtherWhereReadAcrossKinds(t *testing.T) {
	t.Parallel()
	for _, c := range otherWhereCases() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s, epic, seq := c.open(t)
			question := questionOfEpic(t, s, epic, seq)
			if question.State != QuestionOpen || question.OffersOther != c.offers {
				t.Fatalf("question %d state %q offers other %t, want open and offers other %t",
					seq, question.State, question.OffersOther, c.offers)
			}
			if got := declaredIDsOf(question); !reflect.DeepEqual(got, c.declared) {
				t.Fatalf("question %d declares %v, want %v", seq, got, c.declared)
			}
			if c.offers {
				decision, err := s.AnswerQuestion(context.Background(), epic, "D9", "Keep the words", seq,
					ChoiceOther, Maker{}, answeredAt())
				if err != nil {
					t.Fatalf("AnswerQuestion other of question %d: %v", seq, err)
				}
				if decision.Question != seq {
					t.Errorf("decision answers question %d, want %d", decision.Question, seq)
				}
				if answered := questionOfEpic(t, s, epic, seq); answered.State != QuestionAnswered ||
					answered.Choice != ChoiceOther {
					t.Errorf("question %d after other: state %q choice %q, want answered with other",
						seq, answered.State, answered.Choice)
				}
				return
			}
			requireOtherRefusedAs(t, s, epic, seq, c.declared)
		})
	}
}
