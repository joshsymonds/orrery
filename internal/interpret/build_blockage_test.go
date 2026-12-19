package interpret

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/store"
)

type unreadableBuild struct{ *store.Store }

func (unreadableBuild) NodeCheck(context.Context, string) (store.NodeCheck, error) {
	return store.NodeCheck{}, errors.New("capture receipt unavailable")
}

func TestBuildReadFailureWakesPlannerOnce(t *testing.T) {
	t.Parallel()
	s, _ := openNodeStore(t)
	checkBuildBlockage(t, s, unreadableBuild{s}, "capture receipt unavailable")
}

func TestBuildMissingChecksWakesPlannerOnce(t *testing.T) {
	t.Parallel()
	s, _ := openNodeStore(t)
	checkBuildBlockage(t, s, s, "no checks to run an ordinary capture")
}

func checkBuildBlockage(t *testing.T, s *store.Store, builderStore build.Store, problem string) {
	t.Helper()
	ctx := t.Context()
	repo, base := nodeRepo(t)
	createBuildEpic(t, s, driveHeld, "", repo, base)
	pass := func(wantWake bool) {
		rig := newDriveRig(t, s, nil, nil)
		rig.runner.builder = build.New(build.Config{Store: builderStore, Now: runClock})
		defer s.ListenEpicsChanged(rig.runner.Wake)()
		rig.pass(ctx, driveHeld)
		if got := rig.runner.takeWoken(); (len(got) > 0) != wantWake {
			t.Fatalf("wake after drive: %v, want wake %v", got, wantWake)
		}
	}
	pass(true)
	rig := newDriveRig(t, s, nil, nil)
	rig.runner.builder = build.New(build.Config{Store: builderStore, Now: runClock})
	rig.runner.planner = &claimingPlanner{fakePlanner: &fakePlanner{}, t: t, store: s, claims: true}
	rig.pass(ctx, driveHeld)
	epic, err := s.Epic(ctx, driveHeld)
	if err != nil || len(epic.Turns) != 2 || epic.Turns[1].State != "running" {
		t.Fatalf("the interpreter did not give the planner its turn: %+v %v", epic.Turns, err)
	}
	turn := epic.Turns[1]
	triggers, err := s.TurnTriggers(ctx, driveHeld, turn.Seq)
	if err != nil || len(triggers) != 1 {
		t.Fatalf("want one digest: %+v, %v", triggers, err)
	}
	for _, part := range []string{"T1", "T2", base, problem} {
		if !strings.Contains(triggers[0].Cause, part) {
			t.Fatalf("missing %s in %s", part, triggers[0].Cause)
		}
	}
	if err = s.CompleteTurn(
		ctx,
		driveHeld,
		turn.Seq,
		store.PlannerTurnResult{Outline: "Investigated", Outcome: "wait"},
		runClock(),
	); err != nil {
		t.Fatal(err)
	}
	pass(false)
	if _, err = s.ClaimTurn(ctx, driveHeld, runClock()); !errors.Is(err, store.ErrNotClaimable) {
		t.Fatalf("restart replayed blockage: %v", err)
	}
}

func TestBuildBlockDirectorDelivery(t *testing.T) {
	t.Parallel()
	for _, failed := range []bool{false, true} {
		s := deliveryHoldWorld(t)
		ctx := t.Context()
		const id = heldStartPredecessor
		finish := func(plan store.PlannerTurnResult) {
			t.Helper()
			turn, err := s.ClaimTurn(ctx, id, runClock())
			if err != nil {
				t.Fatal(err)
			}
			if err = s.CompleteTurn(ctx, id, turn.Seq, plan, runClock()); err != nil {
				t.Fatal(err)
			}
		}
		finish(runPlan("work"))
		observe := func(problem string) {
			t.Helper()
			seq, err := s.StartHostCall(ctx, store.HostCall{Epic: id, Call: "run build"}, runClock())
			if err != nil {
				t.Fatal(err)
			}
			report := store.BuildPass{
				Tasks: []store.BuildObservation{
					{Task: 1, Position: "red-1", Problem: problem, Base: runBase},
					{Task: 2, Position: "red-2", Problem: problem, Base: runBase},
				},
			}
			if err = s.EndHostCall(
				ctx,
				id,
				seq,
				store.HostCallEnd{Outcome: store.HostCallDone, Build: &report},
				runClock(),
			); err != nil {
				t.Fatal(err)
			}
		}
		events := func(n int) []store.DesignEvent {
			t.Helper()
			got, err := s.DesignEvents(ctx)
			if err != nil || len(got) != n {
				t.Fatalf("want %d Director events, got %+v %v", n, got, err)
			}
			return got
		}
		observe("missing claim")
		events(0)
		woken := false
		s.OnCallerEvent(func() { woken = true })
		if failed {
			turn, err := s.ClaimTurn(ctx, id, runClock())
			if err != nil {
				t.Fatal(err)
			}
			if err = s.FailTurn(ctx, id, turn.Seq, "cannot start planner", runClock()); err != nil {
				t.Fatal(err)
			}
		} else {
			finish(store.PlannerTurnResult{Outline: "Investigated", Outcome: "wait"})
			woken = false
			observe("still missing claim")
		}
		if !woken {
			t.Fatal("no caller wake for Director")
		}
		if tells, err := s.UndeliveredTells(ctx); err != nil || len(tells) != 0 {
			t.Fatalf("build leaked to steerer or owner: %v %v", tells, err)
		}
		wake := events(1)[0]
		if wake.Recipient.ID != heldStartWriter || !strings.Contains(wake.Line.Words, "missing claim") ||
			!strings.Contains(wake.Line.Words, "T2") ||
			!strings.Contains(wake.Line.Words, "plan_get") {
			t.Fatalf("wrong route or digest: %+v", wake)
		}
		if err := s.MarkCallerEvent(ctx, wake.ID, heldStartWriter, runClock()); err != nil {
			t.Fatal(err)
		}
		woken = false
		observe("same problem, different wording")
		if woken {
			t.Fatal("a duplicate observation woke the caller")
		}
		events(0)
		if err := s.ApplyEngine(
			ctx,
			[]store.EngineOp{store.EngineAdd{ID: "replacement", Dir: runRepo, State: "idle"}},
			runClock(),
		); err != nil {
			t.Fatal(err)
		}
		if err := s.ContinueDesign(ctx, wake.Line.Design, "replacement", runClock()); err != nil {
			t.Fatal(err)
		}
		if next := events(1)[0]; next.ID != wake.ID || next.Recipient.ID != "replacement" {
			t.Fatalf("wrong continued Director: %+v", next)
		}
		observe("")
		events(0)
		observe("missing claim")
		finish(store.PlannerTurnResult{Outline: "Investigated again", Outcome: "wait"})
		observe("missing claim")
		if events(1)[0].ID == wake.ID {
			t.Fatal("recurrence reused event")
		}
		if err := s.EndEpic(ctx, id, store.PhaseStopped, "stopped", nil, runClock()); err != nil {
			t.Fatal(err)
		}
		events(0)
	}
}
