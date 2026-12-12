package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// toldNotAskedPath is one way an orchestrator park is stored: park stores reason as the park of claimEpic. The three
// paths are a role that does not resolve and a pinned workflow that does not load, which ParkEpic stores, and a planner
// turn that cannot start or fails again as the turn before it did, which FreeTurn stores with a park.
type toldNotAskedPath struct {
	name   string
	reason string
	park   func(t *testing.T, s *Store, reason string)
}

func toldNotAskedPaths() []toldNotAskedPath {
	return []toldNotAskedPath{
		{name: "role does not resolve", reason: "planner role: no agent", park: toldNotAskedParkEpic},
		{
			name:   "workflow does not load",
			reason: "workflow epic: text sha256 0a1b2c does not match the pinned 9f8e7d",
			park:   toldNotAskedParkEpic,
		},
		{name: "planner turn fails again", reason: "the planner's turn failed again", park: toldNotAskedFreeTurn},
	}
}

// toldNotAskedParkEpic parks claimEpic as an orchestrator park with reason.
func toldNotAskedParkEpic(t *testing.T, s *Store, reason string) {
	t.Helper()
	if err := s.ParkEpic(context.Background(), claimEpic, ParkClassOrchestrator, reason, claimedAt()); err != nil {
		t.Fatalf("ParkEpic: %v", err)
	}
}

// toldNotAskedFreeTurn claims a turn of claimEpic and frees it with reason as its park.
func toldNotAskedFreeTurn(t *testing.T, s *Store, reason string) {
	t.Helper()
	ctx := context.Background()
	turn, err := s.ClaimTurn(ctx, claimEpic, claimedAt())
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	if err := s.FreeTurn(ctx, claimEpic, turn.Seq, TurnFree{Reason: reason, Park: reason}, failedAt()); err != nil {
		t.Fatalf("FreeTurn: %v", err)
	}
}

// requireToldNotAsked fails unless claimEpic is parked as an orchestrator park with reason, holds no open question, and
// holds the one tell for the steerer that gives reason and says a retry of the epic ends the park.
func requireToldNotAsked(t *testing.T, s *Store, reason string) {
	t.Helper()
	ctx := context.Background()
	epic := closeRow(t, s, claimEpic)
	if epic.Parked != reason || epic.ParkClass != ParkClassOrchestrator {
		t.Errorf("park of epic = %q %q, want %q %q", epic.ParkClass, epic.Parked, ParkClassOrchestrator, reason)
	}
	if got := questionsOf(t, s); len(got) != 0 {
		t.Errorf("questions = %+v, want none: an orchestrator park is told, not asked", got)
	}
	history, err := s.EpicHistory(ctx, claimEpic)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	if len(history.Tells) != 1 || history.Tells[0].Audience != TellSteerer || history.Tells[0].Question != nil ||
		!strings.HasPrefix(history.Tells[0].Text, reason) ||
		!strings.Contains(history.Tells[0].Text, "A retry of the epic ends this park") {
		t.Errorf("tells = %+v, want one tell for the steerer that gives %q and says a retry ends the park",
			history.Tells, reason)
	}
	for _, trigger := range history.Triggers {
		if strings.HasPrefix(trigger.ID, parkTriggerPrefix) {
			t.Errorf("trigger %s = %+v, want no planner park trigger", trigger.ID, trigger)
		}
	}
}

// TestParkToldNotAskedStoresThePark checks that each path of an orchestrator park stores its reason and class, opens no
// park question, adds no planner park trigger, and adds one tell for the steerer. The planner's claim of the epic is
// refused while the park stands, though the epic holds a pending trigger, so no planner turn is woken.
func TestParkToldNotAskedStoresThePark(t *testing.T) {
	t.Parallel()
	for _, path := range toldNotAskedPaths() {
		t.Run(path.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := openEpicStore(t)
			createEpic(t, s, fullEpic(claimEpic))
			path.park(t, s, path.reason)

			requireToldNotAsked(t, s, path.reason)
			pending, err := s.fixtureQueries().CountPendingEpicTriggers(ctx, claimEpic)
			if err != nil {
				t.Fatalf("CountPendingEpicTriggers: %v", err)
			}
			if pending == 0 {
				t.Fatalf("pending triggers = 0, want the epic to hold one the park keeps from a turn")
			}
			if _, err := s.ClaimTurn(ctx, claimEpic, claimedAt()); !errors.Is(err, ErrNotClaimable) {
				t.Errorf("ClaimTurn of the parked epic err = %v, want ErrNotClaimable", err)
			}
		})
	}
}

