package planner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/agents"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/store"
)

// waitForStarts waits until the runner has started n planner steps.
func waitForStarts(t *testing.T, steps *fakeSteps, n int) {
	t.Helper()
	waitFor(
		t,
		&steps.changeNotice,
		fmt.Sprintf("%d planner steps to start", n),
		func() bool { return len(steps.started()) == n },
	)
}

func TestRunnerFailedEndStoresReasonCappedAndFreesTrigger(t *testing.T) {
	t.Parallel()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	steps := newFakeSteps()
	steps.watchStore(s)
	var reads atomic.Int64
	runner := runRunner(t, runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))
	waitForStarts(t, steps, 1)
	waitFor(t, &steps.changeNotice, "step-1 recorded on turn 1", func() bool { return stepOneOnTurnOne(t, s) })

	steps.end("step-1", store.StepRow{End: "checks_failed", Reason: strings.Repeat("x", 2000)})
	waitFor(t, &steps.changeNotice, "turn 1 to fail", func() bool { return epicOf(t, s).Turns[0].State == "failed" })
	runner.Pass(t.Context())
	waitForStarts(t, steps, 2)

	turn := epicOf(t, s).Turns[0]
	if turn.State != "failed" {
		t.Errorf("turn 1 state = %q, want failed", turn.State)
	}
	if got := len(turn.Reason); got != store.TurnReasonMax {
		t.Errorf("turn 1 reason is %d bytes, want it capped at %d", got, store.TurnReasonMax)
	}
	if !strings.HasPrefix(turn.Reason, "checks_failed: xxx") {
		t.Errorf("turn 1 reason = %.40q..., want it to start with the end and reason", turn.Reason)
	}
	triggers, err := s.TurnTriggers(context.Background(), runnerEpicID, 2)
	if err != nil {
		t.Fatalf("TurnTriggers: %v", err)
	}
	if len(triggers) != 1 || triggers[0].ID != "created" {
		t.Errorf("triggers of turn 2 = %+v, want the created trigger freed and claimed again", triggers)
	}
}

// TestPlannerTurnFailingAsTheRunBeforeOnTheSameTriggersHandsOff is the no-progress backstop of a planner step that
// ends failed: a turn that fails as a turn of the run of failed turns before it did, its reason equal once normalized
// though its step ids differ, on triggers those turns claimed too, is freed and parks the epic, so no further turn
// starts to fail alike. A turn that claimed a trigger the failed run had not, a kick here, fails as any turn does.
func TestPlannerTurnFailingAsTheRunBeforeOnTheSameTriggersHandsOff(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		kick  bool
		parks bool
	}{
		{name: "nothing new", parks: true},
		{name: "a kick between", kick: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := openRunnerStore(t)
			createRunnerEpic(t, s)
			steps := newFakeSteps()
			steps.watchStore(s)
			var reads atomic.Int64
			runner := runRunner(t, runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))

			waitForStarts(t, steps, 1)
			steps.end("step-1", store.StepRow{End: "checks_failed", Reason: "tasks[0] wrong in step a1b2c3d4e5"})
			waitFor(t, &steps.changeNotice, "turn 1 to fail", func() bool {
				return epicOf(t, s).Turns[0].State == "failed"
			})
			if tc.kick {
				if err := s.KickEpic(t.Context(), runnerEpicID, "try another way", store.Maker{By: store.MakerOwner},
					claimedAt()); err != nil {
					t.Fatalf("KickEpic: %v", err)
				}
			}
			runner.Pass(t.Context())
			waitForStarts(t, steps, 2)
			steps.end("step-2", store.StepRow{End: "checks_failed", Reason: "tasks[0] wrong in step f6e7d8c9b0"})
			waitFor(t, &steps.changeNotice, "turn 2 to end", func() bool {
				turns := epicOf(t, s).Turns
				return len(turns) == 2 && turns[1].State != "running"
			})

			epic := epicOf(t, s)
			if !tc.parks {
				if epic.Parked != "" || epic.Turns[1].State != "failed" {
					t.Fatalf("epic parked %q with turn 2 %+v, want turn 2 failed and no park", epic.Parked,
						epic.Turns[1])
				}
				return
			}
			want := "the planner's turn failed again as the turns before it did, on the same triggers: " +
				"checks_failed: tasks[0] wrong in step f6e7d8c9b0"
			if epic.Parked != want || epic.ParkClass != store.ParkClassOrchestrator || epic.Turns[1].State != "free" {
				t.Fatalf("epic parked %q as %q with turn 2 %+v, want %q as %q and turn 2 freed", epic.Parked,
					epic.ParkClass, epic.Turns[1], want, store.ParkClassOrchestrator)
			}
			runner.Pass(t.Context())
			if turns := epicOf(t, s).Turns; len(turns) != 2 {
				t.Errorf("turns after another pass = %d, want no third turn for the parked epic", len(turns))
			}
		})
	}
}

