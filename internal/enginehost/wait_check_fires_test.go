package enginehost

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// The wait the check tests hold on duePassEpic: its words, the interval it is checked at, and how long it may stand. Its
// one condition is a file of a ref of duePassRepo.
const (
	waitCheckWords = "main"
	waitCheckEvery = 30 * time.Minute
	waitCheckMax   = 8 * time.Hour
)

// waitActionOf returns the planner's wait action on duePassEpic for the check tests' words, checked every every.
func waitActionOf(every time.Duration) store.EpicActionInput {
	return store.EpicActionInput{
		Kind: store.ActionWait, Reason: "the owner's call waits",
		Wait: store.WaitSpec{
			For:   waitCheckWords,
			Until: []store.WaitCondition{{Repository: duePassRepo, Ref: "main", Path: "docs/contract.md"}},
			Check: every, Max: waitCheckMax,
		},
	}
}

// waitCheckTrigger returns the id of the trigger check n of wait seq adds.
func waitCheckTrigger(seq, n int64) string {
	return fmt.Sprintf("wait-check:%d:%d", seq, n)
}

// pendingOf returns the pending planner actions of duePassEpic, as PendingActions reads them.
func pendingOf(t *testing.T, st *store.Store) []store.PlannerAction {
	t.Helper()
	all, err := st.PendingActions(t.Context())
	if err != nil {
		t.Fatalf("PendingActions: %v", err)
	}
	var out []store.PlannerAction
	for _, action := range all {
		if action.Epic == duePassEpic {
			out = append(out, action)
		}
	}
	return out
}

// planWait claims the first turn of duePassEpic at at, completes it with outcome wait and actions, and returns the actions
// it stored pending, in position order.
func planWait(t *testing.T, st *store.Store, at time.Time, actions ...store.EpicActionInput) []store.PlannerAction {
	t.Helper()
	turn, err := st.ClaimTurn(t.Context(), duePassEpic, at)
	if err != nil {
		t.Fatalf("ClaimTurn of the wait's turn: %v", err)
	}
	if err = st.CompleteTurn(
		t.Context(),
		duePassEpic,
		turn.Seq,
		store.PlannerTurnResult{Outcome: "wait", Actions: actions},
		at,
	); err != nil {
		t.Fatalf("CompleteTurn of the wait's turn: %v", err)
	}
	return pendingOf(t, st)
}

// carryOut carries out action at at, and fails the test when the carrying out fails.
func carryOut(t *testing.T, st *store.Store, action store.PlannerAction, at time.Time) {
	t.Helper()
	if _, err := st.CarryOutAction(t.Context(), action, at); err != nil {
		t.Fatalf("CarryOutAction of action %d: %v", action.Position, err)
	}
}

// claimCheck claims the planner turn that the check at at wakes, requires its one claimed trigger to be id, and completes
// it with actions. It returns the actions the turn stored pending, in position order.
func claimCheck(
	t *testing.T, st *store.Store, at time.Time, id string, actions ...store.EpicActionInput,
) []store.PlannerAction {
	t.Helper()
	turn, err := st.ClaimTurn(t.Context(), duePassEpic, at)
	if err != nil {
		t.Fatalf("ClaimTurn at %v: %v", at, err)
	}
	triggers, err := st.TurnTriggers(t.Context(), duePassEpic, turn.Seq)
	if err != nil {
		t.Fatalf("TurnTriggers of turn %d: %v", turn.Seq, err)
	}
	if len(triggers) != 1 || triggers[0].ID != id {
		t.Fatalf("turn %d claimed triggers %+v, want only %s", turn.Seq, triggers, id)
	}
	if err = st.CompleteTurn(
		t.Context(),
		duePassEpic,
		turn.Seq,
		store.PlannerTurnResult{Outcome: "wait", Actions: actions},
		at,
	); err != nil {
		t.Fatalf("CompleteTurn of turn %d: %v", turn.Seq, err)
	}
	return pendingOf(t, st)
}

