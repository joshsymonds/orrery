package interpret

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// parkSteerer is the headless session that steers the park tests' epic.
const parkSteerer = "session-steerer"

// parkReviewFlow is the workflow the no-plan park test pins for a review: one review node at the top level.
const parkReviewFlow = "name: review\nnodes:\n  - id: review\n    kind: review\n"

// unchangedStallReason returns the reason of the stall park an unchanged stall makes: the stall cause, with the fact
// that the stall before it, stall 1, changed nothing.
func unchangedStallReason() string {
	return stallWakeHead + "; the last stall, 1 at " + runClock().UTC().Format(time.RFC3339) +
		", changed nothing: no task, node run or planner action came since it" + stallWakeTasks
}

// flowPin returns the pin of the workflow text flow, as the store keeps it for an epic.
func flowPin(t *testing.T, flow string) store.EpicWorkflow {
	t.Helper()
	name := strings.TrimPrefix(strings.SplitN(flow, "\n", 2)[0], "name: ")
	pinned, err := workflow.Load(name, func(string) ([]byte, bool, error) { return []byte(flow), true, nil })
	if err != nil {
		t.Fatalf("Load %s: %v", name, err)
	}
	return store.EpicWorkflow{
		Name: pinned.Name, Text: pinned.Text, SHA256: pinned.SHA256, Nodes: pinnedNodes(pinned.Workflow.Nodes, ""),
	}
}

// createParkEpic stores the test epic pinned to pin, in phase, steered by steerer, with the base and times the run
// tests give it.
func createParkEpic(t *testing.T, s *store.Store, pin store.EpicWorkflow, phase, steerer string) {
	t.Helper()
	if err := s.CreateEpic(context.Background(), store.ChangeRow{
		ID: runEpic, Repository: runRepo, Base: runBase, Title: "Run the workflow", Phase: phase,
		Created: runClock(), Changed: runClock(), Steerer: steerer, Workflow: pin,
	}); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
}

// newParkRig returns a stall rig whose epic is steered by parkSteerer. Its plan run is running, and its planner has had
// its first turn, which ended as a wait, as newStallRig leaves it.
func newParkRig(t *testing.T) stallRig {
	t.Helper()
	ctx := context.Background()
	s := openRunStore(t)
	steerer := store.EngineAdd{ID: parkSteerer, Dir: t.TempDir(), State: "done", Kind: store.KindEngine}
	if err := s.ApplyEngine(ctx, []store.EngineOp{steerer}, runClock()); err != nil {
		t.Fatalf("ApplyEngine add steerer: %v", err)
	}
	createParkEpic(t, s, planBuildPin(), runPhase, parkSteerer)
	wake := &stallWakeStore{Store: s}
	planner := &claimingPlanner{fakePlanner: &fakePlanner{known: []string{runEpic}}, t: t, store: s, claims: true}
	runner := New(Config{Store: wake, Planner: planner, Builder: &fakeBuilder{}, Now: runClock})
	runner.Pass(ctx)
	if !hasRunningPlan(runsOf(t, s)) {
		t.Fatal("the pass that starts the plan run left no plan run running")
	}
	endRunningTurn(t, s)
	planner.claims = false
	return stallRig{store: s, wake: wake, planner: planner, runner: runner}
}

