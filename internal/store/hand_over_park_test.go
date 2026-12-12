package store

import (
	"context"
	"reflect"
	"slices"
	"testing"
)

// handOverQuestionOf returns the open park question of a park the planner handed over with text, at seq 1. The planner
// held the park when the owner's question opened, so the question offers other.
func handOverQuestionOf(text string) EpicQuestion {
	question := parkQuestionOf(1, text)
	question.OffersOther = true
	return question
}

// handOverAction is the planner action that hands the park its epic holds to the owner, for reason.
func handOverAction(reason string) EpicActionInput {
	return EpicActionInput{Kind: ActionHandOver, Reason: reason}
}

// requireHandedOverPark fails unless claimEpic holds the park reason as handed_over: its row is stored in state owner, its
// one open question has text, and no planner trigger is pending, since a handed-over park wakes no planner.
func requireHandedOverPark(t *testing.T, s *Store, reason, text string) {
	t.Helper()
	if epic := closeRow(t, s, claimEpic); epic.Parked != reason || epic.ParkClass != ParkClassHandedOver {
		t.Errorf("park of epic = %q %q, want %q %q", epic.ParkClass, epic.Parked, ParkClassHandedOver, reason)
	}
	if got, want := questionsOf(t, s), []EpicQuestion{handOverQuestionOf(text)}; !reflect.DeepEqual(got, want) {
		t.Errorf("questions = %+v, want %+v", got, want)
	}
	if got := latestParkState(t, s); got != parkStateOwner {
		t.Errorf("state of the latest park row = %q, want %q", got, parkStateOwner)
	}
	if got := pendingCauses(t, s); len(got) != 0 {
		t.Errorf("pending triggers = %v, want none: a handed-over park wakes no planner", got)
	}
}

// attentionOfClaim returns the attention entry of claimEpic, failing the test when Attention has none.
func attentionOfClaim(t *testing.T, s *Store) EpicAttention {
	t.Helper()
	attention, err := s.Attention(context.Background())
	if err != nil {
		t.Fatalf("Attention: %v", err)
	}
	for _, entry := range attention {
		if entry.Epic == claimEpic {
			return entry
		}
	}
	t.Fatalf("Attention has no entry for %s", claimEpic)
	return EpicAttention{}
}