// standingWaitOf returns the standing wait of duePassEpic, and fails the test when it holds none.
func standingWaitOf(t *testing.T, st *store.Store) store.Wait {
	t.Helper()
	wait, found, err := st.StandingWait(t.Context(), duePassEpic)
	if err != nil {
		t.Fatalf("StandingWait: %v", err)
	}
	if !found {
		t.Fatalf("epic %s holds no standing wait", duePassEpic)
	}
	return wait
}

// requireNoStandingWait fails the test when duePassEpic holds a standing wait.
func requireNoStandingWait(t *testing.T, st *store.Store) {
	t.Helper()
	if _, found, err := st.StandingWait(t.Context(), duePassEpic); err != nil || found {
		t.Fatalf("epic %s holds a standing wait = %t (error %v), want none", duePassEpic, found, err)
	}
}

// requireArmedFor fails the test when timer was armed for other than want.
func requireArmedFor(t *testing.T, timer dueDeadlineTimer, want time.Duration) {
	t.Helper()
	if timer.d != want {
		t.Fatalf("timer armed for %v, want %v", timer.d, want)
	}
}

// waitReadsStore is the DueStore of the check tests: the store, whose StandingWaits reads the standing waits and then sends
// on reads, and waits there until the test receives. So a test that receives knows the pass has finished reading the waits,
// and no read of the store is still running when the test goes on, so stopping the rig cannot cancel one.
type waitReadsStore struct {
	*store.Store
	reads chan struct{}
}

// StandingWaits reads the standing waits of the store, then sends on reads, unless ctx ends first.
func (w waitReadsStore) StandingWaits(ctx context.Context) ([]store.Wait, error) {
	waits, err := w.Store.StandingWaits(ctx)
	select {
	case w.reads <- struct{}{}:
	case <-ctx.Done():
	}
	return waits, err
}

// waitCheckRig is a DuePass that its Run drives over a fake clock and fake timers. Each check it makes is sent on checked.
// Each pass waits on reads where it reads the standing waits, so a test that receives there knows where the pass stands.
type waitCheckRig struct {
	clock   *dueDeadlineClock
	timers  *dueDeadlineTimers
	checked chan []string
	reads   chan struct{}
	cancel  context.CancelFunc
	done    chan struct{}
}

// waitCheckStart runs a DuePass over st on its own goroutine, its clock reading start. The test's end stops it.
func waitCheckStart(t *testing.T, st *store.Store, start time.Time) *waitCheckRig {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	rig := &waitCheckRig{
		clock:   &dueDeadlineClock{now: start},
		timers:  &dueDeadlineTimers{armed: make(chan dueDeadlineTimer, 8)},
		checked: make(chan []string, 8),
		reads:   make(chan struct{}),
		cancel:  cancel,
		done:    make(chan struct{}),
	}
	pass := NewDuePass(DuePassConfig{
		Store: waitReadsStore{Store: st, reads: rig.reads}, Steps: &scriptedDueSteps{}, Now: rig.clock.read,
		NewTimer: rig.timers.newTimer,
		Checked: func(epics []string) {
			select {
			case rig.checked <- epics:
			case <-ctx.Done():
			}
		},
	})
	go func() {
		defer close(rig.done)
		pass.Run(ctx)
	}()
	t.Cleanup(rig.stop)
	return rig
}

// stop cancels Run and waits for it to return. Once it has, each pass Run made, and each timer it armed, is done.
func (r *waitCheckRig) stop() {
	r.cancel()
	<-r.done
}

// awaitPass receives the read of the next pass, which reads the standing waits. It fails the test when Run returns first.
func (r *waitCheckRig) awaitPass(t *testing.T) {
	t.Helper()
	select {
	case <-r.reads:
	case <-r.done:
		t.Fatal("Run returned before the pass the test waits for")
	}
}