// endRunningTurn ends the one running planner turn of the test epic as a wait, which adds no task, node run or action.
func endRunningTurn(t *testing.T, s *store.Store) {
	t.Helper()
	turns, err := s.RunningTurns(context.Background())
	if err != nil || len(turns) != 1 {
		t.Fatalf("running turns = %v, %v; want one turn to end", turns, err)
	}
	wait := store.PlannerTurnResult{Outcome: "wait", Outline: "wait"}
	if err = s.CompleteTurn(context.Background(), runEpic, turns[0].Seq, wait, runClock()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
}

// parkTurnWaits gives the planner of rig one turn, which claims the pending trigger of the epic, and ends the turn as a
// wait. Afterwards the epic has nothing pending and no turn running.
func parkTurnWaits(t *testing.T, rig stallRig) {
	t.Helper()
	rig.planner.claims = true
	rig.runner.Pass(context.Background())
	rig.planner.claims = false
	endRunningTurn(t, rig.store)
}

// parkStallOf returns the stall the test epic has at seq, and fails the test when it has none.
func parkStallOf(t *testing.T, s *store.Store, seq int64) store.EpicStall {
	t.Helper()
	latest, ok, err := s.LatestStall(context.Background(), runEpic)
	if err != nil || !ok || latest.Seq != seq {
		t.Fatalf("LatestStall = %+v, %v, %v; want stall %d", latest, ok, err, seq)
	}
	return latest
}

// TestEpicStallParksAfterAnUnchangedStall checks that an idle pass after a stall, with no task, node run or action
// added since it, parks the epic with a stall park, a planner park. The park reason says the last stall changed
// nothing, no second stall trigger is written, no question opens, and a pending park trigger carries the reason to the
// planner.
func TestEpicStallParksAfterAnUnchangedStall(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rig := newParkRig(t)
	rig.wake.edit = stallOpenTask
	rig.runner.Pass(ctx)
	parkTurnWaits(t, rig)
	rig.runner.Pass(ctx)

	want := store.EpicStall{Seq: 2, At: runClock(), Mark: store.StallMark{Runs: 1, Base: runBase}, Parked: true}
	if latest := parkStallOf(t, rig.store, 2); !reflect.DeepEqual(latest, want) {
		t.Errorf("LatestStall = %+v, want %+v", latest, want)
	}
	row := epicOf(t, rig.store)
	if row.Parked != unchangedStallReason() {
		t.Errorf("park reason = %q, want %q", row.Parked, unchangedStallReason())
	}
	if row.ParkClass != store.ParkClassStall || row.ParkClass.OpensQuestion() {
		t.Errorf("park class = %q, want %q, a planner class", row.ParkClass, store.ParkClassStall)
	}
	if len(row.Questions) != 0 {
		t.Errorf("questions after the stall park = %+v, want none", row.Questions)
	}
	if got := stallCausesOf(t, rig.store); len(got) != 1 {
		t.Errorf("stall causes = %q, want the one stall the first pass wrote", got)
	}
	history, err := rig.store.ParkHistory(ctx, runEpic)
	if err != nil {
		t.Fatalf("ParkHistory: %v", err)
	}
	if history.Park != unchangedStallReason() {
		t.Errorf("park history = %+v, want the stall park held", history)
	}
}

// TestEpicStallParkWakesThePlanner checks that the park an unchanged stall makes wakes the planner: the next pass
// claims a turn for the parked epic whose triggers hold the park trigger with the park reason as its cause.
func TestEpicStallParkWakesThePlanner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rig := newParkRig(t)
	rig.wake.edit = stallOpenTask
	rig.runner.Pass(ctx)
	parkTurnWaits(t, rig)
	rig.runner.Pass(ctx)
	parkStallOf(t, rig.store, 2)

	rig.planner.claims = true
	rig.runner.Pass(ctx)
	requireTurnClaims(ctx, t, rig.store, unchangedStallReason())
}

// requireTurnClaims fails unless the test epic has one running turn whose triggers hold a park trigger with cause.
func requireTurnClaims(ctx context.Context, t *testing.T, s *store.Store, cause string) {
	t.Helper()
	turns, err := s.RunningTurns(ctx)
	if err != nil || len(turns) != 1 {
		t.Fatalf("running turns = %v, %v; want the planner's turn", turns, err)
	}
	triggers, err := s.TurnTriggers(ctx, runEpic, turns[0].Seq)
	if err != nil {
		t.Fatalf("TurnTriggers: %v", err)
	}
	if !slices.ContainsFunc(triggers, func(trigger store.EpicTrigger) bool {
		return strings.HasPrefix(trigger.ID, "park:") && trigger.Cause == cause
	}) {
		t.Errorf("triggers claimed by turn %d = %+v, want the park trigger with cause %q", turns[0].Seq, triggers,
			cause)
	}
}

