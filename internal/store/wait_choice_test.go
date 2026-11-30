package store

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The epics the wait choice tests hold, both invented: choiceEpic asks the questions whose hold choice declares waits,
// and choiceDefaults asks one whose hold choice names no check or max.
const (
	choiceEpic     = "orrery-3c4d5e6/epic-wait-choice"
	choiceDefaults = "orrery-3c4d5e6/epic-wait-defaults"
)

// The wait specs the tests give a hold choice: holdWaits waits for main on one file of a ref, checked every 10 minutes
// with a max of 2 hours, and defaultWaits names neither, so its wait takes the defaults.
const (
	holdFile     = `"until":[{"repository":"/work/synthetic-repo","ref":"main","path":"docs/contract.md"}]`
	holdWaits    = `{"for":"main",` + holdFile + `,"check":"10m","max":"2h"}`
	defaultWaits = `{"for":"main",` + holdFile + `}`
)

// holdUntil is the condition holdWaits and defaultWaits hold their epic for.
func holdUntil() []WaitCondition {
	return []WaitCondition{{Repository: "/work/synthetic-repo", Ref: "main", Path: "docs/contract.md"}}
}

// answeredAt is the second the answers of the wait choice tests are made at.
func answeredAt() time.Time {
	return time.Unix(1700001200, 0)
}

// holdingQuestion returns a question that asks whether to hold the epic: a choice hold that declares waits, a choice
// plain that declares none, and hold recommended.
func holdingQuestion(label, waits string) EpicQuestionInput {
	return EpicQuestionInput{
		Label: label, Text: "Hold the epic?",
		Choices: []EpicChoice{
			{ID: "hold", Does: "Hold the epic until the wait's conditions hold.", Waits: waits},
			{ID: "plain", Does: "Go on without a wait."},
		},
		Recommended: "hold", Why: "Synthetic reason.", Confidence: "medium",
	}
}

// claimChoiceEpic creates epic from fullEpic and claims its planner turn 1, so the turn can be completed with
// questions.
func claimChoiceEpic(t *testing.T, s *Store, epic string) {
	t.Helper()
	createEpic(t, s, fullEpic(epic))
	if _, err := s.ClaimTurn(context.Background(), epic, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn of epic %s: %v", epic, err)
	}
}

// completeChoiceTurn completes the claimed planner turn 1 of epic with questions, and returns what CompleteTurn
// returns.
func completeChoiceTurn(t *testing.T, s *Store, epic string, questions ...EpicQuestionInput) error {
	t.Helper()
	plan := plannedTurn()
	plan.Questions = questions
	return s.CompleteTurn(context.Background(), epic, 1, plan, completedAt())
}

// askChoiceEpic creates epic, claims its turn 1 and completes it with questions, which are stored open from seq 1.
func askChoiceEpic(t *testing.T, s *Store, epic string, questions ...EpicQuestionInput) {
	t.Helper()
	claimChoiceEpic(t, s, epic)
	if err := completeChoiceTurn(t, s, epic, questions...); err != nil {
		t.Fatalf("CompleteTurn of epic %s: %v", epic, err)
	}
}

// choiceWaitOf returns the standing wait of epic, and fails the test when it holds none.
func choiceWaitOf(t *testing.T, s *Store, epic string) Wait {
	t.Helper()
	wait, found, err := s.StandingWait(context.Background(), epic)
	if err != nil {
		t.Fatalf("StandingWait of epic %s: %v", epic, err)
	}
	if !found {
		t.Fatalf("epic %s holds no standing wait", epic)
	}
	return wait
}

