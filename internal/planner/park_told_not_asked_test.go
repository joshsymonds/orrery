package planner

import (
	"errors"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// toldNotAskedPath is one way an orchestrator park reaches the runner epic: park stores reason as its park.
type toldNotAskedPath struct {
	name   string
	reason string
	park   func(t *testing.T, s *store.Store, reason string)
}

// toldNotAskedPaths are the three ways an orchestrator park is stored: a runner pass whose planner role does not
// resolve, a pinned workflow that does not load (ParkEpic, as the interpreter parks it), and a planner turn that cannot
// start or fails again as the turn before it did (FreeTurn with a park).
func toldNotAskedPaths() []toldNotAskedPath {
	return []toldNotAskedPath{
		{name: "role does not resolve", reason: "planner role: no agent", park: parkRunnerByRole},
		{
			name:   "workflow does not load",
			reason: "workflow epic: text sha256 0a1b2c does not match the pinned 9f8e7d",
			park:   parkRunnerByWorkflow,
		},
		{name: "planner turn fails again", reason: "the planner's turn failed again", park: freeRunnerTurnWithPark},
	}
}

// parkRunnerByRole runs a pass over s whose planner role does not resolve, which parks the runner epic with reason.
func parkRunnerByRole(t *testing.T, s *store.Store, reason string) {
	t.Helper()
	var reads atomic.Int64
	runner := New(runnerConfig(s, newFakeSteps(), agentReturning("", errors.New(reason), &reads)))
	runner.Pass(t.Context())
	runner.WaitTurns()
}

// parkRunnerByWorkflow parks the runner epic as an orchestrator park with reason, as a pinned workflow that does not
// load is parked.
func parkRunnerByWorkflow(t *testing.T, s *store.Store, reason string) {
	t.Helper()
	if err := s.ParkEpic(t.Context(), runnerEpicID, store.ParkClassOrchestrator, reason, claimedAt()); err != nil {
		t.Fatalf("ParkEpic: %v", err)
	}
}

// freeRunnerTurnWithPark claims a turn of the runner epic and frees it with reason as its park, as a turn that fails
// again as the turn before it did is freed.
func freeRunnerTurnWithPark(t *testing.T, s *store.Store, reason string) {
	t.Helper()
	turn := claimAttentionTurn(t, s)
	if err := s.FreeTurn(
		t.Context(), runnerEpicID, turn, store.TurnFree{Reason: reason, Park: reason}, claimedAt(),
	); err != nil {
		t.Fatalf("FreeTurn: %v", err)
	}
}

// requireNoTurnWakes runs a pass of a runner over s whose planner role resolves, and fails the test if the pass starts
// a step for the parked runner epic or adds it a turn.
func requireNoTurnWakes(t *testing.T, s *store.Store) {
	t.Helper()
	steps := newFakeSteps()
	var reads atomic.Int64
	runner := New(runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))
	turns := len(epicOf(t, s).Turns)
	runner.Pass(t.Context())
	runner.WaitTurns()
	if n := len(steps.started()); n != 0 {
		t.Errorf("steps started for the parked runner epic = %d, want none", n)
	}
	if got := len(epicOf(t, s).Turns); got != turns {
		t.Errorf("turns of the parked runner epic = %d, want %d: a park wakes no planner turn", got, turns)
	}
}

// toldNotAskedTellsOf returns the tells of the runner epic, in seq order.
func toldNotAskedTellsOf(t *testing.T, s *store.Store) []store.EpicTell {
	t.Helper()
	history, err := s.EpicHistory(t.Context(), runnerEpicID)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	return history.Tells
}

// TestParkToldNotAskedStoresTheParkAndWakesNoTurn checks that each path of an orchestrator park stores its reason and
// class on the runner epic, opens no park question, and holds the epic off the planner: a pass starts no turn for it.
func TestParkToldNotAskedStoresTheParkAndWakesNoTurn(t *testing.T) {
	t.Parallel()
	for _, path := range toldNotAskedPaths() {
		t.Run(path.name, func(t *testing.T) {
			t.Parallel()
			s := openRunnerStore(t)
			createRunnerEpic(t, s)
			path.park(t, s, path.reason)

			requireOrchestratorTell(t.Context(), t, s, path.reason)
			requireNoTurnWakes(t, s)
		})
	}
}

