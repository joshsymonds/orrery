package store

import "testing"

// gateTestRunsDownAndUp is the walk's check of 00144_gate_test_runs.sql: its Down drops the step column of
// epic_node_checks, keeping each check's other columns, and makes the epic_task_test_runs table again, empty; its Up
// drops that table again and gives every check that was stored an empty step.
func gateTestRunsDownAndUp() migrationCheck {
	return migrationCheck{
		seed: func(t *testing.T, s *Store) {
			t.Helper()
			if _, err := s.db.DB.Exec(`INSERT INTO epic_node_checks
				(id, epic, step, path, revision, argv, limit_seconds, needs, state, created)
				VALUES ('c1', '', 'step-1', 'step step-1 round 1', 'rev-1', '["sh","-c","go test ./..."]', 60, '[]',
				'running', 1700000000)`,
			); err != nil {
				t.Fatalf("insert node check: %v", err)
			}
		},
		down: func(t *testing.T, s *Store) {
			t.Helper()
			if hasAny(columnsOf(t, s, "epic_node_checks"), "step") {
				t.Errorf("epic_node_checks columns after Down = %v, want no step", columnsOf(t, s, "epic_node_checks"))
			}
			if !tableNames(t, s)["epic_task_test_runs"] {
				t.Errorf("epic_task_test_runs after Down: absent, want it made again")
			}
			var path string
			if err := s.db.DB.QueryRow(`SELECT path FROM epic_node_checks WHERE id = 'c1'`).Scan(&path); err != nil ||
				path != "step step-1 round 1" {
				t.Errorf("node check after Down = path %q (err %v), want it kept", path, err)
			}
		},
		up: func(t *testing.T, s *Store) {
			t.Helper()
			if tableNames(t, s)["epic_task_test_runs"] {
				t.Errorf("epic_task_test_runs after Up: present, want it dropped")
			}
			// The check is read over its own columns: the store's queries select the cost columns that
			// 00163_gate_cost.sql adds, which this walk's version predates.
			var step, path string
			query := `SELECT step, path FROM epic_node_checks WHERE id = 'c1'`
			if err := s.db.DB.QueryRow(query).Scan(&step, &path); err != nil {
				t.Fatalf("read node check after Up: %v", err)
			}
			if step != "" || path != "step step-1 round 1" {
				t.Errorf("node check after Down and Up = step %q path %q, want it kept with no step", step, path)
			}
		},
	}
}
