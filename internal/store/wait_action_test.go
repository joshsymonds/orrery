package store

import (
	"context"
	"reflect"
	"slices"
	"testing"
	"time"
)

// The epics the wait tests hold: waitEpic is the invented epic whose release stopped at release step 1 with a release_step
// park, and waitOther is another epic a wait's condition may name.
const (
	waitEpic  = "orrery-1a2b3c4/epic-waits"
	waitOther = "orrery-1a2b3c4/epic-waits-other"
)

// waitUntil returns the conditions the wait tests hold a wait for: the epic waitOther, and a file of a ref of the
// repository of fullEpic.
func waitUntil() []WaitCondition {
	return []WaitCondition{
		{Epic: waitOther},
		{Repository: "/work/synthetic-repo", Ref: "main", Path: "docs/contract.md"},
	}
}

// waitInput returns the action a planner return holds for a wait for words until conditions, checked every check and
// standing for at most maxWait.
func waitInput(words string, until []WaitCondition, check, maxWait time.Duration) EpicActionInput {
	return EpicActionInput{
		Kind: ActionWait, Reason: "the owner's call waits",
		Wait: WaitSpec{For: words, Until: until, Check: check, Max: maxWait},
	}
}

// waitEpicStore returns a store holding waitEpic, stopped at release step 1 with its release_step park, and waitOther.
func waitEpicStore(t *testing.T) *Store {
	t.Helper()
	s := openEpicStore(t)
	createStoppedRelease(t, s, waitEpic)
	createEpic(t, s, fullEpic(waitOther))
	return s
}

// carryOutAt carries out the pending action of waitEpic at position at at, and returns it. It fails the test when no
// pending action sits at position, or when the carrying out fails.
func carryOutAt(t *testing.T, s *Store, position int64, at time.Time) PlannerAction {
	t.Helper()
	for _, action := range pendingActionsOf(t, s, waitEpic) {
		if action.Position != position {
			continue
		}
		if _, err := s.CarryOutAction(context.Background(), action, at); err != nil {
			t.Fatalf("CarryOutAction of action %d of epic %s: %v", position, waitEpic, err)
		}
		return action
	}
	t.Fatalf("epic %s has no pending action at position %d", waitEpic, position)
	return PlannerAction{}
}

// standingWaitOf returns the standing wait of waitEpic, and fails the test when it holds none.
func standingWaitOf(t *testing.T, s *Store) Wait {
	t.Helper()
	wait, found, err := s.StandingWait(context.Background(), waitEpic)
	if err != nil {
		t.Fatalf("StandingWait of epic %s: %v", waitEpic, err)
	}
	if !found {
		t.Fatalf("epic %s holds no standing wait", waitEpic)
	}
	return wait
}

// requireNoStandingWait fails the test when waitEpic holds a standing wait.
func requireNoStandingWait(t *testing.T, s *Store) {
	t.Helper()
	if _, found, err := s.StandingWait(context.Background(), waitEpic); err != nil || found {
		t.Errorf("epic %s holds a standing wait = %t (error %v), want none", waitEpic, found, err)
	}
}

// firstWaitRow returns the state, ended and ended_by of the first wait of waitEpic, as its row holds them.
func firstWaitRow(t *testing.T, s *Store) (state string, ended int64, endedBy string) {
	t.Helper()
	err := s.db.QueryRowContext(context.Background(),
		`SELECT state, ended, ended_by FROM epic_waits WHERE epic = $1 AND seq = 1`, waitEpic).
		Scan(&state, &ended, &endedBy)
	if err != nil {
		t.Fatalf("read the first wait of epic %s: %v", waitEpic, err)
	}
	return state, ended, endedBy
}

// waitTellsOf returns the text of every tell of waitEpic in seq order.
func waitTellsOf(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.db.QueryContext(context.Background(),
		`SELECT text FROM epic_tells WHERE epic = $1 ORDER BY seq`, waitEpic)
	if err != nil {
		t.Fatalf("read tells of epic %s: %v", waitEpic, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			t.Fatalf("scan tell of epic %s: %v", waitEpic, err)
		}
		out = append(out, text)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read tells of epic %s: %v", waitEpic, err)
	}
	return out
}