func TestRunnerStoppedStepFreesTurnAndPausesEpic(t *testing.T) {
	t.Parallel()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	steps := newFakeSteps()
	steps.watchStore(s)
	var reads atomic.Int64
	runRunner(t, runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))
	waitForStarts(t, steps, 1)
	waitFor(t, &steps.changeNotice, "step-1 recorded on turn 1", func() bool { return stepOneOnTurnOne(t, s) })

	steps.end("step-1", store.StepRow{End: "stopped"})
	waitFor(t, &steps.changeNotice, "the epic to be paused", func() bool { return epicOf(t, s).Paused })

	epic := epicOf(t, s)
	turn := epic.Turns[0]
	if turn.State != "free" || turn.Reason != "stopped" {
		t.Errorf("turn 1 = state %q reason %q, want free stopped", turn.State, turn.Reason)
	}
	if n := len(steps.started()); n != 1 {
		t.Errorf("steps started = %d, want 1: a stopped step frees its turn and pauses the epic", n)
	}
}

func TestRunnerRejectedRateLimitFreesAndPausesCheckFailedStep(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	steps := newFakeSteps()
	steps.watchStore(s)
	var reads atomic.Int64
	runRunner(t, runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))
	waitForStarts(t, steps, 1)
	waitFor(t, &steps.changeNotice, "step-1 recorded on turn 1", func() bool { return stepOneOnTurnOne(t, s) })

	if err := s.ApplyEngine(ctx, []store.EngineOp{store.EngineRateLimited{
		ID: "step-1", Status: "rejected", Kind: "five_hour", ResetsAt: time.Unix(1700018000, 0),
	}}, claimedAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
	steps.end("step-1", store.StepRow{End: "checks_failed", Reason: "tasks[0] wrong"})
	waitFor(t, &steps.changeNotice, "the epic to be paused", func() bool { return epicOf(t, s).Paused })

	epic := epicOf(t, s)
	turn := epic.Turns[0]
	const want = "five_hour rate limit, resets 2023-11-15T03:13:20Z"
	if turn.State != "free" || turn.Reason != want {
		t.Errorf("turn 1 = state %q reason %q, want free %q", turn.State, turn.Reason, want)
	}
	if n := len(steps.started()); n != 1 {
		t.Errorf("steps started = %d, want 1: a rejected limit frees the turn with no failed turn", n)
	}
}

func TestRunnerEngineRestartedFreesTurnAndNextPassStartsNewTurn(t *testing.T) {
	t.Parallel()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	steps := newFakeSteps()
	steps.watchStore(s)
	var reads atomic.Int64
	runner := runRunner(t, runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))
	waitForStarts(t, steps, 1)
	waitFor(t, &steps.changeNotice, "step-1 recorded on turn 1", func() bool { return stepOneOnTurnOne(t, s) })

	steps.end("step-1", store.StepRow{End: "engine_restarted"})
	waitFor(t, &steps.changeNotice, "turn 1 to be freed", func() bool { return epicOf(t, s).Turns[0].State == "free" })
	runner.Pass(t.Context())
	waitForStarts(t, steps, 2)
	waitFor(t, &steps.changeNotice, "step-2 recorded on turn 2", func() bool {
		turns := epicOf(t, s).Turns
		return len(turns) == 2 && turns[1].Step == "step-2"
	})

	epic := epicOf(t, s)
	if turn := epic.Turns[0]; turn.State != "free" || turn.Reason != "engine_restarted" {
		t.Errorf("turn 1 = state %q reason %q, want free engine_restarted", turn.State, turn.Reason)
	}
	if epic.Paused || epic.Parked != "" {
		t.Errorf("epic Paused = %v Parked = %q, want neither: a restart frees without pause or park",
			epic.Paused, epic.Parked)
	}
}

