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
		{"epics", `INSERT INTO epics (id, repository, title, approved, intent, care, approach,
			release_then, checks, phase, created, changed, host)
			VALUES ($1, '', '', '', '', '', '', '', '', '', 0, 0, $2)`,
			[]any{"epic-machine", controllerMachineHost}},
		{"epics", `INSERT INTO epics (id, repository, title, approved, intent, care, approach,
			release_then, checks, phase, created, changed, host)
			VALUES ($1, '', '', '', '', '', '', '', '', '', 0, 0, $2)`,
			[]any{"epic-other", controllerOtherHost}},
		{"steps", `INSERT INTO steps (id, agent, prompt, output_schema, workspace, revision, worktree, done_value,
		read_only, owned, gate, gate_limit, started, checks, result, status, end_value, reason, ended, host)
		VALUES ($1, '', '', '', '', '', '', '', FALSE, '', '', 0, 0, '', '', '', '', '', 0, $2)`,
			[]any{"step-machine", controllerMachineHost}},
		{"steps", `INSERT INTO steps (id, agent, prompt, output_schema, workspace, revision, worktree, done_value,
		read_only, owned, gate, gate_limit, started, checks, result, status, end_value, reason, ended, host)
		VALUES ($1, '', '', '', '', '', '', '', FALSE, '', '', 0, 0, '', '', '', '', '', 0, $2)`,
			[]any{"step-other", controllerOtherHost}},
		{"designs", `INSERT INTO designs (id, title, conversation, created, host) VALUES ($1, '', '', 0, $2)`,
			[]any{"design-machine", controllerMachineHost}},
		{"designs", `INSERT INTO designs (id, title, conversation, created, host) VALUES ($1, '', '', 0, $2)`,
			[]any{"design-other", controllerOtherHost}},
		{"sessions", `INSERT INTO sessions (id, server, pane, host) VALUES ($1, '', '', $2)`,
			[]any{"session-machine", controllerMachineHost}},
		{"sessions", `INSERT INTO sessions (id, server, pane, host) VALUES ($1, '', '', $2)`,
			[]any{"session-other", controllerOtherHost}},
		{
			"epic_host_calls",
			`INSERT INTO epic_host_calls (epic, seq, call, host, started_at) VALUES ('epic-machine', 1, '', $1, 0)`,
			[]any{controllerMachineHost},
		},
		{
			"epic_host_calls",
			`INSERT INTO epic_host_calls (epic, seq, call, host, started_at) VALUES ('epic-other', 1, '', $1, 0)`,
			[]any{controllerOtherHost},
		},
		{"grants", `INSERT INTO grants (id, project, client_pid, client_start, pools, granted, host)
		VALUES ($1, '', 0, 0, '[]', 0, $2)`, []any{"grant-machine", controllerMachineHost}},
		{"grants", `INSERT INTO grants (id, project, client_pid, client_start, pools, granted, host)
		VALUES ($1, '', 0, 0, '[]', 0, $2)`, []any{"grant-other", controllerOtherHost}},
		{"holds", `INSERT INTO holds (host, member, since) VALUES ($1, 'gate-1', 0)`, []any{controllerMachineHost}},
		{"holds", `INSERT INTO holds (host, member, since) VALUES ($1, 'gate-1', 0)`, []any{controllerOneName}},
		{"holds", `INSERT INTO holds (host, member, since) VALUES ($1, 'gate-2', 0)`, []any{controllerMachineHost}},
		{"holds", `INSERT INTO holds (host, member, since) VALUES ($1, 'gate-1', 0)`, []any{controllerOtherHost}},
		{
			"grant_members",
			`INSERT INTO grant_members (host, member, grant_id, pool, position) VALUES ($1, 'member-1', 'g', 'p', 0)`,
			[]any{controllerMachineHost},
		},
		{
			"grant_members",
			`INSERT INTO grant_members (host, member, grant_id, pool, position) VALUES ($1, 'member-1', 'g', 'p', 0)`,
			[]any{controllerOneName},
		},
		{
			"grant_members",
			`INSERT INTO grant_members (host, member, grant_id, pool, position) VALUES ($1, 'member-2', 'g', 'p', 1)`,
			[]any{controllerMachineHost},
		},
		{
			"grant_members",
			`INSERT INTO grant_members (host, member, grant_id, pool, position) VALUES ($1, 'member-1', 'g', 'p', 0)`,
			[]any{controllerOtherHost},
		},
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
		{"pushed_notices", `INSERT INTO pushed_notices (pane, session, time, host) VALUES ('%1', 's', 0, $1)`,
			[]any{controllerMachineHost}},
		{"pushed_notices", `INSERT INTO pushed_notices (pane, session, time, host) VALUES ('%1', 's', 0, $1)`,
			[]any{controllerOneName}},
		{"pushed_notices", `INSERT INTO pushed_notices (pane, session, time, host) VALUES ('%2', 's', 0, $1)`,
			[]any{controllerOtherHost}},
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
		"epics", "steps", "designs", "sessions", "epic_host_calls", "grants", "holds", "grant_members",
		"pending_notices", "notice_history", "pushed_notices", "put_off_questions",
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
	if got := hostCountsOf(
		t,
		s,
		"epics",
	); !reflect.DeepEqual(
		got,
		map[string]int{controllerMachineHost: 1, controllerOtherHost: 1},
	) {
		t.Fatalf("epics hosts after the refused name = %v, want the rows as seeded", got)
	}

	renamed, err := s.RenameControllerHost(ctx, controllerMachineHost, controllerOneName)
	if err != nil {
		t.Fatalf("RenameControllerHost: %v", err)
	}
	// Every machine row is renamed except the two a one-name row of the same key already holds: a hold on gate-1, a
	// grant member on member-1, a pushed notice on %1, and a put-off mark on q. Their machine rows are dropped.
	if want := int64(11); renamed != want {
		t.Fatalf("RenameControllerHost renamed %d rows, want %d", renamed, want)
	}
	want := map[string]map[string]int{
		"epics":             {controllerOneName: 1, controllerOtherHost: 1},
		"steps":             {controllerOneName: 1, controllerOtherHost: 1},
		"designs":           {controllerOneName: 1, controllerOtherHost: 1},
		"sessions":          {controllerOneName: 1, controllerOtherHost: 1},
		"epic_host_calls":   {controllerOneName: 1, controllerOtherHost: 1},
		"grants":            {controllerOneName: 1, controllerOtherHost: 1},
		"holds":             {controllerOneName: 2, controllerOtherHost: 1},
		"grant_members":     {controllerOneName: 2, controllerOtherHost: 1},
		"pending_notices":   {controllerOneName: 1, controllerOtherHost: 1},
		"notice_history":    {controllerOneName: 1, controllerOtherHost: 1},
		"pushed_notices":    {controllerOneName: 1, controllerOtherHost: 1},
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
