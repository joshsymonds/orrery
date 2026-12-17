package interpret

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// waitStallCheck is how far the fake clock moves on each pass of the wait tests, so each pass is a check of the wait
// later than the last.
const waitStallCheck = 30 * time.Minute

// fakeClock is the runner's clock in the wait tests. It reads at, and the test moves it on by advance, so no real clock
// is read. The runner reads it from the goroutine of each ref read as well as from its pass, so mu guards at.
type fakeClock struct {
	mu sync.Mutex
	at time.Time
}

// now returns the time the clock reads.
func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

// advance moves the clock on by d.
func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

// waitStallPlan is the planner return of the test epic's turn that holds the epic for a wait: its one action is a wait
// for the owner's call, on a ref of the test repository, checked every waitStallCheck.
func waitStallPlan() store.PlannerTurnResult {
	return store.PlannerTurnResult{Outcome: "wait", Outline: "wait", Actions: []store.EpicActionInput{{
		Kind: store.ActionWait, Reason: "the owner's call waits",
		Wait: store.WaitSpec{
			For:   "the owner's call",
			Until: []store.WaitCondition{{Repository: runRepo, Ref: "main", Path: "docs/contract.md"}},
			Check: waitStallCheck, Max: 8 * time.Hour,
		},
	}}}
}

// waitStallRefs is the WaitRefs of the wait tests: each read of the wait's ref condition sees the path not there yet, so
// the wait stands without its condition holding and wakes no planner.
type waitStallRefs struct{}

// Read sees the condition not held.
func (waitStallRefs) Read(context.Context, store.ChangeRow, store.WaitCondition) (RefSight, error) {
	return RefSight{Detail: "refs/heads/main has no path docs/contract.md"}, nil
}

// carryOutWait carries out each pending planner action, as the planner's pass does, at at.
func carryOutWait(t *testing.T, s *store.Store, at time.Time) {
	t.Helper()
	ctx := context.Background()
	actions, err := s.PendingActions(ctx)
	if err != nil {
		t.Fatalf("PendingActions: %v", err)
	}
	for _, action := range actions {
		if _, err = s.CarryOutAction(ctx, action, at); err != nil {
			t.Fatalf("CarryOutAction: %v", err)
		}
	}
}

// requireHoldsWait fails the test unless the test epic holds a standing wait, and the flow the runner reads says so.
func requireHoldsWait(t *testing.T, s *store.Store) {
	t.Helper()
	ctx := context.Background()
	if _, found, err := s.StandingWait(ctx, runEpic); err != nil || !found {
		t.Fatalf("StandingWait = %t, %v; want the test epic to hold a standing wait", found, err)
	}
	flow, err := s.EpicFlow(ctx, runEpic)
	if err != nil || !flow.Waiting {
		t.Fatalf("EpicFlow.Waiting = %t, %v; want the flow of the test epic to read its wait", flow.Waiting, err)
	}
}