// TestWaitActionHolds checks what a wait action does to the epic it holds: that taking it stores the wait and tells the
// owner, that the park and stop the epic holds stay, that a turn with no action changes nothing, that any other action
// taken ends the standing wait, that a wait taken while one stands replaces it and keeps its start, that a close ends it,
// and that a condition naming the acting epic or an unknown epic is refused.
func TestWaitActionHolds(t *testing.T) {
	t.Parallel()

	t.Run("stored_and_told", func(t *testing.T) {
		t.Parallel()
		s := waitEpicStore(t)
		storeActions(t, s, waitEpic, waitInput("main", waitUntil(), 10*time.Minute, 2*time.Hour))
		carryOutAt(t, s, 1, closeAt())

		want := Wait{
			Epic: waitEpic, Seq: 1, For: "main", Until: waitUntil(), Decision: "action-1-1", Start: closeAt(),
			Check: 10 * time.Minute, Max: 2 * time.Hour, NextCheck: closeAt().Add(10 * time.Minute),
			Deadline: closeAt().Add(2 * time.Hour), Seen: []string{}, State: "standing",
		}
		if got := standingWaitOf(t, s); !reflect.DeepEqual(got, want) {
			t.Errorf("standing wait = %+v, want %+v", got, want)
		}
		if got := decisionNamed(t, s, waitEpic, "action-1-1").Text; got != "planner wait: the owner's call waits" {
			t.Errorf("decision action-1-1 text = %q, want the wait's reason", got)
		}
		const tell = `Waiting for "main". Conditions: epic orrery-1a2b3c4/epic-waits-other; ` +
			`ref main of /work/synthetic-repo, path docs/contract.md. Next check 2023-11-14T22:40:00Z, ` +
			`deadline 2023-11-15T00:30:00Z. change_retry wakes the planner at once.`
		if tells := waitTellsOf(t, s); !slices.Contains(tells, tell) {
			t.Errorf("tells = %q, want one that says %q", tells, tell)
		}
	})

	t.Run("park_and_stop_kept", func(t *testing.T) {
		t.Parallel()
		s := waitEpicStore(t)
		before := closeRow(t, s, waitEpic)
		if before.Phase != PhaseStopped || before.ParkClass != ParkClassReleaseStep {
			t.Fatalf("epic %s is phase %q parked %q, want stopped with a release_step park",
				waitEpic, before.Phase, before.ParkClass)
		}
		storeActions(t, s, waitEpic, waitInput("main", waitUntil(), 10*time.Minute, 2*time.Hour))
		carryOutAt(t, s, 1, closeAt())

		after := closeRow(t, s, waitEpic)
		if after.Phase != before.Phase || after.ParkClass != before.ParkClass || after.Parked != before.Parked {
			t.Errorf("epic after the wait = phase %q park %q %q, want phase %q park %q %q", after.Phase,
				after.ParkClass, after.Parked, before.Phase, before.ParkClass, before.Parked)
		}
	})

	t.Run("no_action_keeps", func(t *testing.T) {
		t.Parallel()
		s := waitEpicStore(t)
		storeActions(t, s, waitEpic, waitInput("main", waitUntil(), 10*time.Minute, 2*time.Hour))
		carryOutAt(t, s, 1, closeAt())
		before := standingWaitOf(t, s)
		decisions := len(closeRow(t, s, waitEpic).Decisions)

		if got := storeActions(t, s, waitEpic); len(got) != 0 {
			t.Fatalf("a turn with no action holds pending actions %+v, want none", got)
		}
		if got := standingWaitOf(t, s); !reflect.DeepEqual(got, before) {
			t.Errorf("standing wait after a turn with no action = %+v, want %+v", got, before)
		}
		if got := len(closeRow(t, s, waitEpic).Decisions); got != decisions {
			t.Errorf("decisions after a turn with no action = %d, want %d", got, decisions)
		}
	})

	t.Run("other_action_ends", func(t *testing.T) {
		t.Parallel()
		s := waitEpicStore(t)
		storeActions(t, s, waitEpic, waitInput("main", waitUntil(), 10*time.Minute, 2*time.Hour),
			EpicActionInput{Kind: ActionResumeRelease, Reason: "the release is safe to resume"})
		carryOutAt(t, s, 1, closeAt())
		later := closeAt().Add(time.Minute)
		carryOutAt(t, s, 2, later)

		requireNoStandingWait(t, s)
		state, ended, endedBy := firstWaitRow(t, s)
		if state != "ended" || ended != later.Unix() || endedBy != "action-1-2" {
			t.Errorf("first wait = state %q ended %d ended_by %q, want ended at %d by action-1-2", state, ended,
				endedBy, later.Unix())
		}
	})

	t.Run("amend_ends", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openEpicStore(t)
		createAmendEpic(t, s)
		holds := []WaitCondition{{Repository: "/work/synthetic-repo", Ref: "main", Path: "docs/contract.md"}}
		actions := storeActionsOf(t, s,
			waitInput("main", holds, 10*time.Minute, 2*time.Hour),
			amendAction(captureAmendItem()))
		for _, action := range actions {
			if _, err := s.CarryOutAction(ctx, action, closeAt()); err != nil {
				t.Fatalf("CarryOutAction of action %d of epic %s: %v", action.Position, amendEpic, err)
			}
		}

		if state, _ := actionState(t, s, actions[1]); state != "taken" {
			t.Fatalf("amend_evidence action = %s, want taken", state)
		}
		if _, found, err := s.StandingWait(ctx, amendEpic); err != nil || found {
			t.Errorf("epic %s holds a standing wait = %t (error %v) after the amendment, want none",
				amendEpic, found, err)
		}
		var state, endedBy string
		var ended int64
		if err := s.db.QueryRowContext(ctx,
			`SELECT state, ended, ended_by FROM epic_waits WHERE epic = $1 AND seq = 1`, amendEpic).
			Scan(&state, &ended, &endedBy); err != nil {
			t.Fatalf("read the first wait of epic %s: %v", amendEpic, err)
		}
		if state != "ended" || ended != closeAt().Unix() || endedBy != "action-1-2" {
			t.Errorf("first wait = state %q ended %d ended_by %q, want ended at %d by action-1-2", state, ended,
				endedBy, closeAt().Unix())
		}
	})

	t.Run("replacement_keeps_start", func(t *testing.T) {
		t.Parallel()
		s := waitEpicStore(t)
		storeActions(t, s, waitEpic,
			waitInput("main", waitUntil(), 10*time.Minute, 2*time.Hour),
			waitInput("release", waitUntil(), 5*time.Minute, 3*time.Hour))
		carryOutAt(t, s, 1, closeAt())
		carryOutAt(t, s, 2, closeAt().Add(time.Hour))

		want := Wait{
			Epic: waitEpic, Seq: 2, For: "release", Until: waitUntil(), Decision: "action-1-2", Start: closeAt(),
			Check: 5 * time.Minute, Max: 3 * time.Hour, NextCheck: closeAt().Add(5 * time.Minute),
			Deadline: closeAt().Add(3 * time.Hour), Seen: []string{}, State: "standing",
		}
		if got := standingWaitOf(t, s); !reflect.DeepEqual(got, want) {
			t.Errorf("standing wait after the replacement = %+v, want %+v", got, want)
		}
		state, ended, endedBy := firstWaitRow(t, s)
		if state != "ended" || ended != closeAt().Add(time.Hour).Unix() || endedBy != "action-1-2" {
			t.Errorf("replaced wait = state %q ended %d ended_by %q, want ended by action-1-2", state, ended, endedBy)
		}
	})

	t.Run("close_ends", func(t *testing.T) {
		t.Parallel()
		s := waitEpicStore(t)
		storeActions(t, s, waitEpic, waitInput("main", waitUntil(), 10*time.Minute, 2*time.Hour))
		carryOutAt(t, s, 1, closeAt())
		later := closeAt().Add(time.Hour)
		if _, err := s.CloseEpic(
			context.Background(), waitEpic, "abandoned", "", CloserOwner, Maker{By: MakerOwner}, later,
		); err != nil {
			t.Fatalf("CloseEpic: %v", err)
		}

		requireNoStandingWait(t, s)
		state, ended, endedBy := firstWaitRow(t, s)
		if state != "ended" || ended != later.Unix() || endedBy != ActionClose {
			t.Errorf("first wait after the close = state %q ended %d ended_by %q, want ended at %d by %s", state,
				ended, endedBy, later.Unix(), ActionClose)
		}
	})

	t.Run("own_epic_refused", func(t *testing.T) {
		t.Parallel()
		s := waitEpicStore(t)
		storeActions(t, s, waitEpic, waitInput("main", []WaitCondition{{Epic: waitEpic}}, 10*time.Minute, 2*time.Hour))
		action := carryOutAt(t, s, 1, closeAt())

		requireRefusedAction(t, s, action, "wait",
			"until[0] names epic "+waitEpic+", the epic this wait holds; a wait cannot hold its epic on its own")
		requireNoStandingWait(t, s)
	})

	t.Run("unknown_epic_refused", func(t *testing.T) {
		t.Parallel()
		s := waitEpicStore(t)
		const unknown = "orrery-1a2b3c4/no-such-epic"
		storeActions(t, s, waitEpic, waitInput("main", []WaitCondition{{Epic: unknown}}, 10*time.Minute, 2*time.Hour))
		action := carryOutAt(t, s, 1, closeAt())

		requireRefusedAction(t, s, action, "wait", "until[0] names epic "+unknown+", which does not exist")
		requireNoStandingWait(t, s)
	})
}
