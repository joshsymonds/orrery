package planner

import (
	"context"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// waitHoldArgs is the args of the wait the turn in TestWaitActionHoldsThroughATurn returns: it waits for main until a file
// of the runner's repository on main is changed, and checks every ten minutes for two hours.
const waitHoldArgs = `{"for":"main","until":[{"repository":"/work/synthetic-repo","ref":"main","path":"docs/contract.md"}],` +
	`"check":"10m","max":"2h"}`

// TestWaitActionHoldsThroughATurn runs a planner turn whose step returns one wait action, with outcome wait and no question.
// It checks that the return passes the check, that the action is taken with decision action-1-1, and that the wait stands
// for the epic with its times: the start is the time the action was taken, the next check is ten minutes on, and the
// deadline two hours on. The clock is the runner's fixed claimedAt, so no real time is read.
func TestWaitActionHoldsThroughATurn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	steps := newFakeSteps()
	steps.watchStore(s)
	var reads atomic.Int64
	runner := runRunner(t, runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))
	waitFor(t, &steps.changeNotice, "a planner step to start", func() bool { return len(steps.started()) == 1 })
	waitFor(t, &steps.changeNotice, "step-1 recorded on turn 1", func() bool { return stepOneOnTurnOne(t, s) })

	steps.end("step-1", store.StepRow{End: "done", Result: string(waitActionReturn(t, "wait", waitHoldArgs))})
	waitFor(
		t,
		&steps.changeNotice,
		"turn 1 to succeed",
		func() bool { return epicOf(t, s).Turns[0].State == "succeeded" },
	)
	if turn := epicOf(t, s).Turns[0]; turn.Outcome != "wait" {
		t.Errorf("turn 1 outcome = %q, want wait", turn.Outcome)
	}

	runner.Pass(ctx)
	pending, err := s.PendingActions(ctx)
	if err != nil {
		t.Fatalf("PendingActions: %v", err)
	}
	if len(pending) != 0 {
		t.Errorf("pending actions after the pass = %+v, want none: the wait is taken", pending)
	}
	if decision := decisionOf(t, s, "action-1-1"); decision != "planner wait: the owner's call waits" {
		t.Errorf("decision action-1-1 = %q, want the wait's reason", decision)
	}

	want := store.Wait{
		Epic: runnerEpicID, Seq: 1, For: "main",
		Until:    []store.WaitCondition{{Repository: runnerRepo, Ref: "main", Path: "docs/contract.md"}},
		Decision: "action-1-1", Start: claimedAt(), Check: 10 * time.Minute, Max: 2 * time.Hour,
		NextCheck: claimedAt().Add(10 * time.Minute), Deadline: claimedAt().Add(2 * time.Hour), Seen: []string{},
		State: "standing",
	}
	got, found, err := s.StandingWait(ctx, runnerEpicID)
	if err != nil || !found {
		t.Fatalf("StandingWait = found %t, error %v, want a standing wait", found, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("standing wait = %+v, want %+v", got, want)
	}
	if questions := epicOf(t, s).Questions; len(questions) != 0 {
		t.Errorf("questions of the epic = %+v, want none: a wait needs no question", questions)
	}

	if err := s.WakeWait(
		ctx,
		runnerEpicID,
		got.Seq,
		0,
		store.HeldReading("file landed"),
		true,
		claimedAt(),
	); err != nil {
		t.Fatal(err)
	}
	runner.Pass(ctx)
	waitForStarts(t, steps, 2)
	start := steps.started()[1]
	if lines := start.ReturnCheck(ctx, []byte(ordinaryAnswer)); len(lines) != 0 {
		t.Fatalf("finish after wake: %v", lines)
	}
	steps.end("step-2", store.StepRow{End: "done", Schema: start.Schema, Result: ordinaryAnswer})
	runner.WaitTurns()
	if turn := epicOf(t, s).Turns[1]; turn.State != "succeeded" || turn.Outcome != store.PlanOutcomeComplete {
		t.Errorf("woken turn = %+v", turn)
	}
	if _, found, err := s.StandingWait(ctx, runnerEpicID); err != nil || found {
		t.Errorf("after complete: standing wait %t, error %v", found, err)
	}
}

// decisionOf returns the text of the decision of the runner epic with client id id, and fails the test when it has none.
func decisionOf(t *testing.T, s *store.Store, id string) string {
	t.Helper()
	for _, decision := range epicOf(t, s).Decisions {
		if decision.ID == id {
			return decision.Text
		}
	}
	t.Fatalf("epic %s has no decision %s", runnerEpicID, id)
	return ""
}