// newWaitPlanRig returns a rig whose test epic holds a standing wait while its plan run runs. Its first pass starts the
// plan run and gives the planner its first turn, which holds the epic for the wait, and the wait is carried out at the
// clock's time. The runner reads the store through wake, so a test can change what the flow reads.
func newWaitPlanRig(t *testing.T, clock *fakeClock) stallRig {
	t.Helper()
	ctx := context.Background()
	s := openRunStore(t)
	createRunEpic(t, s, planBuildPin())
	wake := &stallWakeStore{Store: s}
	planner := &claimingPlanner{fakePlanner: &fakePlanner{known: []string{runEpic}}, t: t, store: s, claims: true}
	runner := New(Config{
		Store: wake, Planner: planner, Builder: &fakeBuilder{}, WaitRefs: waitStallRefs{}, Now: clock.now,
	})
	runner.Pass(ctx)
	if !hasRunningPlan(runsOf(t, s)) {
		t.Fatal("the pass that starts the plan run left no plan run running")
	}
	turns, err := s.RunningTurns(ctx)
	if err != nil || len(turns) != 1 {
		t.Fatalf("running turns after the first pass = %v, %v; want the first turn", turns, err)
	}
	if err = s.CompleteTurn(ctx, runEpic, turns[0].Seq, waitStallPlan(), clock.now()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	planner.claims = false
	carryOutWait(t, s, clock.now())
	requireHoldsWait(t, s)
	return stallRig{store: s, wake: wake, planner: planner, runner: runner}
}

// newWaitNoPlanRig returns a rig whose test epic holds a standing wait and no plan run: its one running node is a review
// node, which is idle as the stall tests' review case is. The planner turn that holds the epic is taken by the test, so
// no pass gives it a turn. The runner reads the store through wake.
func newWaitNoPlanRig(t *testing.T, clock *fakeClock) stallRig {
	t.Helper()
	ctx := context.Background()
	s := openRunStore(t)
	createParkEpic(t, s, flowPin(t, parkReviewFlow), runPhase, "")
	run := store.NodeRun{
		Path: "review", ID: store.NodeRunID(runEpic, "review", 0, "start"), Node: "review", Kind: reviewNodeKind,
	}
	if err := s.StartNodes(ctx, runEpic, []store.NodeRun{run}, nil, clock.now()); err != nil {
		t.Fatalf("StartNodes: %v", err)
	}
	turn, err := s.ClaimTurn(ctx, runEpic, clock.now())
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	if err = s.CompleteTurn(ctx, runEpic, turn.Seq, waitStallPlan(), clock.now()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	carryOutWait(t, s, clock.now())
	requireHoldsWait(t, s)
	wake := &stallWakeStore{Store: s}
	planner := &claimingPlanner{fakePlanner: &fakePlanner{known: []string{runEpic}}, t: t, store: s}
	runner := New(Config{
		Store: wake, Planner: planner, Builder: &fakeBuilder{}, WaitRefs: waitStallRefs{}, Now: clock.now,
	})
	return stallRig{store: s, wake: wake, planner: planner, runner: runner}
}

// passWhileWaiting runs n passes of rig, each a check of the wait later than the last, and fails the test when one of
// them writes a stall or parks the epic.
func passWhileWaiting(t *testing.T, rig stallRig, clock *fakeClock, n int) {
	t.Helper()
	ctx := context.Background()
	for range n {
		clock.advance(waitStallCheck)
		rig.runner.Pass(ctx)
		// Finish the asynchronous reading before simulating the next pass.
		// Its first sight changes the epic revision. A concurrent write would
		// correctly defer the stall judgment that the post-wait pass tests.
		locks := &rig.runner.refLocks
		waittest.Until(t, t.Context().Done(), "wait condition reads to finish", func() bool {
			locks.mu.Lock()
			defer locks.mu.Unlock()
			return len(locks.reads) == 0
		})
		if latest, found, err := rig.store.LatestStall(ctx, runEpic); err != nil || found {
			t.Fatalf("LatestStall = %+v, %t, %v; want no stall while the epic waits", latest, found, err)
		}
		if parked := epicOf(t, rig.store).Parked; parked != "" {
			t.Fatalf("epic parked %q while it waits, want it left alone", parked)
		}
	}
}

// TestWaitIsNotStall checks that the stall check reads an epic that holds a standing wait as waiting, not stalled: no
// stall trigger and no stall park is written while the wait stands, whether or not a plan run is running, and once the
// wait ends the next idle pass judges the epic as it judges any idle epic.
func TestWaitIsNotStall(t *testing.T) {
	t.Parallel()

	t.Run("no_trigger_with_plan_run", func(t *testing.T) {
		t.Parallel()
		clock := &fakeClock{at: runClock()}
		rig := newWaitPlanRig(t, clock)
		passWhileWaiting(t, rig, clock, 3)
		if got := stallCausesOf(t, rig.store); len(got) != 0 {
			t.Errorf("stall causes = %q, want none while the wait stands", got)
		}
	})

	t.Run("no_park_without_plan_run", func(t *testing.T) {
		t.Parallel()
		clock := &fakeClock{at: runClock()}
		rig := newWaitNoPlanRig(t, clock)
		passWhileWaiting(t, rig, clock, 3)
	})

	t.Run("judged_after_wait_ends_with_plan_run", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		clock := &fakeClock{at: runClock()}
		rig := newWaitPlanRig(t, clock)
		passWhileWaiting(t, rig, clock, 2)

		// The wait ends and nothing else holds the epic: its flow reads it as no longer waiting, with its one open task.
		rig.wake.edit = func(flow *store.EpicFlow) {
			flow.Waiting = false
			stallOpenTask(flow)
		}
		clock.advance(waitStallCheck)
		rig.runner.Pass(ctx)
		if want := []string{stallWakeCause}; !slices.Equal(stallCausesOf(t, rig.store), want) {
			t.Errorf("stall causes after the wait ends = %q, want %q", stallCausesOf(t, rig.store), want)
		}
		latest, found, err := rig.store.LatestStall(ctx, runEpic)
		if err != nil || !found || latest.Seq != 1 {
			t.Fatalf("LatestStall = %+v, %t, %v; want the one stall the pass wrote", latest, found, err)
		}
		if parked := epicOf(t, rig.store).Parked; parked != "" {
			t.Errorf("epic parked %q with a plan run running, want it woken, not parked", parked)
		}
	})

	t.Run("judged_after_wait_ends_without_plan_run", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		clock := &fakeClock{at: runClock()}
		rig := newWaitNoPlanRig(t, clock)
		passWhileWaiting(t, rig, clock, 2)

		// The wait ends and nothing else holds the epic: its flow reads it as no longer waiting.
		rig.wake.edit = func(flow *store.EpicFlow) { flow.Waiting = false }
		clock.advance(waitStallCheck)
		rig.runner.Pass(ctx)
		// The stall park is a planner park: its reason is the stall's cause, which says why the epic is idle, and it
		// wakes the planner with a park trigger and opens no question.
		const want = "no progress since the last pass; phase " + runPhase + "; running node runs: review; " +
			"no plan run was running\n" +
			"no plan run is running, and one starts only when the walk reaches a plan node; the walk waits at: review " +
			"(review, running); no run there is one a retry reruns, so no retry moves the walk\n" +
			"open tasks: none"
		row := epicOf(t, rig.store)
		if row.Parked != want {
			t.Errorf("park reason = %q, want %q", row.Parked, want)
		}
		if row.ParkClass != store.ParkClassStall || row.ParkClass.OpensQuestion() {
			t.Errorf("park class = %q, want %q, a planner class", row.ParkClass, store.ParkClassStall)
		}
		if len(row.Questions) != 0 {
			t.Errorf("questions after the stall park = %+v, want none", row.Questions)
		}
		parkStallOf(t, rig.store, 1)
		history, err := rig.store.EpicHistory(ctx, runEpic)
		if err != nil {
			t.Fatalf("EpicHistory of %s: %v", runEpic, err)
		}
		if !slices.ContainsFunc(history.Triggers, func(trigger store.EpicTrigger) bool {
			return strings.HasPrefix(trigger.ID, "park:") && trigger.Cause == want && trigger.State == "pending"
		}) {
			t.Errorf("triggers = %+v, want the pending park trigger with the park reason", history.Triggers)
		}
	})
}