func TestRunnerRefusedAgentStartFreesTurnAndParksEpicWithErrorText(t *testing.T) {
	t.Parallel()
	refusals := []struct {
		name string
		err  error
	}{
		{name: "unresolved agent", err: fmt.Errorf("resolve agent of step step-1: %w", agents.ErrUnresolved)},
		{name: "bad agent", err: enginehost.ErrBadAgent},
	}
	for _, refusal := range refusals {
		t.Run(refusal.name, func(t *testing.T) {
			t.Parallel()
			s := openRunnerStore(t)
			createRunnerEpic(t, s)
			steps := newFakeSteps()
			steps.watchStore(s)
			steps.startErr = refusal.err
			var reads atomic.Int64
			runRunner(t, runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))

			want := "start planner step: " + refusal.err.Error()
			waitFor(
				t,
				&steps.changeNotice,
				"the epic to be parked with the refusal",
				func() bool { return epicOf(t, s).Parked == want },
			)

			epic := epicOf(t, s)
			if len(epic.Turns) != 1 || epic.Turns[0].State != "free" || epic.Turns[0].Reason != want {
				t.Errorf("turns = %+v, want one free turn with reason %q", epic.Turns, want)
			}
			if n := len(steps.started()); n != 0 {
				t.Errorf("steps started = %d, want 0", n)
			}
		})
	}
}

// TestRunnerStartFailingAsTheTurnBeforeParksForTheOwner: a planner step whose start fails fails its turn, and the next
// turn's start that fails with the same error, compared normalized, frees that turn and parks the epic with the error,
// so no third turn starts. A host that does not answer fails every turn and parks nothing, since it is left to come back.
func TestRunnerStartFailingAsTheTurnBeforeParksForTheOwner(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		err   error
		parks bool
	}{
		{name: "the same error", err: errors.New("agents: read /home/x/.claude/agents: refused"), parks: true},
		{name: "a host that does not answer", err: fmt.Errorf("resolve agent: %w", holderhost.ErrUnreachable)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := openRunnerStore(t)
			createRunnerEpic(t, s)
			steps := newFakeSteps()
			steps.watchStore(s)
			steps.startErr = tc.err
			var reads atomic.Int64
			runner := runRunner(t, runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))
			failed := "start planner step: " + tc.err.Error()
			waitFor(t, &steps.changeNotice, "turn 1 to fail", func() bool {
				turns := epicOf(t, s).Turns
				return len(turns) == 1 && turns[0].State == "failed" && turns[0].Reason == failed
			})

			runner.Pass(t.Context())
			waitFor(t, &steps.changeNotice, "turn 2 to end", func() bool {
				turns := epicOf(t, s).Turns
				return len(turns) == 2 && turns[1].State != "running"
			})
			epic := epicOf(t, s)
			if !tc.parks {
				if epic.Parked != "" || epic.Turns[1].State != "failed" {
					t.Fatalf(
						"epic parked %q with turn 2 %+v, want turn 2 failed and no park",
						epic.Parked,
						epic.Turns[1],
					)
				}
				return
			}
			want := "the planner cannot start: its turn failed to start again as the turn before it did: " + failed
			if epic.Parked != want || epic.ParkClass != store.ParkClassOrchestrator {
				t.Fatalf("epic parked %q as %q, want %q as %q", epic.Parked, epic.ParkClass, want,
					store.ParkClassOrchestrator)
			}
			if turn := epic.Turns[1]; turn.State != "free" {
				t.Errorf("turn 2 = %+v, want it freed with the park", turn)
			}
			runner.Pass(t.Context())
			if turns := epicOf(t, s).Turns; len(turns) != 2 {
				t.Errorf("turns after another pass = %d, want no third turn for a parked epic", len(turns))
			}
		})
	}
}
