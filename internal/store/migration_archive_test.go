package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
)

// This file checks the archives of the migrations that remove history: 00133_tell_audience.sql keeps the usage-limit
// rows of notice_history in archived_notice_history_limits, 00134_integrator_positions.sql keeps the later integrator
// rounds in archived_release_integrator_rounds, and 00155_drop_met_at_base_park.sql keeps the Met at base rows, the
// Requirements' drops, and the epics and questions it rewrites in its archived_met_at_base tables. Each archive holds
// exactly what its Up removed, the Down puts it back, and the Up after it archives it again, so nothing is lost.

// The columns of a notice_history row with its limit key, as 00133 archives it.
const noticeHistoryLimitColumns = `id, pane, session, epic, limit_key, alert, state, title, body, block, block_ref, time,
	read, host`

// The columns of an epic_release_runs row, as 00134 archives it.
const releaseRunColumns = `epic, part, position, attempt, step, start, head, finish, commits, evidence, passed, reason,
	at`

// execAll runs each statement on db, failing the test on the first that errs.
func execAll(t *testing.T, db *sql.DB, statements ...string) {
	t.Helper()
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("exec: %v\n%s", err, statement)
		}
	}
}

// snapshot returns the rows of each query, so a round trip can be compared with what was there before it.
func snapshot(t *testing.T, db *sql.DB, queries []string) [][][]any {
	t.Helper()
	out := make([][][]any, len(queries))
	for i, query := range queries {
		out[i] = queryRows(t, db, query)
	}
	return out
}

// losslessCheck returns the walk's check of a migration that archives what its Up removes: seed writes the live rows and
// archive rows a store at the migration's version holds, down checks what the Down restored, and the Up after the Down
// must leave every query of state reading as it did before the Down.
func losslessCheck(
	seed []string, state []string, down func(t *testing.T, s *Store), columnsAtEnd string,
) migrationCheck {
	var before [][][]any
	return migrationCheck{
		seed: func(t *testing.T, s *Store) {
			t.Helper()
			execAll(t, s.db.DB, seed...)
			before = snapshot(t, s.db.DB, state)
		},
		down: down,
		up: func(t *testing.T, s *Store) {
			t.Helper()
			if got := snapshot(t, s.db.DB, state); !reflect.DeepEqual(got, before) {
				t.Errorf("rows after the Down and Up = %v, want them as before the Down, %v", got, before)
			}
		},
		columnsAtEnd: columnsAtEnd,
	}
}

// TestMigration00133ArchivesTheLimitNoticeHistory: the usage-limit rows of notice_history leave it whole for
// archived_notice_history_limits, with their limit key, and the alert row stays.
func TestMigration00133ArchivesTheLimitNoticeHistory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	fixture := openStoreAtVersion(t, path, 132)
	execAll(t, fixture,
		`INSERT INTO notice_history (id, pane, session, epic, limit_key, alert, state, title, body, block, block_ref,
			time, read, host) VALUES
			(3, '', '', '', 'five_hour@1700000000', '', 'limited', 'Limit reached', 'Resets 15:10.', '', '',
			1700000100, 1, ''),
			(4, '', '', '', '', 'disk-full', 'firing', 'disk nearly full', 'disk at 95%', '', '', 1700000200, 0, ''),
			(5, '', '', '', 'seven_day@1700500000', '', 'limited', 'Weekly limit', 'Resets Monday.', '', '',
			1700000300, 0, '')`,
	)
	removed := queryRows(t, fixture, `SELECT `+noticeHistoryLimitColumns+` FROM notice_history WHERE limit_key <> ''
		ORDER BY id`)
	if err := fixture.Close(); err != nil {
		t.Fatalf("close fixture: %v", err)
	}
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open at version 132: %v", err)
	}
	defer s.Close()

	archived := queryRows(t, s.db.DB, `SELECT `+noticeHistoryLimitColumns+` FROM archived_notice_history_limits
		ORDER BY id`)
	if len(removed) != 2 || !reflect.DeepEqual(archived, removed) {
		t.Errorf("archived limit notices = %v, want the two removed rows %v", archived, removed)
	}
	if live := queryRows(t, s.db.DB, `SELECT id, alert FROM notice_history ORDER BY id`); !reflect.DeepEqual(
		live, [][]any{{int64(4), "disk-full"}}) {
		t.Errorf("notice_history after Open = %v, want the alert row alone", live)
	}
}