// TestWaitChoiceHoldsInStore checks a planner question's choice that declares waits: that a wait spec which does not
// read, or a choice that declares both waits and releases, is a refusal line naming the choice, and that answering the
// choice stores the wait its decision made, with the times the answer names, then the choice's, then the defaults. An
// other answer still wakes the planner, and an answer naming a time for a choice with no wait is refused.
func TestWaitChoiceHoldsInStore(t *testing.T) {
	t.Parallel()

	t.Run("stores_wait_no_trigger", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openEpicStore(t)
		askChoiceEpic(t, s, choiceEpic, holdingQuestion("hold-epic", holdWaits))
		at := answeredAt()

		got, err := s.AnswerQuestion(ctx, choiceEpic, "D3", "Hold it", 1, "hold", Maker{}, at)
		if err != nil {
			t.Fatalf("AnswerQuestion of the hold choice: %v", err)
		}
		want := EpicDecision{Seq: 3, ID: "D3", Text: "Hold it", Time: at, Question: 1}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("AnswerQuestion = %+v, want %+v", got, want)
		}

		wantWait := Wait{
			Epic: choiceEpic, Seq: 1, For: "main", Until: holdUntil(), Decision: "D3", Start: at,
			Check: 10 * time.Minute, Max: 2 * time.Hour, NextCheck: at.Add(10 * time.Minute),
			Deadline: at.Add(2 * time.Hour), Seen: []string{}, State: "standing",
		}
		if wait := choiceWaitOf(t, s, choiceEpic); !reflect.DeepEqual(wait, wantWait) {
			t.Errorf("standing wait = %+v, want %+v", wait, wantWait)
		}

		epic, err := s.Epic(ctx, choiceEpic)
		if err != nil {
			t.Fatalf("Epic: %v", err)
		}
		answered := openStored(holdingQuestion("hold-epic", holdWaits), 1, 1)
		answered.State, answered.Choice = "answered", "hold"
		if wantQuestions := []EpicQuestion{answered}; !reflect.DeepEqual(epic.Questions, wantQuestions) {
			t.Errorf("questions = %+v, want %+v", epic.Questions, wantQuestions)
		}

		wantTriggers := [][]any{
			{choiceEpic, createdTriggerID, createdTriggerCause, "consumed", int64(1), int64(1700000000)},
		}
		if got := rowsOf(t, s.db.DB, "epic_triggers"); !reflect.DeepEqual(got, wantTriggers) {
			t.Errorf("epic_triggers after the hold answer = %v, want %v", got, wantTriggers)
		}
		if _, err := s.ClaimTurn(ctx, choiceEpic, at); !errors.Is(err, ErrNotClaimable) {
			t.Errorf("ClaimTurn after the hold answer err = %v, want ErrNotClaimable", err)
		}
	})

	t.Run("answer_times_win", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openEpicStore(t)
		askChoiceEpic(t, s, choiceEpic, holdingQuestion("hold-epic", holdWaits))
		at := answeredAt()
		before := answerRowsOf(t, s)

		// The answer's max of 5 minutes is shorter than the choice's check of 10 minutes, so it is refused and writes
		// nothing, and the question stays open for the answer that follows.
		_, err := s.AnswerQuestionWaiting(ctx, choiceEpic, "D3", "Hold it", 1, "hold",
			WaitTimes{Max: 5 * time.Minute}, Maker{}, at)
		var refusal RefusalError
		if !errors.As(err, &refusal) {
			t.Fatalf("AnswerQuestionWaiting with a max under the choice's check err = %v, want a RefusalError", err)
		}
		if got := answerRowsOf(t, s); !reflect.DeepEqual(got, before) {
			t.Errorf("refused AnswerQuestionWaiting changed the store:\n got %v\nwant %v", got, before)
		}

		times := WaitTimes{Check: 5 * time.Minute, Max: time.Hour}
		if _, err := s.AnswerQuestionWaiting(ctx, choiceEpic, "D3", "Hold it", 1, "hold", times, Maker{},
			at); err != nil {
			t.Fatalf("AnswerQuestionWaiting with times: %v", err)
		}
		want := Wait{
			Epic: choiceEpic, Seq: 1, For: "main", Until: holdUntil(), Decision: "D3", Start: at,
			Check: 5 * time.Minute, Max: time.Hour, NextCheck: at.Add(5 * time.Minute),
			Deadline: at.Add(time.Hour), Seen: []string{}, State: "standing",
		}
		if got := choiceWaitOf(t, s, choiceEpic); !reflect.DeepEqual(got, want) {
			t.Errorf("standing wait = %+v, want %+v", got, want)
		}
	})

	t.Run("choice_times_then_defaults", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openEpicStore(t)
		askChoiceEpic(t, s, choiceEpic, holdingQuestion("hold-epic", holdWaits))
		askChoiceEpic(t, s, choiceDefaults, holdingQuestion("hold-epic", defaultWaits))
		at := answeredAt()

		if _, err := s.AnswerQuestion(ctx, choiceEpic, "D3", "Hold it", 1, "hold", Maker{}, at); err != nil {
			t.Fatalf("AnswerQuestion of epic %s: %v", choiceEpic, err)
		}
		if _, err := s.AnswerQuestion(ctx, choiceDefaults, "D3", "Hold it", 1, "hold", Maker{}, at); err != nil {
			t.Fatalf("AnswerQuestion of epic %s: %v", choiceDefaults, err)
		}

		timed := Wait{
			Epic: choiceEpic, Seq: 1, For: "main", Until: holdUntil(), Decision: "D3", Start: at,
			Check: 10 * time.Minute, Max: 2 * time.Hour, NextCheck: at.Add(10 * time.Minute),
			Deadline: at.Add(2 * time.Hour), Seen: []string{}, State: "standing",
		}
		if got := choiceWaitOf(t, s, choiceEpic); !reflect.DeepEqual(got, timed) {
			t.Errorf("standing wait of the timed choice = %+v, want %+v", got, timed)
		}
		defaulted := Wait{
			Epic: choiceDefaults, Seq: 1, For: "main", Until: holdUntil(), Decision: "D3", Start: at,
			Check: 30 * time.Minute, Max: 8 * time.Hour, NextCheck: at.Add(30 * time.Minute),
			Deadline: at.Add(8 * time.Hour), Seen: []string{}, State: "standing",
		}
		if got := choiceWaitOf(t, s, choiceDefaults); !reflect.DeepEqual(got, defaulted) {
			t.Errorf("standing wait of the defaulted choice = %+v, want %+v", got, defaulted)
		}
	})

	t.Run("other_still_wakes", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openEpicStore(t)
		askChoiceEpic(t, s, choiceEpic, holdingQuestion("hold-epic", holdWaits))
		at := answeredAt()

		other := "Something else"
		if _, err := s.AnswerQuestion(ctx, choiceEpic, "D3", other, 1, ChoiceOther, Maker{}, at); err != nil {
			t.Fatalf("AnswerQuestion with other: %v", err)
		}
		if _, found, err := s.StandingWait(ctx, choiceEpic); err != nil || found {
			t.Errorf("epic %s holds a standing wait = %t (error %v) after an other answer, want none",
				choiceEpic, found, err)
		}
		wantTriggers := [][]any{
			{choiceEpic, createdTriggerID, createdTriggerCause, "consumed", int64(1), int64(1700000000)},
			{choiceEpic, "answer:D3", "answer D3 to Q1", "pending", int64(0), at.Unix()},
		}
		if got := rowsOf(t, s.db.DB, "epic_triggers"); !reflect.DeepEqual(got, wantTriggers) {
			t.Errorf("epic_triggers after the other answer = %v, want %v", got, wantTriggers)
		}
		if _, err := s.ClaimTurn(ctx, choiceEpic, at); err != nil {
			t.Errorf("ClaimTurn after the other answer: %v, want a turn", err)
		}
	})

	t.Run("bad_waits_refused", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name, waits, want string
		}{
			{"not a JSON object", `{"for":`, "choices[0].waits: does not read: spec: not a JSON object: "},
			{"empty for", `{` + holdFile + `}`, "choices[0].waits: does not read: for: empty"},
			{
				"condition missing its path",
				`{"for":"main","until":[{"repository":"/work/synthetic-repo","ref":"main"}]}`,
				"choices[0].waits: does not read: until[0]: missing contains or path",
			},
			{
				"check longer than max",
				`{"for":"main","check":"3h","max":"2h"}`,
				"choices[0].waits: does not read: check: longer than max 2h0m0s",
			},
		}
		for _, tc := range cases {
			lines := QuestionRefusals(holdingQuestion("hold-epic", tc.waits))
			if len(lines) != 1 || !strings.HasPrefix(lines[0], tc.want) {
				t.Errorf("%s: QuestionRefusals = %q, want one line starting %q", tc.name, lines, tc.want)
			}
		}

		ctx := context.Background()
		s := openEpicStore(t)
		claimChoiceEpic(t, s, choiceEpic)
		before := answerRowsOf(t, s)
		bad := holdingQuestion("hold-epic", `{"for":`)
		if err := completeChoiceTurn(t, s, choiceEpic, bad); !errors.Is(err, ErrBadQuestion) {
			t.Fatalf("CompleteTurn with a wait that does not read err = %v, want ErrBadQuestion", err)
		}
		if got := answerRowsOf(t, s); !reflect.DeepEqual(got, before) {
			t.Errorf("refused CompleteTurn changed the store:\n got %v\nwant %v", got, before)
		}

		// A condition naming an epic that does not exist passes the question's shape, since the store checks epics when
		// the answer is made. So the question is stored, and the answer to it is refused.
		missing := `{"for":"main","until":[{"epic":"orrery-3c4d5e6/epic-wait-missing"}]}`
		if err := completeChoiceTurn(t, s, choiceEpic, holdingQuestion("hold-epic", missing)); err != nil {
			t.Fatalf("CompleteTurn with a condition on a missing epic: %v", err)
		}
		before = answerRowsOf(t, s)
		_, err := s.AnswerQuestion(ctx, choiceEpic, "D3", "Hold it", 1, "hold", Maker{}, answeredAt())
		var refusal RefusalError
		if !errors.As(err, &refusal) {
			t.Fatalf("AnswerQuestion with a condition on a missing epic err = %v, want a RefusalError", err)
		}
		if got := answerRowsOf(t, s); !reflect.DeepEqual(got, before) {
			t.Errorf("refused AnswerQuestion changed the store:\n got %v\nwant %v", got, before)
		}
	})

	t.Run("waits_and_releases_refused", func(t *testing.T) {
		t.Parallel()
		both := holdingQuestion("hold-epic", holdWaits)
		both.Choices[0].Releases = true
		lines := QuestionRefusals(both)
		want := "choices[0]: declares both waits and releases"
		if len(lines) != 1 || !strings.HasPrefix(lines[0], want) {
			t.Errorf("QuestionRefusals of a choice with waits and releases = %q, want one line starting %q",
				lines, want)
		}

		releases := holdingQuestion("release-epic", "")
		releases.Choices[0].Releases = true
		if lines := QuestionRefusals(releases); len(lines) != 0 {
			t.Errorf("QuestionRefusals of a choice that releases beside no waits = %q, want none", lines)
		}

		s := openEpicStore(t)
		claimChoiceEpic(t, s, choiceEpic)
		before := answerRowsOf(t, s)
		if err := completeChoiceTurn(t, s, choiceEpic, both); !errors.Is(err, ErrBadQuestion) {
			t.Fatalf("CompleteTurn with a choice that waits and releases err = %v, want ErrBadQuestion", err)
		}
		if got := answerRowsOf(t, s); !reflect.DeepEqual(got, before) {
			t.Errorf("refused CompleteTurn changed the store:\n got %v\nwant %v", got, before)
		}
	})

	t.Run("times_on_plain_choice_refused", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openEpicStore(t)
		askChoiceEpic(t, s, choiceEpic, holdingQuestion("hold-epic", holdWaits))
		before := answerRowsOf(t, s)
		at := answeredAt()
		times := WaitTimes{Check: 5 * time.Minute}

		for _, tc := range []struct{ choice, text string }{{"plain", "Go on"}, {ChoiceOther, "Something else"}} {
			_, err := s.AnswerQuestionWaiting(ctx, choiceEpic, "D3", tc.text, 1, tc.choice, times, Maker{}, at)
			var refusal RefusalError
			if !errors.As(err, &refusal) {
				t.Fatalf("AnswerQuestionWaiting with times on choice %s err = %v, want a RefusalError", tc.choice, err)
			}
			if got := answerRowsOf(t, s); !reflect.DeepEqual(got, before) {
				t.Errorf("refused AnswerQuestionWaiting on choice %s changed the store:\n got %v\nwant %v",
					tc.choice, got, before)
			}
		}

		// The question is still open, so the plain choice answered with no times is stored, and holds no wait.
		if _, err := s.AnswerQuestion(ctx, choiceEpic, "D3", "Go on", 1, "plain", Maker{}, at); err != nil {
			t.Fatalf("AnswerQuestion of the plain choice with no times: %v", err)
		}
		if _, found, err := s.StandingWait(ctx, choiceEpic); err != nil || found {
			t.Errorf("epic %s holds a standing wait = %t (error %v) after a plain answer, want none",
				choiceEpic, found, err)
		}
	})
}
