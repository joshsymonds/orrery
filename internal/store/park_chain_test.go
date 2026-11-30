package store

import (
	"context"
	"testing"
	"time"
)

// parkChainStart is the second the park chain tests store their first park at. Each later park is stored a minute after
// the one before it, so a pass between two parks is stored between their seconds.
func parkChainStart() time.Time {
	return time.Unix(1700002000, 0)
}

// parkChainAt returns the second the park chain tests store park n at, counted from 1.
func parkChainAt(n int) time.Time {
	return parkChainStart().Add(time.Duration(n-1) * time.Minute)
}

// parkChainReason is the reason the park chain tests store park n with.
func parkChainReason(n int) string {
	return "workflow node check failed: run " + string(rune('0'+n))
}

// parkChainNode parks claimEpic as a node park, whose subject is empty, with the reason of park n at its second, so each
// such park joins the chain of the one before it.
func parkChainNode(t *testing.T, s *Store, n int) {
	t.Helper()
	if err := s.ParkEpic(
		context.Background(),
		claimEpic,
		ParkClassNode,
		parkChainReason(n),
		parkChainAt(n),
	); err != nil {
		t.Fatalf("ParkEpic %d: %v", n, err)
	}
}

// retryEpicAction is the planner action that ends the park of claimEpic, for reason.
func retryEpicAction(reason string) EpicActionInput {
	return EpicActionInput{Kind: ActionRetryEpic, Reason: reason}
}

// answerPark completes the next planner turn of claimEpic with actions and carries them out.
func answerPark(t *testing.T, s *Store, actions ...EpicActionInput) {
	t.Helper()
	completePlannerTurn(t, s, EpicPlan{Actions: actions})
	carryOutPending(t, s)
}

// parkChainCallsDownAndUp is the walk's check of 00118_park_chain_calls.sql: a park row stored as the owner's, with its
// heads, keeps its row when the Down drops its state and heads, and its Up adds them back as a park the planner answered
// with no heads, so a row's state and heads do not survive a Down.
func parkChainCallsDownAndUp() migrationCheck {
	return migrationCheck{
		seed: func(t *testing.T, s *Store) {
			t.Helper()
			if _, err := s.db.DB.Exec(`INSERT INTO epic_parks
				(epic, seq, class, subject, chain, reason, created, state, stored_base, candidate)
				VALUES ('repo/epic', 1, 'node', 'check', 1, 'the check failed', 1700000000, 'owner', 'base', 'cand')`,
			); err != nil {
				t.Fatalf("insert park row: %v", err)
			}
		},
		down: func(t *testing.T, s *Store) {
			t.Helper()
			if hasAny(columnsOf(t, s, "epic_parks"), "state", "stored_base", "candidate") {
				t.Errorf("epic_parks columns after Down = %v, want no state or heads", columnsOf(t, s, "epic_parks"))
			}
			var reason string
			if err := s.db.DB.QueryRow(`SELECT reason FROM epic_parks WHERE seq = 1`).Scan(&reason); err != nil ||
				reason != "the check failed" {
				t.Errorf("park row after Down = %q (err %v), want its reason kept", reason, err)
			}
		},
		up: func(t *testing.T, s *Store) {
			t.Helper()
			var state, base, candidate string
			if err := s.db.DB.QueryRow(`SELECT state, stored_base, candidate FROM epic_parks WHERE seq = 1`).Scan(
				&state, &base, &candidate); err != nil {
				t.Fatalf("read park row after Up: %v", err)
			}
			if state != parkStatePlanner || base != "" || candidate != "" {
				t.Errorf("park row after Down and Up = state %q, heads %q %q, want %q with no heads", state, base,
					candidate, parkStatePlanner)
			}
		},
	}
}
