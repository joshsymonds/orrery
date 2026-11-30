package store

import "testing"

// taskBuildRepeatsDownAndUp checks migration 00137_task_build_repeats.sql. Its Down gives epic_tasks back the count of
// no verdicts in a row that 00021_task_build.sql added and the rebriefs column of 00077_gambit_ladder.sql, and takes
// away the no verdicts and the decided keys; its Up drops the count again and gives the tasks back decided and
// no_verdicts. The Down adds no_verdict back after the table's last column, where 00021_task_build.sql put it after
// rerun.
func taskBuildRepeatsDownAndUp() migrationCheck {
	return migrationCheck{
		down: func(t *testing.T, s *Store) {
			t.Helper()
			columns := columnsOf(t, s, "epic_tasks")
			if hasAny(columns, "no_verdicts", "decided") || !hasAll(columns, "no_verdict", "rebriefs") {
				t.Errorf("epic_tasks columns after Down = %v, want no_verdict and rebriefs, and no no_verdicts or "+
					"decided", columns)
			}
		},
		up: func(t *testing.T, s *Store) {
			t.Helper()
			columns := columnsOf(t, s, "epic_tasks")
			if hasAny(columns, "no_verdict", "rebriefs") || !hasAll(columns, "no_verdicts", "decided") {
				t.Errorf("epic_tasks columns after Up = %v, want no_verdicts and decided, and no no_verdict or "+
					"rebriefs", columns)
			}
		},
		columnsAtEnd: "epic_tasks",
	}
}
