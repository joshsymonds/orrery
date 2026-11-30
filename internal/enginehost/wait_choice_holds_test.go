package enginehost

import (
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/store"
)

// holdWaitSpec is the wait spec the hold choice of the wait choice tests declares: it waits for main on one file of the
// repository and names no check or max, so its wait takes the defaults unless the answer names a time.
const holdWaitSpec = `{"for":"main","until":[{"repository":"/work/synthetic-repo","ref":"main","path":"docs/contract.md"}]}`

// holdService starts the epic service over a planner store, with the epic of the tests asking Q1, a question whose hold
// choice declares a wait and whose plain choice declares none. It returns the client and the store.
func holdService(t *testing.T) (enginev1connect.EpicsClient, *store.Store) {
	t.Helper()
	st, _ := openPlannerStore(t)
	client := newEpicsClient(t, startEpicServer(t, st))
	createEpicOK(t, st, client, fullEpicRequest(stepGitTestRepo(t), epicServiceID))
	turn, err := st.ClaimTurn(t.Context(), epicServiceID, time.Unix(turnStarted, 0))
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	plan := plannedReturn()
	plan.Questions = []store.EpicQuestionInput{{
		Label: "synthetic-hold", Text: "Synthetic hold question?",
		Choices: []store.EpicChoice{
			{ID: "hold", Does: "Synthetic hold.", Waits: holdWaitSpec},
			{ID: "plain", Does: "Synthetic plain choice."},
		},
		Recommended: "hold", Why: "Synthetic reason.", Confidence: "low",
	}}
	if err = st.CompleteTurn(t.Context(), epicServiceID, turn.Seq, plan, time.Unix(turnCompleted, 0)); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	return client, st
}

// answerHold sends an answer with id to Q1 of epicServiceID through client, naming choice, check and longest. It returns
// the reply's message, or the error the call returned.
func answerHold(
	t *testing.T,
	client enginev1connect.EpicsClient,
	id, choice, check, longest string,
) (*v1.AnswerEpicResponse, error) {
	t.Helper()
	reply, err := client.AnswerEpic(t.Context(), connect.NewRequest(&v1.AnswerEpicRequest{
		EpicId: epicServiceID, Id: id, Question: "Q1", Choice: choice, Check: check, Max: longest,
	}))
	if err != nil {
		return nil, err
	}
	return reply.Msg, nil
}

// standingWaitOf returns the standing wait of epicServiceID, and fails the test when it holds none.
func standingWaitOf(t *testing.T, st *store.Store) store.Wait {
	t.Helper()
	wait, found, err := st.StandingWait(t.Context(), epicServiceID)
	if err != nil || !found {
		t.Fatalf("StandingWait = found %t, error %v, want a standing wait", found, err)
	}
	return wait
}

// TestWaitChoiceHoldsAnswerEpic checks the epic service's answer with a check and a max. The times pass to the store, so
// the wait a choice that waits stores takes them, and a choice that names none takes the defaults. A time for a choice
// that holds no wait, a note with a time, and a time that is not a positive Go duration are each refused, and the refusal
// writes no decision and no wait.
func TestWaitChoiceHoldsAnswerEpic(t *testing.T) {
	t.Parallel()
	t.Run("times_passed_through", func(t *testing.T) {
		t.Parallel()
		client, st := holdService(t)
		if _, err := answerHold(t, client, "A1", "hold", "5m", "1h"); err != nil {
			t.Fatalf("AnswerEpic with check 5m and max 1h: %v", err)
		}
		wait := standingWaitOf(t, st)
		if wait.Decision != "A1" || wait.Check != 5*time.Minute || wait.Max != time.Hour || wait.For != "main" {
			t.Errorf("standing wait = decision %s check %s max %s for %q, want A1 with check 5m, max 1h, for main",
				wait.Decision, wait.Check, wait.Max, wait.For)
		}
	})
	t.Run("defaults_without_times", func(t *testing.T) {
		t.Parallel()
		client, st := holdService(t)
		if _, err := answerHold(t, client, "A1", "hold", "", ""); err != nil {
			t.Fatalf("AnswerEpic without times: %v", err)
		}
		wait := standingWaitOf(t, st)
		if wait.Check != store.DefaultWaitCheck || wait.Max != store.DefaultWaitMax {
			t.Errorf("standing wait check %s max %s, want the defaults %s and %s",
				wait.Check, wait.Max, store.DefaultWaitCheck, store.DefaultWaitMax)
		}
	})
	t.Run("times_refused_for_a_choice_that_waits_not", func(t *testing.T) {
		t.Parallel()
		client, st := holdService(t)
		want := "question 1 of epic " + epicServiceID + ": choice plain holds no wait, so its answer names no check or max"
		_, err := answerHold(t, client, "A1", "plain", "5m", "")
		wantConnectError(t, err, connect.CodeFailedPrecondition, want)
		_, err = answerHold(t, client, "A1", "plain", "", "1h")
		wantConnectError(t, err, connect.CodeFailedPrecondition, want)
		if decisions := getEpicOK(t, client).GetDecisions(); len(decisions) != 3 {
			t.Fatalf("decisions = %d after refused answers, want the three seeds", len(decisions))
		}
		if _, found, err := st.StandingWait(t.Context(), epicServiceID); err != nil || found {
			t.Fatalf("StandingWait = found %t, error %v, want no wait after a refused answer", found, err)
		}
	})
	t.Run("unparsed_times_refused", func(t *testing.T) {
		t.Parallel()
		client, st := holdService(t)
		cases := []struct {
			check, longest, want string
		}{
			{"soon", "", "check: not a positive Go duration"},
			{"0s", "", "check: not a positive Go duration"},
			{"", "-1h", "max: not a positive Go duration"},
		}
		for _, tc := range cases {
			_, err := answerHold(t, client, "A1", "hold", tc.check, tc.longest)
			wantConnectError(t, err, connect.CodeInvalidArgument, tc.want)
		}
		_, err := client.AnswerEpic(t.Context(), connect.NewRequest(&v1.AnswerEpicRequest{
			EpicId: epicServiceID, Id: "N1", Text: "Ship it.", Check: "5m",
		}))
		wantConnectError(t, err, connect.CodeInvalidArgument, "check: a note answers no question")
		if decisions := getEpicOK(t, client).GetDecisions(); len(decisions) != 3 {
			t.Fatalf("decisions = %d after refused answers, want the three seeds", len(decisions))
		}
		if _, found, err := st.StandingWait(t.Context(), epicServiceID); err != nil || found {
			t.Fatalf("StandingWait = found %t, error %v, want no wait after refused answers", found, err)
		}
	})
}
