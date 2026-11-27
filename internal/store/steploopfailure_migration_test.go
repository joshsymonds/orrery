package store

import (
	"context"
	"testing"
)

// stepLoopFailureDownAndUp checks migration 00135_step_loop_failure.sql, which drops a step's continue count and adds
// the repeat key of the latest round its loop sent back. The seeded step is mid-loop with a key. The Down takes the key
// away and gives the step back its count at 0, beside the round it kept; the Up drops the count and gives the step back
// the key column, empty, since the Down lost the key, and the round is kept through both.
func stepLoopFailureDownAndUp() migrationCheck {
	return migrationCheck{
		seed: func(t *testing.T, s *Store) {
			t.Helper()
			if err := s.ApplyEngine(context.Background(), []EngineOp{
				stepAddOf("s1"), StepLoop{ID: "s1", Round: 3, Failure: "example-repeat-key"},
			}, engineNowAt()); err != nil {
				t.Fatalf("ApplyEngine: %v", err)
			}
		},
		down: func(t *testing.T, s *Store) {
			t.Helper()
			if hasAny(columnsOf(t, s, "steps"), "loop_failure") {
				t.Errorf("steps columns after Down = %v, want no loop_failure", columnsOf(t, s, "steps"))
			}
			var round, continues int
			if err := s.db.DB.QueryRow(`SELECT loop_round, loop_continues FROM steps WHERE id = 's1'`).Scan(
				&round, &continues,
			); err != nil {
				t.Fatalf("read loop after Down: %v", err)
			}
			if round != 3 || continues != 0 {
				t.Errorf("loop after Down = round %d continues %d, want round 3 and continues 0", round, continues)
			}
		},
		up: func(t *testing.T, s *Store) {
			t.Helper()
			if hasAny(columnsOf(t, s, "steps"), "loop_continues") {
				t.Errorf("steps columns after Up = %v, want no loop_continues", columnsOf(t, s, "steps"))
			}
			row, err := s.Step(context.Background(), "s1")
			if err != nil {
				t.Fatalf("Step after Up: %v", err)
			}
			if row.LoopRound != 3 || row.LoopFailure != "" {
				t.Errorf("loop after Down and Up = round %d key %q, want round 3 and no key", row.LoopRound,
					row.LoopFailure)
			}
		},
		// The Down adds loop_continues back after the steps' last column, where 00015_step_readopt.sql put it after
		// loop_round.
		columnsAtEnd: "steps",
	}
}
