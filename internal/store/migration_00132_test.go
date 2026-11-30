package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// This file checks migrations 00132_due_probe.sql and 00133_tell_audience.sql on a store at version 131 seeded the old
// way: a step held open by a limit with no known reset and no due row, a step held by a limit with a reset and its due
// row, an epic a planner limit paused with no due row, and an epic's tells as each writer stored them before tells
// recorded their audience. Open migrates the store to the newest version.

// The epics and steps TestMigrations00132And00133 seeds.
const (
	probedEpic       = "orrery-0123456/limit-paused"
	toldEpic         = "orrery-0123456/tells"
	probedStep       = "step-limited-no-reset"
	resetStep        = "step-limited-reset"
	resetStepResetAt = 1700100000
)

// seedProbeAndTellStore writes the rows of TestMigrations00132And00133 into fixture, a store at version 131.
func seedProbeAndTellStore(t *testing.T, fixture *sql.DB) {
	t.Helper()
	ctx := context.Background()
	seeds := []struct {
		stmt string
		args []any
	}{
		{`INSERT INTO steps (id, agent, prompt, output_schema, workspace, revision, worktree, done_value, read_only,
			owned, gate, gate_limit, started, checks, result, status, end_value, reason, ended, loop_limited,
			loop_limit_resets)
			VALUES (?, 'implementer', 'p', '{}', '/work', '', '', 'done', 1, '[]', '[]', 0, 1700000000, '[]', '', '',
			'', '', 0, 1, 0),
			(?, 'implementer', 'p', '{}', '/work', '', '', 'done', 1, '[]', '[]', 0, 1700000000, '[]', '', '',
			'', '', 0, 1, ?)`,
			[]any{probedStep, resetStep, resetStepResetAt}},
		{`INSERT INTO due_resumes (id, kind, target, resets, state) VALUES ('due-reset', 'step', ?, ?, 'due')`,
			[]any{resetStep, resetStepResetAt}},
		{`INSERT INTO epics (id, repository, title, approved, intent, care, approach, release_then, checks, phase,
			created, changed, paused, pause_source)
			VALUES (?, '/work/repo', 'Epic', 'approved line', 'intent', 'serious', 'approach', 'then', 'checks',
			'accepted', 1700000000, 1700000300, 1, 'limit'),
			(?, '/work/repo', 'Epic', 'approved line', 'intent', 'serious', 'approach', 'then', 'checks',
			'accepted', 1700000000, 1700000300, 0, '')`,
			[]any{probedEpic, toldEpic}},
		{`INSERT INTO epic_tells (epic, seq, text, at, question) VALUES
			(?, 1, 'T3 implementer moved refs/heads/feature (a to b)', 1700000100, 0),
			(?, 2, 'workflow node plan/S1/integrate moved refs/heads/main (c to d)', 1700000100, 0),
			(?, 3, 'T3 implementer moved refs/heads/main (e to f)', 1700000100, 4),
			(?, 4, 'planner turn 7 failed: checks_failed: tasks[0] wrong', 1700000100, 0),
			(?, 5, 'base moved from a to b, origin''s main', 1700000100, 0)`,
			[]any{toldEpic, toldEpic, toldEpic, toldEpic, toldEpic}},
	}
	for _, seed := range seeds {
		if _, err := fixture.ExecContext(ctx, seed.stmt, seed.args...); err != nil {
			t.Fatalf("seed fixture: %v", err)
		}
	}
}

func TestMigrations00132And00133(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	fixture := openStoreAtVersion(t, path, 131)
	seedProbeAndTellStore(t, fixture)
	if err := fixture.Close(); err != nil {
		t.Fatalf("close fixture: %v", err)
	}
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open at version 131: %v", err)
	}
	defer s.Close()

	rows, err := s.DueResumes(ctx)
	if err != nil {
		t.Fatalf("DueResumes: %v", err)
	}
	byTarget := make(map[string]DueResume, len(rows))
	for _, row := range rows {
		byTarget[row.Target] = row
	}
	if len(rows) != 3 {
		t.Fatalf("due rows after Open = %+v, want the reset's row and two probe rows", rows)
	}
	for _, target := range []string{probedStep, probedEpic} {
		row := byTarget[target]
		if !row.Probe || row.Attempt != 1 || !row.Resets.IsZero() || row.Since.Unix() < 1700000300 {
			t.Errorf("due row of %s after Open = %+v, want a probe row at attempt 1 stored at the migration", target,
				row)
		}
	}
	if row := byTarget[resetStep]; row.Probe || row.Resets.Unix() != resetStepResetAt {
		t.Errorf("due row of %s after Open = %+v, want its reset's row as it was", resetStep, row)
	}

	history, err := s.EpicHistory(ctx, toldEpic)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	want := []TellAudience{TellNone, TellNone, TellOwner, TellSteerer, TellOwner}
	if len(history.Tells) != len(want) {
		t.Fatalf("tells after Open = %+v, want %d", history.Tells, len(want))
	}
	for i, tell := range history.Tells {
		if tell.Audience != want[i] {
			t.Errorf("tell %d %q audience = %q, want %q", tell.Seq, tell.Text, tell.Audience, want[i])
		}
	}
}