// TestParkToldNotAskedTellReachesTheOwnerOnlyWhenNoSteererHears checks that the steerer's tell of an orchestrator park
// reaches the owner only when no steering session hears the epic. A heard epic's tell stays with its steerer, and an
// epic no steerer hears passes it to the owner.
func TestParkToldNotAskedTellReachesTheOwnerOnlyWhenNoSteererHears(t *testing.T) {
	t.Parallel()
	for _, heard := range []bool{true, false} {
		name := "no steerer hears"
		if heard {
			name = "a steerer hears"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := openEpicStore(t)
			row := fullEpic(claimEpic)
			if heard {
				row.Steerer = heardSession
				addHeardSession(t, s, "working")
			}
			createEpic(t, s, row)
			toldNotAskedParkEpic(t, s, "planner role: no agent")

			attention, err := s.Attention(ctx)
			if err != nil {
				t.Fatalf("Attention: %v", err)
			}
			i := slices.IndexFunc(attention, func(entry EpicAttention) bool { return entry.Epic == claimEpic })
			if i < 0 {
				t.Fatalf("Attention = %+v, want an entry for %s", attention, claimEpic)
			}
			if entry := attention[i]; entry.Heard != heard {
				t.Fatalf("heard = %v, want %v", entry.Heard, heard)
			}
			if told := !attention[i].LatestTell.IsZero(); told == heard {
				t.Errorf("owner told of the steerer's tell = %v, want %v: a steerer holds a tell while it hears the "+
					"epic", told, !heard)
			}
		})
	}
}

// TestParkToldNotAskedRetryEndsThePark checks that a retry of the epic ends each path's orchestrator park, and the epic
// is claimable again, so it goes on.
func TestParkToldNotAskedRetryEndsThePark(t *testing.T) {
	t.Parallel()
	for _, path := range toldNotAskedPaths() {
		t.Run(path.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := openEpicStore(t)
			createEpic(t, s, fullEpic(claimEpic))
			path.park(t, s, path.reason)

			if err := s.RetryEpic(ctx, claimEpic, Maker{By: MakerOwner}, answeredAt()); err != nil {
				t.Fatalf("RetryEpic: %v", err)
			}
			if epic := closeRow(t, s, claimEpic); epic.Parked != "" || epic.ParkClass != "" {
				t.Errorf("park after the retry = %q %q, want none", epic.ParkClass, epic.Parked)
			}
			if _, err := s.ClaimTurn(ctx, claimEpic, answeredAt()); err != nil {
				t.Errorf("ClaimTurn after the retry: %v, want the epic claimed", err)
			}
		})
	}
}

// TestParkToldNotAskedSecondParkWithTheSameReasonAddsNoTell checks that a second orchestrator park with the reason the
// first still stands adds no second tell, and that a park after the retry ended the first tells again.
func TestParkToldNotAskedSecondParkWithTheSameReasonAddsNoTell(t *testing.T) {
	t.Parallel()
	for _, path := range toldNotAskedPaths() {
		t.Run(path.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := openEpicStore(t)
			createEpic(t, s, fullEpic(claimEpic))
			path.park(t, s, path.reason)
			toldNotAskedParkEpic(t, s, path.reason)

			history, err := s.EpicHistory(ctx, claimEpic)
			if err != nil {
				t.Fatalf("EpicHistory: %v", err)
			}
			if len(history.Tells) != 1 {
				t.Errorf("tells after a second park with the same reason = %d, want one", len(history.Tells))
			}

			if err := s.RetryEpic(ctx, claimEpic, Maker{By: MakerOwner}, answeredAt()); err != nil {
				t.Fatalf("RetryEpic: %v", err)
			}
			toldNotAskedParkEpic(t, s, path.reason)
			history, err = s.EpicHistory(ctx, claimEpic)
			if err != nil {
				t.Fatalf("EpicHistory: %v", err)
			}
			if len(history.Tells) != 2 {
				t.Errorf("tells after a park following the retry = %d, want two", len(history.Tells))
			}
		})
	}
}

// TestParkToldNotAskedKickNamesOnlyTheRetry checks that a kick of an epic an orchestrator park holds is refused with
// the retry, which ends the park, and names no park question. The refusal writes nothing.
func TestParkToldNotAskedKickNamesOnlyTheRetry(t *testing.T) {
	t.Parallel()
	for _, path := range toldNotAskedPaths() {
		t.Run(path.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := openEpicStore(t)
			createEpic(t, s, fullEpic(claimEpic))
			path.park(t, s, path.reason)
			before := kickRows(t, s)

			requireRefusal(t, s.KickEpic(ctx, claimEpic, "Try again", Maker{}, claimedAt()),
				"epic "+claimEpic+" is parked, so no turn claims a kick until the park ends; end the park with orrery "+
					"change retry "+claimEpic+", then kick it")
			requireNoKickWrite(t, s, before)
		})
	}
}