// awaitArmed receives the next timer the rig arms. It fails the test when Run returns first.
func (r *waitCheckRig) awaitArmed(t *testing.T) dueDeadlineTimer {
	t.Helper()
	select {
	case timer := <-r.timers.armed:
		return timer
	case <-r.done:
		t.Fatal("Run returned before it armed the timer the test waits for")
		return dueDeadlineTimer{}
	}
}

// awaitCheck receives the epics of the next check the rig's pass made. It fails the test when Run returns first.
func (r *waitCheckRig) awaitCheck(t *testing.T) []string {
	t.Helper()
	select {
	case epics := <-r.checked:
		return epics
	case <-r.done:
		t.Fatal("Run returned before the check the test waits for")
		return nil
	}
}

// fire sets the clock to at, fires timer, and receives the read of the pass the fire wakes.
func (r *waitCheckRig) fire(t *testing.T, timer dueDeadlineTimer, at time.Time) {
	t.Helper()
	r.clock.set(at)
	timer.fire <- time.Time{}
	r.awaitPass(t)
}

// requireNoCheck fails the test when the rig made a check the test has not received.
func (r *waitCheckRig) requireNoCheck(t *testing.T) {
	t.Helper()
	select {
	case epics := <-r.checked:
		t.Fatalf("check of epics %v, want none", epics)
	default:
	}
}

// requireNoTimer fails the test when the rig armed a timer the test has not received.
func (r *waitCheckRig) requireNoTimer(t *testing.T) {
	t.Helper()
	select {
	case timer := <-r.timers.armed:
		t.Fatalf("timer armed for %v, want none", timer.d)
	default:
	}
}