// TestEpicStallParksRetryEndsParkAndPlannerClaimsTheParkTrigger checks that the owner's retry of a stall park ends the
// park and adds no trigger of its own: the park's pending trigger stays, and the planner claims it on its next turn.
func TestEpicStallParksRetryEndsParkAndPlannerClaimsTheParkTrigger(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rig := newParkRig(t)
	rig.wake.edit = stallOpenTask
	rig.runner.Pass(ctx)
	parkTurnWaits(t, rig)
	rig.runner.Pass(ctx)
	parkStallOf(t, rig.store, 2)
	before, err := rig.store.EpicHistory(ctx, runEpic)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}

	if err = rig.store.RetryEpic(ctx, runEpic, store.Maker{By: store.MakerOwner}, runClock()); err != nil {
		t.Fatalf("RetryEpic: %v", err)
	}
	if parked := epicOf(t, rig.store).Parked; parked != "" {
		t.Fatalf("park after RetryEpic = %q, want none", parked)
	}
	after, err := rig.store.EpicHistory(ctx, runEpic)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	if !reflect.DeepEqual(after.Triggers, before.Triggers) {
		t.Errorf("triggers after RetryEpic = %+v, want them as the park left them, %+v", after.Triggers,
			before.Triggers)
	}

	rig.planner.claims = true
	rig.runner.Pass(ctx)
	requireTurnClaims(ctx, t, rig.store, unchangedStallReason())
}

// TestEpicStallParksChangeWakesAgain checks that a stall after an action on the epic wakes the planner again with a new
// stall trigger, rather than parking: the mark has moved since the last stall.
func TestEpicStallParksChangeWakesAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rig := newParkRig(t)
	rig.wake.edit = stallOpenTask
	rig.runner.Pass(ctx)
	parkTurnWaits(t, rig)

	owner := store.Maker{By: store.MakerOwner}
	if err := rig.store.PauseEpic(ctx, runEpic, owner, runClock()); err != nil {
		t.Fatalf("PauseEpic: %v", err)
	}
	if err := rig.store.ResumeEpic(ctx, runEpic, owner, runClock()); err != nil {
		t.Fatalf("ResumeEpic: %v", err)
	}
	rig.runner.Pass(ctx)

	latest := parkStallOf(t, rig.store, 2)
	want := store.EpicStall{Seq: 2, At: runClock(), Mark: store.StallMark{Runs: 1, Actions: 2, Base: runBase}}
	if !reflect.DeepEqual(latest, want) {
		t.Errorf("LatestStall = %+v, want the wake %+v", latest, want)
	}
	if got := stallCausesOf(t, rig.store); len(got) != 2 {
		t.Errorf("stall causes = %q, want the first stall and a second one", got)
	}
	if epicOf(t, rig.store).Parked != "" {
		t.Errorf("epic parked after a change, want it woken")
	}
}

// TestEpicStallParksIdleWithNoPlanRunParksAtOnce checks that an idle epic with no running plan run is parked by the
// first pass that finds it idle, with a stall park whose reason says no plan run was running. Each case is an epic at a
// state the pass leaves alone. A review node is idle when its kind is not registered, which is so when the runner has
// no reviewers and no ending, as these runners have.
func TestEpicStallParksIdleWithNoPlanRunParksAtOnce(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		flow    string
		phase   string
		node    string
		kind    string
		failed  bool
		running string
	}{
		{name: "review", flow: parkReviewFlow, phase: runPhase, node: "review", kind: reviewNodeKind,
			running: "review"},
		{name: "failed top-level node", flow: releaseFlow, phase: runPhase, node: releaseNodePath, kind: kindRelease,
			failed: true},
		{name: "idle release", flow: releaseFlow, phase: runPhase, node: releaseNodePath, kind: kindRelease,
			running: releaseNodePath},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := openRunStore(t)
			createParkEpic(t, s, flowPin(t, tc.flow), tc.phase, "")
			run := store.NodeRun{
				Path: tc.node, ID: store.NodeRunID(runEpic, tc.node, 0, "start"), Node: tc.node, Kind: tc.kind,
			}
			if err := s.StartNodes(ctx, runEpic, []store.NodeRun{run}, nil, runClock()); err != nil {
				t.Fatalf("StartNodes: %v", err)
			}
			if tc.failed {
				ends := []store.NodeEnd{{Path: tc.node, Outcome: outcomeFailed}}
				if err := s.EndNodes(ctx, runEpic, ends, runClock()); err != nil {
					t.Fatalf("EndNodes: %v", err)
				}
			}
			runner := New(Config{Store: s, Planner: &fakePlanner{}, Builder: &fakeBuilder{}, Now: runClock})
			runner.Pass(ctx)

			running, state := "none", "ended failed"
			if tc.running != "" {
				running, state = tc.running, "running"
			}
			want := "no progress since the last pass; phase " + tc.phase + "; running node runs: " + running +
				"; no plan run was running\nno plan run is running, and one starts only when the walk reaches a plan " +
				"node; the walk waits at: " + tc.node + " (" + tc.kind + ", " + state + "); no run there is one a " +
				"retry reruns, so no retry moves the walk\nopen tasks: none"
			row := epicOf(t, s)
			if row.Parked != want {
				t.Errorf("park reason = %q, want %q", row.Parked, want)
			}
			if row.ParkClass != store.ParkClassStall || len(row.Questions) != 0 {
				t.Errorf("park class = %q with questions %+v, want %q, a planner park with no question",
					row.ParkClass, row.Questions, store.ParkClassStall)
			}
			parkStallOf(t, s, 1)
		})
	}
}

