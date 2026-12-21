package store

import (
	"errors"
	"testing"
	"time"
)

// A held ref wakes the planner but leaves the wait standing for its judgment.
func claimWokenWait(t *testing.T) (*Store, EpicTurn, Wait) {
	t.Helper()
	ctx := t.Context()
	s := openEpicStore(t)
	claimChoiceEpic(t, s, waitEpic)
	plan := PlannerTurnResult{Outcome: "wait", Actions: []EpicActionInput{
		waitInput("main", holdUntil(), 10*time.Minute, 2*time.Hour),
	}}
	if err := s.CompleteTurn(ctx, waitEpic, 1, plan, completedAt()); err != nil {
		t.Fatal(err)
	}
	carryOutAt(t, s, 1, answeredAt())
	at := answeredAt().Add(time.Minute)
	if err := s.WakeWait(ctx, waitEpic, 1, 0, HeldReading("file landed"), true, at); err != nil {
		t.Fatal(err)
	}
	turn, err := s.ClaimTurn(ctx, waitEpic, at)
	if err != nil {
		t.Fatal(err)
	}
	return s, turn, standingWaitOf(t, s)
}

func TestCompleteTurnEndsStandingWait(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, turn, wait := claimWokenWait(t)
	at := turn.Started.Add(time.Minute)
	plan := PlannerTurnResult{Outcome: PlanOutcomeComplete, Outline: "complete", Tasks: plannedTurn().Tasks[:1]}
	plan.Tasks[0].DependsOn = []string{"missing"}
	if err := s.CompleteTurnEndingWait(ctx, waitEpic, turn.Seq, plan, at); !errors.Is(err, ErrBadDependency) {
		t.Fatalf("bad plan: %v", err)
	}
	if got := standingWaitOf(t, s); got.Seq != wait.Seq {
		t.Fatalf("failed turn changed wait to %+v", got)
	}
	plan.Tasks[0].DependsOn = nil
	if err := s.CompleteTurnEndingWait(ctx, waitEpic, turn.Seq, plan, at); err != nil {
		t.Fatal(err)
	}
	requireNoStandingWait(t, s)
	if state, ended, by := firstWaitRow(
		t,
		s,
	); state != "ended" || ended != at.Unix() ||
		by != "planner turn 2 (plan complete)" {
		t.Errorf("wait = %s at %d by %q", state, ended, by)
	}
	if err := s.ReachWaitDeadline(ctx, waitEpic, wait.Seq, wait.Deadline); err != nil {
		t.Fatal(err)
	}
	row := closeRow(t, s, waitEpic)
	if got := row.Turns[1].Outline; got != `complete · ended wait for "main"` {
		t.Errorf("outline = %q", got)
	}
	if len(row.Questions) != 0 || len(row.Tasks) != 1 || row.Turns[1].Outcome != PlanOutcomeComplete {
		t.Errorf("questions %v, tasks %v, turn %v", row.Questions, row.Tasks, row.Turns[1])
	}
}

func TestCompleteTurnWaitDeadline(t *testing.T) {
	t.Parallel()
	for _, renew := range []bool{false, true} {
		ctx := t.Context()
		s, turn, wait := claimWokenWait(t)
		at := wait.Deadline
		if err := s.ReachWaitDeadline(ctx, waitEpic, wait.Seq, at); err != nil {
			t.Fatal(err)
		}
		if renew {
			q := standingWaitOf(t, s).DeadlineQuestion
			if _, err := s.AnswerQuestion(
				ctx,
				waitEpic,
				"renew",
				"Keep waiting",
				q,
				ChoiceWait,
				Maker{},
				at,
			); err != nil {
				t.Fatal(err)
			}
		}
		plan := PlannerTurnResult{Outcome: PlanOutcomeComplete}
		if err := s.CompleteTurnEndingWait(ctx, waitEpic, turn.Seq, plan, at); err != nil {
			t.Fatal(err)
		}
		row := closeRow(t, s, waitEpic)
		q := row.Questions[0]
		if renew {
			if row.Turns[1].State != "free" {
				t.Errorf("stale completion after renewal: %+v", row.Turns[1])
			}
			if got := standingWaitOf(t, s); !got.Start.Equal(at) || q.Choice != ChoiceWait {
				t.Errorf("owner renewal lost: wait %+v, question %+v", got, q)
			}
			continue
		}
		requireNoStandingWait(t, s)
		if q.State != QuestionOvertaken || len(q.Calls) != 0 {
			t.Errorf("deadline question = %+v, want overtaken without a planner call", q)
		}
	}
}
