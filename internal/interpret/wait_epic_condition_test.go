package interpret

import (
	"context"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// The epics of the wait condition tests: waitCondWaiter holds a standing wait whose one condition names
// waitCondWatched, the epic a test moves.
const (
	waitCondWaiter  = "orrery-3d4e5f6/wait-waiter"
	waitCondWatched = "orrery-3d4e5f6/wait-watched"
)

// waitCondWakeAt is the time of the wake that a test gives the watched epic's move: 30 minutes after runClock, so the
// wait's 2 hour deadline, which starts at runClock, has 1h30m0s left.
func waitCondWakeAt() time.Time {
	return runClock().Add(30 * time.Minute)
}

// waitCondCause is the cause of the wait trigger a wake at waitCondWakeAt adds for the watched epic seen at phase.
func waitCondCause(phase string) string {
	return fmt.Sprintf(
		`Waiting for "main", and its condition {epic: %s} holds: the epic is %s. 1h30m0s left to the deadline.`,
		waitCondWatched, phase)
}

// waitCondStore returns a store holding the waiter and the watched epic, both open at runPhase, and the waiter's
// standing wait on the watched epic.
func waitCondStore(t *testing.T) *store.Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	s, err := store.Open(context.Background(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	flowWakeCreate(t, s, waitCondWaiter)
	flowWakeCreate(t, s, waitCondWatched)
	waitCondSeed(t, path)
	return s
}

// waitCondSeed writes the waiter's standing wait as a planner turn's wait action stores it: seq 1, decided by
// action-1-0, begun at runClock with a check of 30 minutes and a max of 2 hours, whose one condition names the watched
// epic. No planner action in this tree takes a wait, so the test writes the row through its own connection to the store
// file.
func waitCondSeed(t *testing.T, path string) {
	t.Helper()
	db, err := pgtest.Open(t, path)
	if err != nil {
		t.Fatalf("open the store file: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close the store file: %v", err)
		}
	}()
	start := runClock().Unix()
	until := fmt.Sprintf(`[{"epic":%q}]`, waitCondWatched)
	if _, err = pgtest.ExecContext(
		t.Context(),
		db,
		`INSERT INTO epic_waits (epic, seq, words, until, decision, start, check_every, max_wait, next_check, deadline, state)
		VALUES ($1, 1, 'main', $2, 'action-1-0', $3, 1800, 7200, $4, $5, 'standing')`,
		waitCondWaiter,
		until,
		start,
		start+1800,
		start+7200,
	); err != nil {
		t.Fatalf("insert the standing wait of %s: %v", waitCondWaiter, err)
	}
}

// startWaitRig starts the rig's runner with no store write wired to a wake: a test wakes the runner for the epic it
// moved (waitCondWake), so the only wake is the one the test names. It waits for the start pass, which passes every
// epic once.
func startWaitRig(t *testing.T, s *store.Store) *flowWakeRig {
	t.Helper()
	rig := newFlowWakeRig(t, s)
	go func() {
		rig.runner.Run(rig.ctx)
		close(rig.done)
	}()
	rig.awaitPass()
	return rig
}

// waitCondWake wakes the runner for epic, the epic a test moved, and waits for the pass the wake gives.
func waitCondWake(rig *flowWakeRig, epic string) {
	rig.runner.Wake([]string{epic})
	rig.awaitPass()
}

// waitCondMove moves the watched epic to phase in one store write: a closed phase by an owner's close as shipped, and
// any other phase by ending the epic at it.
func waitCondMove(t *testing.T, s *store.Store, phase string) {
	t.Helper()
	ctx := context.Background()
	var err error
	if store.IsClosedPhase(phase) {
		_, err = s.CloseEpic(
			ctx, waitCondWatched, "shipped", "", store.CloserOwner, store.Maker{By: store.MakerOwner}, runClock())
	} else {
		err = s.EndEpic(ctx, waitCondWatched, phase, "moved by the test", nil, runClock())
	}
	if err != nil {
		t.Fatalf("move epic %s to %s: %v", waitCondWatched, phase, err)
	}
}

// waitTriggersOf returns the wait triggers of the waiter, whose ids start with wait, in the order the store lists them.
func waitTriggersOf(t *testing.T, s *store.Store) []store.EpicTrigger {
	t.Helper()
	history, err := s.EpicHistory(context.Background(), waitCondWaiter)
	if err != nil {
		t.Fatalf("EpicHistory of %s: %v", waitCondWaiter, err)
	}
	var out []store.EpicTrigger
	for _, trigger := range history.Triggers {
		if strings.HasPrefix(trigger.ID, "wait") {
			out = append(out, trigger)
		}
	}
	return out
}

// waitCondStanding returns the standing wait of the waiter, and fails the test when it holds none.
func waitCondStanding(t *testing.T, s *store.Store) store.Wait {
	t.Helper()
	wait, found, err := s.StandingWait(context.Background(), waitCondWaiter)
	if err != nil {
		t.Fatalf("StandingWait of %s: %v", waitCondWaiter, err)
	}
	if !found {
		t.Fatalf("epic %s holds no standing wait", waitCondWaiter)
	}
	return wait
}

// waitCondWantWake checks that the waiter has exactly one wait trigger, wait:1:1, pending with the cause of a wake for
// the watched epic seen at phase, and that its standing wait has counted one wake.
func waitCondWantWake(t *testing.T, s *store.Store, phase string) {
	t.Helper()
	got := waitTriggersOf(t, s)
	if len(got) != 1 || got[0].ID != "wait:1:1" || got[0].State != "pending" || got[0].Cause != waitCondCause(phase) {
		t.Fatalf("wait triggers of %s = %+v, want one pending wait:1:1 with cause %q", waitCondWaiter, got,
			waitCondCause(phase))
	}
	if wakes := waitCondStanding(t, s).Wakes; wakes != 1 {
		t.Errorf("wakes of the standing wait = %d, want 1", wakes)
	}
}

// TestWaitConditionWakesOnEpics checks that a standing wait whose condition names an epic wakes the planner of its own
// epic when the named epic's phase holds the condition: each holding phase does, a wake that names only the moved epic
// does whether that epic is open or closed, and the same sight wakes the planner once. It also checks what an owner's
// retry does to a standing wait: it ends the wait, and when the retry is refused, it adds the trigger that wakes the
// planner instead. Each epic moved is named by its own wake, and the runner's clock is the fake clock of the rig.
func TestWaitConditionWakesOnEpics(t *testing.T) {
	t.Parallel()

	// each_phase_holds: a condition that sees the watched epic at runPhase wakes nothing, and once the epic is in each
	// holding phase, a wake naming it adds the one wait trigger.
	t.Run("each_phase_holds", func(t *testing.T) {
		t.Parallel()
		for _, phase := range []string{
			phaseReleased, phaseDone, phaseEndedWithGaps, store.PhaseClosedShipped,
		} {
			t.Run(phase, func(t *testing.T) {
				t.Parallel()
				s := waitCondStore(t)
				rig := startWaitRig(t, s)
				defer rig.stop()
				rig.clock.Set(waitCondWakeAt())
				waitCondWake(rig, waitCondWatched)
				if got := waitTriggersOf(t, s); len(got) != 0 {
					t.Fatalf("wait triggers of %s while %s is at %s = %+v, want none", waitCondWaiter, waitCondWatched,
						runPhase, got)
				}
				waitCondMove(t, s, phase)
				waitCondWake(rig, waitCondWatched)
				waitCondWantWake(t, s, phase)
			})
		}
	})

	// wake_naming_other_epic: the wake names only the watched epic, which is not the waiter, and the wait is judged on it.
	// The wait stands after its wake, since only the planner's action ends it, and the sight is recorded in it.
	t.Run("wake_naming_other_epic", func(t *testing.T) {
		t.Parallel()
		s := waitCondStore(t)
		rig := startWaitRig(t, s)
		defer rig.stop()
		rig.clock.Set(waitCondWakeAt())
		waitCondMove(t, s, phaseReleased)
		waitCondWake(rig, waitCondWatched)
		waitCondWantWake(t, s, phaseReleased)
		if wait := waitCondStanding(t, s); !wait.SawPhase(0, phaseReleased) {
			t.Errorf("seen of the standing wait = %v, want the sight of %s at %s",
				wait.Seen, waitCondWatched, phaseReleased)
		}
	})

	// wake_naming_closed_epic: the watched epic is closed, so the wake names an epic that no open-epic pass walks, and the
	// wait is still judged.
	t.Run("wake_naming_closed_epic", func(t *testing.T) {
		t.Parallel()
		s := waitCondStore(t)
		rig := startWaitRig(t, s)
		defer rig.stop()
		rig.clock.Set(waitCondWakeAt())
		waitCondMove(t, s, store.PhaseClosedShipped)
		waitCondWake(rig, waitCondWatched)
		waitCondWantWake(t, s, store.PhaseClosedShipped)
	})

	// once_per_sight: after the wake for a sight, a later wake that names the same epic, with the same phase and a later
	// clock, adds no trigger and counts no wake.
	t.Run("once_per_sight", func(t *testing.T) {
		t.Parallel()
		s := waitCondStore(t)
		rig := startWaitRig(t, s)
		defer rig.stop()
		rig.clock.Set(waitCondWakeAt())
		waitCondMove(t, s, phaseReleased)
		waitCondWake(rig, waitCondWatched)
		waitCondWantWake(t, s, phaseReleased)
		rig.clock.Set(waitCondWakeAt().Add(time.Hour))
		waitCondWake(rig, waitCondWatched)
		waitCondWantWake(t, s, phaseReleased)
	})

	// retry_ends_wait: the waiter is parked, so its owner's retry is carried out as it always is, and the retry also ends
	// the standing wait. No wait trigger is added, since the retry was not refused.
	t.Run("retry_ends_wait", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := waitCondStore(t)
		rig := startWaitRig(t, s)
		defer rig.stop()
		flowWakePark(t, s, waitCondWaiter)
		if err := s.RetryEpic(ctx, waitCondWaiter, store.Maker{By: store.MakerOwner}, waitCondWakeAt()); err != nil {
			t.Fatalf("RetryEpic of a parked epic with a standing wait: %v", err)
		}
		if _, found, err := s.StandingWait(ctx, waitCondWaiter); err != nil || found {
			t.Errorf("standing wait after the retry = %t (error %v), want it ended", found, err)
		}
		if parked := waitCondRow(t, s, waitCondWaiter).Parked; parked != "" {
			t.Errorf("park of %s after the retry = %q, want none", waitCondWaiter, parked)
		}
		waitCondWake(rig, waitCondWaiter)
		if got := waitTriggersOf(t, s); len(got) != 0 {
			t.Errorf("wait triggers of %s after the retry = %+v, want none", waitCondWaiter, got)
		}
	})

	// retry_unparked_adds_wait_retry: the waiter is not parked, so the retry is refused as it always is. With a standing
	// wait, the refusal instead ends the wait, adds the pending trigger wait-retry:1 that wakes the planner, and records
	// the retry.
	t.Run("retry_unparked_adds_wait_retry", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := waitCondStore(t)
		rig := startWaitRig(t, s)
		defer rig.stop()
		if err := s.RetryEpic(ctx, waitCondWaiter, store.Maker{By: store.MakerOwner}, waitCondWakeAt()); err != nil {
			t.Fatalf("RetryEpic of an unparked epic with a standing wait: %v, want the wait-retry trigger instead", err)
		}
		if _, found, err := s.StandingWait(ctx, waitCondWaiter); err != nil || found {
			t.Errorf("standing wait after the retry = %t (error %v), want it ended", found, err)
		}
		want := fmt.Sprintf(
			`Retry by the owner ended the wait for "main", and changed nothing: epic %s is not parked.`, waitCondWaiter)
		got := waitTriggersOf(t, s)
		if len(got) != 1 || got[0].ID != "wait-retry:1" || got[0].State != "pending" || got[0].Cause != want {
			t.Fatalf("wait triggers of %s = %+v, want one pending wait-retry:1 with cause %q",
				waitCondWaiter, got, want)
		}
		history, err := s.EpicHistory(ctx, waitCondWaiter)
		if err != nil {
			t.Fatalf("EpicHistory of %s: %v", waitCondWaiter, err)
		}
		var retries int
		for _, action := range history.Actions {
			if action.Kind == store.ActionRetry {
				retries++
			}
		}
		if retries != 1 {
			t.Errorf("retry actions of %s = %d, want 1", waitCondWaiter, retries)
		}
		waitCondWake(rig, waitCondWaiter)
		if again := waitTriggersOf(t, s); len(again) != 1 {
			t.Errorf("wait triggers of %s after the wake = %+v, want the one wait-retry trigger", waitCondWaiter, again)
		}
	})
}

// waitCondRow returns the stored row of epic, and fails the test when no row holds it.
func waitCondRow(t *testing.T, s *store.Store, epic string) store.ChangeRow {
	t.Helper()
	epics, err := s.Epics(context.Background())
	if err != nil {
		t.Fatalf("Epics: %v", err)
	}
	for _, row := range epics {
		if row.ID == epic {
			return row
		}
	}
	t.Fatalf("no epic %s", epic)
	return store.ChangeRow{}
}