// TestEpicStallWakesAPlannerParkNothingWakes checks the path where an epic would go quiet: it holds a planner park
// whose trigger the planner claimed, and the turn took no action that ended it. The stall check reads it and wakes the
// planner once with a cause that names the park nothing wakes. The planner's refused action after that moves none of
// the epic's structure, its tasks, node runs, park or base, so the next stall finds the structure the first had: it is
// halted, adds no trigger, and tells the steerer what moves the epic, once, and a later idle pass adds nothing.
func TestEpicStallWakesAPlannerParkNothingWakes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rig := newParkRig(t)
	const park = "workflow node plan/S1/check failed: exit 1"
	if err := rig.store.ParkEpic(ctx, runEpic, store.ParkClassNode, park, runClock()); err != nil {
		t.Fatalf("ParkEpic: %v", err)
	}
	parkTurnWaits(t, rig)

	rig.runner.Pass(ctx)
	causes := stallCausesOf(t, rig.store)
	want := "the epic holds its node park, which no pending trigger wakes: the turn that answered it took an " +
		"action that did not end it; the park: " + park
	if len(causes) != 1 || !strings.Contains(causes[0], want) {
		t.Fatalf("stall causes = %q, want one that says %q", causes, want)
	}

	refuseAnAction(ctx, t, rig)
	parkTurnWaits(t, rig)
	rig.runner.Pass(ctx)
	halted := parkStallOf(t, rig.store, 2)
	if !halted.Halted || len(stallCausesOf(t, rig.store)) != 1 {
		t.Fatalf("stall 2 = %+v with causes %q, want it halted with no second stall trigger", halted,
			stallCausesOf(t, rig.store))
	}
	if row := epicOf(t, rig.store); row.Parked != park || row.ParkClass != store.ParkClassNode {
		t.Errorf("park after the halted stall = %q (%s), want the node park kept", row.Parked, row.ParkClass)
	}
	history, err := rig.store.EpicHistory(ctx, runEpic)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	var told []store.EpicTell
	for _, tell := range history.Tells {
		if strings.Contains(tell.Text, "the stall check wakes it no more") {
			told = append(told, tell)
		}
	}
	if len(told) != 1 || told[0].Audience != store.TellSteerer ||
		!strings.Contains(told[0].Text, "change_kick wakes the planner") ||
		!strings.Contains(told[0].Text, "orrery change retry ends the park") {
		t.Fatalf("halt tells = %+v, want one for the steerer naming change_kick and orrery change retry", told)
	}

	rig.runner.Pass(ctx)
	parkStallOf(t, rig.store, 2)
}

// refuseAnAction gives the planner of rig one turn whose plan holds a retry of a node the epic does not have, and
// carries it out, so it is refused and its refusal's trigger is pending, as a planner action that moves nothing.
func refuseAnAction(ctx context.Context, t *testing.T, rig stallRig) {
	t.Helper()
	rig.planner.claims = true
	rig.runner.Pass(ctx)
	rig.planner.claims = false
	turns, err := rig.store.RunningTurns(ctx)
	if err != nil || len(turns) != 1 {
		t.Fatalf("running turns = %v, %v; want one", turns, err)
	}
	plan := store.PlannerTurnResult{Outcome: "wait", Outline: "wait", Actions: []store.EpicActionInput{
		{Kind: store.ActionRetryNode, Node: "missing", Reason: "rerun a node that is not there"},
	}}
	if err = rig.store.CompleteTurn(ctx, runEpic, turns[0].Seq, plan, runClock()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	pending, err := rig.store.PendingActions(ctx)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending actions = %+v, %v; want the retry", pending, err)
	}
	if _, err = rig.store.CarryOutAction(ctx, pending[0], runClock()); err != nil {
		t.Fatalf("CarryOutAction: %v", err)
	}
}