// TestWaitCheckFires covers R9: the due pass's one timer checks each standing wait at its interval, from the times the
// store holds, so a wait is checked as often as it says and again after a restart.
func TestWaitCheckFires(t *testing.T) {
	t.Parallel()

	t.Run("four_checks_in_two_hours", func(t *testing.T) {
		t.Parallel()
		st, _ := openStore(t)
		createDuePassEpic(t, st)
		start := time.Unix(duePassStamp, 0)
		planWait(t, st, start, waitActionOf(waitCheckEvery))
		carryOut(t, st, pendingOf(t, st)[0], start)
		rig := waitCheckStart(t, st, start)
		rig.awaitPass(t)
		timer := rig.awaitArmed(t)

		for n := int64(1); n <= 4; n++ {
			due := start.Add(time.Duration(n) * waitCheckEvery)
			requireArmedFor(t, timer, waitCheckEvery)
			// A second before the check the timer fires: nothing is due, so nothing is checked, and the second left is armed.
			rig.fire(t, timer, due.Add(-time.Second))
			timer = rig.awaitArmed(t)
			requireArmedFor(t, timer, time.Second)
			rig.requireNoCheck(t)

			rig.fire(t, timer, due)
			if epics := rig.awaitCheck(t); !slices.Equal(epics, []string{duePassEpic}) {
				t.Fatalf("check at %v of epics %v, want %s", due, epics, duePassEpic)
			}
			claimCheck(t, st, due, waitCheckTrigger(1, n))
			timer = rig.awaitArmed(t)
		}

		requireArmedFor(t, timer, waitCheckEvery)
		rig.requireNoCheck(t)
		if got := standingWaitOf(t, st); got.Checks != 4 || !got.NextCheck.Equal(start.Add(150*time.Minute)) {
			t.Fatalf("wait after four checks: checks %d next check %v, want 4 and %v", got.Checks, got.NextCheck,
				start.Add(150*time.Minute))
		}
	})

	t.Run("no_action_keeps_next_check", func(t *testing.T) {
		t.Parallel()
		st, _ := openStore(t)
		createDuePassEpic(t, st)
		start := time.Unix(duePassStamp, 0)
		planWait(t, st, start, waitActionOf(waitCheckEvery))
		carryOut(t, st, pendingOf(t, st)[0], start)
		rig := waitCheckStart(t, st, start)
		rig.awaitPass(t)
		timer := rig.awaitArmed(t)

		due := start.Add(waitCheckEvery)
		rig.fire(t, timer, due)
		if epics := rig.awaitCheck(t); !slices.Equal(epics, []string{duePassEpic}) {
			t.Fatalf("check at %v of epics %v, want %s", due, epics, duePassEpic)
		}
		before := standingWaitOf(t, st)
		claimCheck(t, st, due, waitCheckTrigger(1, 1))
		if got := pendingOf(t, st); len(got) != 0 {
			t.Fatalf("pending actions after a turn with no action = %+v, want none", got)
		}
		if after := standingWaitOf(t, st); !after.NextCheck.Equal(before.NextCheck) || after.Checks != before.Checks {
			t.Fatalf("wait after a turn with no action: checks %d next check %v, want checks %d next check %v",
				after.Checks, after.NextCheck, before.Checks, before.NextCheck)
		}
		requireArmedFor(t, rig.awaitArmed(t), waitCheckEvery)
	})

	t.Run("ended_wait_stops_checks", func(t *testing.T) {
		t.Parallel()
		st, _ := openStore(t)
		createDuePassEpic(t, st)
		start := time.Unix(duePassStamp, 0)
		planWait(t, st, start, waitActionOf(waitCheckEvery))
		carryOut(t, st, pendingOf(t, st)[0], start)
		rig := waitCheckStart(t, st, start)
		rig.awaitPass(t)
		timer := rig.awaitArmed(t)

		due := start.Add(waitCheckEvery)
		rig.fire(t, timer, due)
		if epics := rig.awaitCheck(t); !slices.Equal(epics, []string{duePassEpic}) {
			t.Fatalf("check at %v of epics %v, want %s", due, epics, duePassEpic)
		}
		timer = rig.awaitArmed(t)
		requireArmedFor(t, timer, waitCheckEvery)
		// The turn the check wakes returns a close of the epic, which the planner's action carries out before the next
		// check is due. The close ends the wait, so the check due then fires nothing.
		closing := store.EpicActionInput{Kind: store.ActionCloseEpic, Close: "abandoned", Reason: "the work is dropped"}
		actions := claimCheck(t, st, due, waitCheckTrigger(1, 1), closing)
		if len(actions) != 1 {
			t.Fatalf("pending actions after the check's turn = %+v, want the close", actions)
		}
		carryOut(t, st, actions[0], due.Add(15*time.Minute))
		requireNoStandingWait(t, st)

		rig.fire(t, timer, start.Add(2*waitCheckEvery))
		rig.stop()
		rig.requireNoCheck(t)
		rig.requireNoTimer(t)
		requireNoStandingWait(t, st)
	})

	t.Run("replaced_wait_stops_checks", func(t *testing.T) {
		t.Parallel()
		st, _ := openStore(t)
		createDuePassEpic(t, st)
		start := time.Unix(duePassStamp, 0)
		actions := planWait(t, st, start, waitActionOf(waitCheckEvery), waitActionOf(20*time.Minute))
		carryOut(t, st, actions[0], start)
		carryOut(t, st, actions[1], start.Add(10*time.Minute))
		rig := waitCheckStart(t, st, start.Add(10*time.Minute))
		rig.awaitPass(t)
		// The replacement keeps the first wait's start, so its first check is start plus 20 minutes, not the first wait's 30.
		timer := rig.awaitArmed(t)
		requireArmedFor(t, timer, 10*time.Minute)

		rig.fire(t, timer, start.Add(20*time.Minute))
		if epics := rig.awaitCheck(t); !slices.Equal(epics, []string{duePassEpic}) {
			t.Fatalf("check of epics %v, want %s", epics, duePassEpic)
		}
		timer = rig.awaitArmed(t)
		requireArmedFor(t, timer, 20*time.Minute)
		claimCheck(t, st, start.Add(20*time.Minute), waitCheckTrigger(2, 1))

		rig.fire(t, timer, start.Add(40*time.Minute))
		if epics := rig.awaitCheck(t); !slices.Equal(epics, []string{duePassEpic}) {
			t.Fatalf("check of epics %v, want %s", epics, duePassEpic)
		}
		timer = rig.awaitArmed(t)
		requireArmedFor(t, timer, 20*time.Minute)
		claimCheck(t, st, start.Add(40*time.Minute), waitCheckTrigger(2, 2))
		rig.requireNoCheck(t)
	})

	t.Run("closed_epic_stops_checks", func(t *testing.T) {
		t.Parallel()
		st, _ := openStore(t)
		createDuePassEpic(t, st)
		start := time.Unix(duePassStamp, 0)
		planWait(t, st, start, waitActionOf(waitCheckEvery))
		carryOut(t, st, pendingOf(t, st)[0], start)
		rig := waitCheckStart(t, st, start)
		rig.awaitPass(t)
		timer := rig.awaitArmed(t)

		due := start.Add(waitCheckEvery)
		rig.fire(t, timer, due)
		if epics := rig.awaitCheck(t); !slices.Equal(epics, []string{duePassEpic}) {
			t.Fatalf("check at %v of epics %v, want %s", due, epics, duePassEpic)
		}
		timer = rig.awaitArmed(t)
		claimCheck(t, st, due, waitCheckTrigger(1, 1))

		if _, err := st.CloseEpic(
			t.Context(), duePassEpic, "abandoned", "", store.CloserOwner, store.Maker{By: store.MakerOwner},
			due.Add(15*time.Minute),
		); err != nil {
			t.Fatalf("CloseEpic: %v", err)
		}
		rig.fire(t, timer, start.Add(2*waitCheckEvery))
		rig.stop()
		rig.requireNoCheck(t)
		rig.requireNoTimer(t)
		requireNoStandingWait(t, st)
	})

	t.Run("restart_fires_once", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "orrery.db")
		storetest.Seed(t, path)
		first, err := store.Open(t.Context(), path, storetest.NoSync())
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		createDuePassEpic(t, first)
		start := time.Unix(duePassStamp, 0)
		planWait(t, first, start, waitActionOf(waitCheckEvery))
		carryOut(t, first, pendingOf(t, first)[0], start)
		rig := waitCheckStart(t, first, start)
		rig.awaitPass(t)
		timer := rig.awaitArmed(t)
		due := start.Add(waitCheckEvery)
		rig.fire(t, timer, due)
		if epics := rig.awaitCheck(t); !slices.Equal(epics, []string{duePassEpic}) {
			t.Fatalf("check at %v of epics %v, want %s", due, epics, duePassEpic)
		}
		claimCheck(t, first, due, waitCheckTrigger(1, 1))
		rig.awaitArmed(t)
		rig.stop()
		if err = first.Close(); err != nil {
			t.Fatalf("close the store: %v", err)
		}

		// The stored next check is start plus 60 minutes. The clock is 130 minutes in, so the check fires once at the
		// restart, and the next check is 30 minutes after that fire.
		second, err := store.Open(t.Context(), path, storetest.NoSync())
		if err != nil {
			t.Fatalf("reopen the store: %v", err)
		}
		t.Cleanup(func() {
			if err := second.Close(); err != nil {
				t.Errorf("store Close: %v", err)
			}
		})
		restart := start.Add(130 * time.Minute)
		again := waitCheckStart(t, second, restart)
		again.awaitPass(t)
		if epics := again.awaitCheck(t); !slices.Equal(epics, []string{duePassEpic}) {
			t.Fatalf("check after the restart of epics %v, want %s", epics, duePassEpic)
		}
		requireArmedFor(t, again.awaitArmed(t), 30*time.Minute)
		again.requireNoCheck(t)
		claimCheck(t, second, restart, waitCheckTrigger(1, 2))
		if got := standingWaitOf(t, second); got.Checks != 2 || !got.NextCheck.Equal(restart.Add(waitCheckEvery)) {
			t.Fatalf("wait after the restart's check: checks %d next check %v, want 2 and %v", got.Checks,
				got.NextCheck, restart.Add(waitCheckEvery))
		}
	})
}