// tellAudienceDownAndUp is the walk's check of 00133_tell_audience.sql: its Down adds limit_key back at the end of
// notice_history and puts the archived limit notice back under its id, and the Up archives it again.
func tellAudienceDownAndUp() migrationCheck {
	return losslessCheck(
		[]string{
			`INSERT INTO notice_history (id, pane, session, epic, alert, state, title, body, block, block_ref, time,
				read, host) VALUES (4, '', '', '', 'disk-full', 'firing', 'disk nearly full', 'disk at 95%', '', '',
				1700000200, 0, '')`,
			`INSERT INTO archived_notice_history_limits (id, pane, session, epic, limit_key, alert, state, title, body,
				block, block_ref, time, read, host, archived) VALUES (3, '', '', '', 'five_hour@1700000000', '',
				'limited', 'Limit reached', 'Resets 15:10.', '', '', 1700000100, 1, '', 1700000400)`,
		},
		[]string{
			`SELECT id, alert, state, title, body, time, read FROM notice_history ORDER BY id`,
			`SELECT ` + noticeHistoryLimitColumns + ` FROM archived_notice_history_limits ORDER BY id`,
		},
		func(t *testing.T, s *Store) {
			t.Helper()
			if tableNames(t, s)["archived_notice_history_limits"] {
				t.Errorf("archived_notice_history_limits after Down: present, want dropped")
			}
			got := queryRows(t, s.db.DB, `SELECT id, limit_key, title, time, read FROM notice_history ORDER BY id`)
			want := [][]any{{int64(3), "five_hour@1700000000", "Limit reached", int64(1700000100), true},
				{int64(4), "", "disk nearly full", int64(1700000200), false}}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("notice_history after Down = %v, want the limit row back %v", got, want)
			}
		},
		"notice_history",
	)
}

// TestMigration00134ArchivesTheLaterIntegratorRounds: the second and third rounds of a generation leave
// epic_release_runs whole, at their old positions, for archived_release_integrator_rounds.
func TestMigration00134ArchivesTheLaterIntegratorRounds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	fixture := openStoreAtVersion(t, path, 133)
	execAll(t, fixture,
		`INSERT INTO epic_release_runs (epic, part, position, attempt, step, start, head, finish, commits, evidence,
			passed, reason, at) VALUES
			('repo/epic', 'integrator', 1, 1, 'st-1', 's1', 'gen0-round1', 'f1', '[]', '[]', 0, 'red', 100),
			('repo/epic', 'integrator', 2, 1, 'st-2', 's2', 'gen0-round2', 'f2', '["c2"]', '[]', 0, 'red again', 200),
			('repo/epic', 'integrator', 3, 2, 'st-3', 's3', 'gen0-round3', 'f3', '["c3"]', '["e3"]', 1, '', 300),
			('repo/epic', 'integrator', 4, 1, 'st-4', 's4', 'gen1-round1', 'f4', '[]', '[]', 1, '', 400)`,
	)
	removed := queryRows(t, fixture, `SELECT `+releaseRunColumns+` FROM epic_release_runs
		WHERE part = 'integrator' AND position IN (2, 3) ORDER BY position`)
	if err := fixture.Close(); err != nil {
		t.Fatalf("close fixture: %v", err)
	}
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open at version 133: %v", err)
	}
	defer s.Close()

	archived := queryRows(t, s.db.DB, `SELECT `+releaseRunColumns+` FROM archived_release_integrator_rounds
		ORDER BY position`)
	if len(removed) != 2 || !reflect.DeepEqual(archived, removed) {
		t.Errorf("archived integrator rounds = %v, want the two removed rounds %v", archived, removed)
	}
}

// integratorPositionsDownAndUp is the walk's check of 00134_integrator_positions.sql: its Down moves the first rounds
// back to 3 * generation + 1 and puts the archived rounds back at their positions, and the Up archives them again.
func integratorPositionsDownAndUp() migrationCheck {
	return losslessCheck(
		[]string{
			`INSERT INTO epic_release_runs (epic, part, position, attempt, step, start, head, finish, commits,
				evidence, passed, reason, at) VALUES
				('repo/epic', 'integrator', 1, 1, 'st-1', 's1', 'gen0-round1', 'f1', '[]', '[]', 0, 'red', 100),
				('repo/epic', 'integrator', 2, 1, 'st-4', 's4', 'gen1-round1', 'f4', '[]', '[]', 1, '', 400)`,
			`INSERT INTO archived_release_integrator_rounds (epic, part, position, attempt, step, start, head, finish,
				commits, evidence, passed, reason, at, archived) VALUES
				('repo/epic', 'integrator', 2, 1, 'st-2', 's2', 'gen0-round2', 'f2', '["c2"]', '[]', 0, 'red again',
				200, 500),
				('repo/epic', 'integrator', 3, 2, 'st-3', 's3', 'gen0-round3', 'f3', '["c3"]', '["e3"]', 1, '', 300,
				500)`,
		},
		[]string{
			`SELECT ` + releaseRunColumns + ` FROM epic_release_runs ORDER BY part, position, attempt`,
			`SELECT ` + releaseRunColumns + ` FROM archived_release_integrator_rounds ORDER BY position`,
		},
		func(t *testing.T, s *Store) {
			t.Helper()
			if tableNames(t, s)["archived_release_integrator_rounds"] {
				t.Errorf("archived_release_integrator_rounds after Down: present, want dropped")
			}
			got := queryRows(t, s.db.DB, `SELECT position, attempt, head FROM epic_release_runs ORDER BY position`)
			want := [][]any{{int64(1), int64(1), "gen0-round1"}, {int64(2), int64(1), "gen0-round2"},
				{int64(3), int64(2), "gen0-round3"}, {int64(4), int64(1), "gen1-round1"}}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("integrator rounds after Down = %v, want every round at its old position %v", got, want)
			}
		},
		"",
	)
}
