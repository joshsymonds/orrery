package store

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// Synthetic host names only. controllerMachineHost is the name the machine's host name gave the controller, on the rows
// stored before the controller had one name. controllerOneName is the controller's one name, and controllerOtherHost is
// another host, whose rows stay as they are.
const (
	controllerMachineHost = "synthetic-machine"
	controllerOneName     = "synthetic-desk"
	controllerOtherHost   = "synthetic-other"
)

// controllerSeed is one row a controllerRenameSeeds statement writes, with the table it is in.
type controllerSeed struct {
	table string
	stmt  string
	args  []any
}

// controllerRenameSeeds returns the rows to write: a row under the machine's host name and a row under another host in
// each table whose host column can name the controller. Where a table's key includes the host, a row under the one name
// also holds the key of a machine row, so the rename drops that machine row.
func controllerRenameSeeds() []controllerSeed {
	return []controllerSeed{
		{"steps", `INSERT INTO steps (id, agent, prompt, output_schema, workspace, revision, worktree, done_value,
		read_only, owned, started, checks, result, status, end_value, reason, ended, host)
		VALUES ($1, '', '', '', '', '', '', '', FALSE, '', 0, '', '', '', '', '', 0, $2)`,
			[]any{"step-machine", controllerMachineHost}},
		{"steps", `INSERT INTO steps (id, agent, prompt, output_schema, workspace, revision, worktree, done_value,
		read_only, owned, started, checks, result, status, end_value, reason, ended, host)
		VALUES ($1, '', '', '', '', '', '', '', FALSE, '', 0, '', '', '', '', '', 0, $2)`,
			[]any{"step-other", controllerOtherHost}},
		{"sessions", `INSERT INTO sessions (id, server, pane, host) VALUES ($1, '', '', $2)`,
			[]any{"session-machine", controllerMachineHost}},
		{"sessions", `INSERT INTO sessions (id, server, pane, host) VALUES ($1, '', '', $2)`,
			[]any{"session-other", controllerOtherHost}},
		{
			"pending_notices",
			`INSERT INTO pending_notices (id, pane, session, state, time, phase, due, delay_served, watch_logged,
		source_kind, host) VALUES (1, '%1', 's', '', 0, '', 0, FALSE, FALSE, '', $1)`,
			[]any{controllerMachineHost},
		},
		{
			"pending_notices",
			`INSERT INTO pending_notices (id, pane, session, state, time, phase, due, delay_served, watch_logged,
		source_kind, host) VALUES (2, '%2', 's', '', 0, '', 0, FALSE, FALSE, '', $1)`,
			[]any{controllerOtherHost},
		},
		{"notice_history", `INSERT INTO notice_history (pane, session, state, title, body, time, host)
		VALUES ('%1', 's', '', '', '', 0, $1)`, []any{controllerMachineHost}},
		{"notice_history", `INSERT INTO notice_history (pane, session, state, title, body, time, host)
		VALUES ('%1', 's', '', '', '', 0, $1)`, []any{controllerOtherHost}},
		{"put_off_questions", `INSERT INTO put_off_questions (kind, session_id, question, put_off_at, host)
		VALUES ('pane', 's', 'q', 0, $1)`, []any{controllerMachineHost}},
		{"put_off_questions", `INSERT INTO put_off_questions (kind, session_id, question, put_off_at, host)
		VALUES ('pane', 's', 'q', 0, $1)`, []any{controllerOneName}},
		{"put_off_questions", `INSERT INTO put_off_questions (kind, session_id, question, put_off_at, host)
		VALUES ('pane', 's', 'other', 0, $1)`, []any{controllerMachineHost}},
		{"put_off_questions", `INSERT INTO put_off_questions (kind, session_id, question, put_off_at, host)
		VALUES ('pane', 's', 'q', 0, $1)`, []any{controllerOtherHost}},
	}
}

// controllerRenameTables returns the tables controllerRenameSeeds writes, each with the hosts its rows read after the rename.
func controllerRenameTables() []string {
	return []string{
		"steps", "sessions", "pending_notices", "notice_history", "put_off_questions",
	}
}

// hostCountsOf returns how many rows of table read each host, by host. It fails the test on error.
func hostCountsOf(t *testing.T, s *Store, table string) map[string]int {
	t.Helper()
	rows, err := s.db.QueryContext(t.Context(), `SELECT host, COUNT(*) FROM `+table+` GROUP BY host`)
	if err != nil {
		t.Fatalf("count %s hosts: %v", table, err)
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var host string
		var n int
		if err := rows.Scan(&host, &n); err != nil {
			t.Fatalf("scan %s hosts: %v", table, err)
		}
		counts[host] = n
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate %s hosts: %v", table, err)
	}
	return counts
}

// TestControllerOneNameRenamesRows checks that RenameControllerHost renames the rows under the machine's host name in
// each table whose host column can name the controller, in one write: a row whose key the one name already holds is
// dropped rather than renamed; the rows of another host stay as they are; equal names rename nothing and write nothing;
// and an empty name is refused and writes nothing.
func TestControllerOneNameRenamesRows(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	if err := s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		for _, seed := range controllerRenameSeeds() {
			if _, err := db.ExecContext(ctx, seed.stmt, seed.args...); err != nil {
				return fmt.Errorf("seed a %s row: %w", seed.table, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("%v", err)
	}

	if _, err := s.RenameControllerHost(ctx, "", controllerOneName); err == nil {
		t.Fatal("RenameControllerHost from an empty name: got nil, want an error")
	}
	seeded := map[string]int{controllerMachineHost: 1, controllerOtherHost: 1}
	if got := hostCountsOf(t, s, "sessions"); !reflect.DeepEqual(got, seeded) {
		t.Fatalf("sessions hosts after the refused name = %v, want the rows as seeded", got)
	}

	renamed, err := s.RenameControllerHost(ctx, controllerMachineHost, controllerOneName)
	if err != nil {
		t.Fatalf("RenameControllerHost: %v", err)
	}
	// Every machine row is renamed except the put-off mark on q, whose key a one-name row already holds, so it is dropped.
	if want := int64(5); renamed != want {
		t.Fatalf("RenameControllerHost renamed %d rows, want %d", renamed, want)
	}
	want := map[string]map[string]int{
		"steps":             {controllerOneName: 1, controllerOtherHost: 1},
		"sessions":          {controllerOneName: 1, controllerOtherHost: 1},
		"pending_notices":   {controllerOneName: 1, controllerOtherHost: 1},
		"notice_history":    {controllerOneName: 1, controllerOtherHost: 1},
		"put_off_questions": {controllerOneName: 2, controllerOtherHost: 1},
	}
	for _, table := range controllerRenameTables() {
		if got := hostCountsOf(t, s, table); !reflect.DeepEqual(got, want[table]) {
			t.Errorf("%s hosts after the rename = %v, want %v", table, got, want[table])
		}
	}

	again, err := s.RenameControllerHost(ctx, controllerOneName, controllerOneName)
	if err != nil || again != 0 {
		t.Fatalf("RenameControllerHost of equal names = %d, %v; want 0 and nothing written", again, err)
	}
	for _, table := range controllerRenameTables() {
		if got := hostCountsOf(t, s, table); !reflect.DeepEqual(got, want[table]) {
			t.Errorf("%s hosts after the equal-name rename = %v, want %v", table, got, want[table])
		}
	}
}