// TestParkToldNotAskedTellReachesTheOwnerOnlyWhenNoSteererHears checks that the steerer's tell of each path reaches the
// owner only when no steering session hears the runner epic. A heard epic's tell waits with its steerer, and an epic no
// steerer hears passes its tell to the owner as one notice, which says a retry of the epic ends the park.
func TestParkToldNotAskedTellReachesTheOwnerOnlyWhenNoSteererHears(t *testing.T) {
	t.Parallel()
	for _, path := range toldNotAskedPaths() {
		t.Run(path.name+", no steerer hears", func(t *testing.T) {
			t.Parallel()
			s := openRunnerStore(t)
			createRunnerEpic(t, s)
			path.park(t, s, path.reason)

			requireOneTellNotice(t.Context(), t, s, path.reason)
		})
		t.Run(path.name+", a steerer hears", func(t *testing.T) {
			t.Parallel()
			s := openRunnerStore(t)
			createRunnerEpic(t, s)
			steerRunner(t, s, "working")
			path.park(t, s, path.reason)

			requireNoOwnerNotice(t, s, "of a tell its steerer holds")
		})
	}
}

// TestParkToldNotAskedRetryEndsThePark checks that the owner's retry of the runner epic ends each path's orchestrator
// park, and the next pass of the runner starts the step the retry frees.
func TestParkToldNotAskedRetryEndsThePark(t *testing.T) {
	t.Parallel()
	for _, path := range toldNotAskedPaths() {
		t.Run(path.name, func(t *testing.T) {
			t.Parallel()
			s := openRunnerStore(t)
			createRunnerEpic(t, s)
			steps := newFakeSteps()
			steps.watchStore(s)
			path.park(t, s, path.reason)
			var reads atomic.Int64
			runner := runRunner(t, runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))

			if err := s.RetryEpic(
				t.Context(), runnerEpicID, store.Maker{By: store.MakerOwner}, claimedAt(),
			); err != nil {
				t.Fatalf("RetryEpic: %v", err)
			}
			if got := epicOf(t, s); got.Parked != "" || got.ParkClass != "" {
				t.Errorf("park after the retry = %q %q, want none", got.ParkClass, got.Parked)
			}
			runner.Pass(t.Context())
			waitFor(t, &steps.changeNotice, "a planner step to start after the retry", func() bool {
				return len(steps.started()) == 1
			})
		})
	}
}

// TestParkToldNotAskedSecondParkWithTheSameReasonAddsNoTell checks that a second orchestrator park of the runner epic
// with the reason the first still holds adds no second tell, and that a park after the retry that ended the first tells
// again.
func TestParkToldNotAskedSecondParkWithTheSameReasonAddsNoTell(t *testing.T) {
	t.Parallel()
	for _, path := range toldNotAskedPaths() {
		t.Run(path.name, func(t *testing.T) {
			t.Parallel()
			s := openRunnerStore(t)
			createRunnerEpic(t, s)
			path.park(t, s, path.reason)
			if err := s.ParkEpic(
				t.Context(), runnerEpicID, store.ParkClassOrchestrator, path.reason, claimedAt(),
			); err != nil {
				t.Fatalf("ParkEpic: %v", err)
			}
			if got := len(toldNotAskedTellsOf(t, s)); got != 1 {
				t.Errorf("tells after a second park with the same reason = %d, want one", got)
			}

			if err := s.RetryEpic(
				t.Context(), runnerEpicID, store.Maker{By: store.MakerOwner}, claimedAt(),
			); err != nil {
				t.Fatalf("RetryEpic: %v", err)
			}
			if err := s.ParkEpic(
				t.Context(), runnerEpicID, store.ParkClassOrchestrator, path.reason, claimedAt(),
			); err != nil {
				t.Fatalf("ParkEpic: %v", err)
			}
			if got := len(toldNotAskedTellsOf(t, s)); got != 2 {
				t.Errorf("tells after a park following the retry = %d, want two", got)
			}
		})
	}
}