// TestHandOverPark checks that hand_over hands the planner park its epic holds to the owner: the park is stored for the
// owner, the epic is parked as handed_over with a question the steerer hears first, the owner's retry reruns the node run
// the park names, and a hand_over on an epic with no planner park is refused.
func TestHandOverPark(t *testing.T) {
	t.Parallel()
	t.Run("stores_owner_park", func(t *testing.T) {
		t.Parallel()
		s := openEpicStore(t)
		createEpic(t, s, fullEpic(claimEpic))
		startCheckRun(t, s)
		parkCheckRun(t, s, 1, "no verdict at attempt 1")
		answerPark(t, s, handOverAction("the verdict cannot come"))

		text := "no verdict at attempt 1" +
			"\nPlanner actions on this chain:" +
			"\n- hand over: the verdict cannot come (taken)"
		requireHandedOverPark(t, s, "no verdict at attempt 1", text)
	})

	t.Run("question_text", func(t *testing.T) {
		t.Parallel()
		s := openEpicStore(t)
		createEpic(t, s, fullEpic(claimEpic))
		base := closeRow(t, s, claimEpic).StoredBase
		startCheckRun(t, s)
		parkCheckRun(t, s, 1, "no verdict at attempt 1")
		answerPark(t, s, retryCheck("the verdict file was missing"))
		parkCheckRun(t, s, 2, "no verdict at attempt 2")
		answerPark(t, s, handOverAction("the verdict is missing a second time"))

		text := "no verdict at attempt 2" +
			"\nEarlier parks on this chain:" +
			"\n- no verdict at attempt 1" +
			"\nPlanner actions on this chain:" +
			"\n- retry node check: the verdict file was missing (taken)" +
			"\n- hand over: the verdict is missing a second time (taken)" +
			"\nChanged since the chain's previous park:" +
			"\n- stored base: unchanged at " + commitOrNone(base) +
			"\n- candidate: unchanged at none" +
			"\n- node runs passed since: none" +
			"\n- release steps passed since: none"
		requireHandedOverPark(t, s, "no verdict at attempt 2", text)
		if got, want := moveTellsOf(context.Background(), t, s), []string{text}; !reflect.DeepEqual(got, want) {
			t.Errorf("tells after the hand over = %q, want %q", got, want)
		}
	})

	t.Run("steerer_first", func(t *testing.T) {
		t.Parallel()
		s := openEpicStore(t)
		addHeardSession(t, s, "working")
		row := fullEpic(claimEpic)
		row.Steerer = heardSession
		createEpic(t, s, row)
		startCheckRun(t, s)
		parkCheckRun(t, s, 1, "no verdict at attempt 1")
		answerPark(t, s, handOverAction("the verdict cannot come"))

		entry := attentionOfClaim(t, s)
		if entry.Parked != "no verdict at attempt 1" || len(entry.Open) != 1 {
			t.Fatalf("attention of the handed-over epic = parked %q with %d open questions, want the park and one "+
				"question", entry.Parked, len(entry.Open))
		}
		question := entry.Open[0]
		if !SteererHolds(entry.Heard, !question.Escalated.IsZero()) {
			t.Errorf("handed-over question is the owner's, want the steerer's first: heard %t, escalated %v",
				entry.Heard, question.Escalated)
		}
	})

	t.Run("retry_reruns_node_run", func(t *testing.T) {
		t.Parallel()
		s := openEpicStore(t)
		createEpic(t, s, fullEpic(claimEpic))
		startCheckRun(t, s)
		parkCheckRun(t, s, 1, "no verdict at attempt 1")
		answerPark(t, s, handOverAction("the verdict cannot come"))

		questions := questionsOf(t, s)
		if len(questions) != 1 {
			t.Fatalf("questions = %+v, want the one owner question of the handed-over park", questions)
		}
		if _, err := s.AnswerQuestion(
			context.Background(), claimEpic, "D-retry", "", questions[0].Seq, ChoiceRetry, Maker{}, closeAt(),
		); err != nil {
			t.Fatalf("AnswerQuestion retry: %v", err)
		}
		if epic := closeRow(t, s, claimEpic); epic.Parked != "" {
			t.Errorf("park after the owner's retry = %q %q, want none", epic.ParkClass, epic.Parked)
		}
		if run := runAtPath(t, s, parkedCheck); run.State != NodeRunning || run.Attempt != 2 {
			t.Errorf("check run after the owner's retry = %+v, want running at attempt 2", run)
		}
	})

	t.Run("refused_without_planner_park", func(t *testing.T) {
		t.Parallel()
		s := openEpicStore(t)
		createEpic(t, s, fullEpic(claimEpic))
		parkChainNode(t, s, 1)
		completePlannerTurn(t, s, PlannerTurnResult{Actions: []EpicActionInput{
			retryEpicAction("the check runs again"),
			handOverAction("the park is the owner's"),
		}})
		carryOutPending(t, s)

		if epic := closeRow(t, s, claimEpic); epic.Parked != "" {
			t.Errorf("park after the retry = %q %q, want none", epic.ParkClass, epic.Parked)
		}
		want := "planner hand over refused: epic " + claimEpic + " holds no planner park to hand over"
		if got := pendingCauses(t, s); !slices.Contains(got, want) {
			t.Errorf("pending triggers = %v, want the refusal %q", got, want)
		}
		if got := questionsOf(t, s); len(got) != 0 {
			t.Errorf("questions = %+v, want none: a refused hand over opens none", got)
		}
	})
}

// TestHandOverParkOwnerRetryRerunsTheNodeRun checks that a node park the planner hands to the owner after two parks on its
// chain, each answered by a retry of the node's run, opens a question that names the parked run: the owner's retry answer
// reruns the run at its next attempt, as the answer to a question opened with the park does.
func TestHandOverParkOwnerRetryRerunsTheNodeRun(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	startCheckRun(t, s)
	parkCheckRun(t, s, 1, "no verdict at attempt 1")
	answerPark(t, s, retryCheck("the verdict file was missing"))
	parkCheckRun(t, s, 2, "no verdict at attempt 2")
	answerPark(t, s, retryCheck("the verdict file is written now"))
	parkCheckRun(t, s, 3, "no verdict at attempt 3")
	answerPark(t, s, handOverAction("the verdict is missing a third time"))

	questions := questionsOf(t, s)
	if len(questions) != 1 || closeRow(t, s, claimEpic).ParkClass != ParkClassHandedOver {
		t.Fatalf("questions = %+v, want the one owner question of the handed-over park", questions)
	}
	if _, err := s.AnswerQuestion(
		context.Background(), claimEpic, "D-retry", "", questions[0].Seq, ChoiceRetry, Maker{}, closeAt(),
	); err != nil {
		t.Fatalf("AnswerQuestion retry: %v", err)
	}
	if run := runAtPath(t, s, parkedCheck); run.State != NodeRunning || run.Attempt != 4 {
		t.Errorf("check run after the owner's retry = %+v, want running at attempt 4", run)
	}
}
