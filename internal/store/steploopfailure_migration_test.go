package store

import (
	"context"
	"testing"
)

// stepLoopFailureDownAndUp checks migration 00135_step_loop_failure.sql, which drops a step's continue count and adds
// the rounds its loop sent back with their repeat keys. The seeded step is mid-loop with two rounds sent back. The Down
// takes the rounds away and gives the step back its count at 0, beside the round it kept; the Up drops the count and
// gives the step back the rounds column, empty, since the Down lost the rounds, and the round is kept through both.
func stepLoopFailureDownAndUp() migrationCheck {
	return migrationCheck{
		seed: func(t *testing.T, s *Store) {
			t.Helper()
			// A version 135 store has no column a later migration adds, which the step queries name, so the row is a
			// raw insert of the one a StepAdd with no epic stores, with its loop set in SQL.
			if _, err := s.db.DB.ExecContext(context.Background(), `INSERT INTO steps (id, agent, prompt,
			output_schema, workspace, revision, worktree, checkout_head, checkout_hash, done_value, read_only, owned,
			unowned, gate, gate_name, gate_source, gate_needs, gate_limit, model_limit, started, checks, result, status,
			end_value, reason, ended, doing, verdicts, epic, task, loop_stage, loop_stage_from, agents, caller)
			VALUES ('s1', 'implementer', 'do it', '', '', '', '', '', '', '', 0, 'null', 0, 'null', '', '', 'null', 0, 0,
			1700000000, '[]', '', '', '', '', 0, '', '[]', '', '', 'turn', 1700000000, '', '')`); err != nil {
				t.Fatalf("seed step s1: %v", err)
			}
			if _, err := s.db.DB.ExecContext(context.Background(),
				`UPDATE steps SET loop_round = 3, loop_failures = '[{"round":1,"key":"example-key-1"},`+
					`{"round":2,"key":"example-key-2"}]' WHERE id = 's1'`); err != nil {
				t.Fatalf("set loop of step s1: %v", err)
			}
		},
		down: func(t *testing.T, s *Store) {
			t.Helper()
			if hasAny(columnsOf(t, s, "steps"), "loop_failures") {
				t.Errorf("steps columns after Down = %v, want no loop_failures", columnsOf(t, s, "steps"))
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
			var round int
			var failures string
			if err := s.db.DB.QueryRow(`SELECT loop_round, loop_failures FROM steps WHERE id = 's1'`).Scan(
				&round, &failures,
			); err != nil {
				t.Fatalf("read loop after Up: %v", err)
			}
			if round != 3 || failures != "[]" {
				t.Errorf("loop after Down and Up = round %d rounds sent back %q, want round 3 and []", round, failures)
			}
		},
		// The Down adds loop_continues back after the steps' last column, where 00015_step_readopt.sql put it after
		// loop_round.
		columnsAtEnd: "steps",
	}
}
