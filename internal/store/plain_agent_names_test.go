package store

import (
	"context"
	"testing"
)

// plainAgentNamesVersion is the store version before 00228, which rewrites the read-only agent names to the plain ones.
const plainAgentNamesVersion = 227

// seedReadOnlyNames stores invented rows naming the read-only profiles at plainAgentNamesVersion: an open step and an
// ended one, a waiting evidence run and an ended one, a Requirement, a task, an epic's checks and a planner action,
// and an open step that already names a plain profile.
func seedReadOnlyNames(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	steps := []struct{ id, agent, endValue string }{
		{"ro-step-open", "sonnet-high-ro", ""},
		{"ro-step-ended", "sonnet-high-ro", "done"},
		{"ro-step-plain", "opus-high", ""},
	}
	for _, step := range steps {
		if _, err := s.db.DB.ExecContext(ctx, `INSERT INTO steps
			(id, agent, prompt, output_schema, workspace, revision, worktree, done_value, read_only, owned, gate,
			 gate_limit, started, checks, result, status, end_value, reason, ended)
			VALUES (?, ?, 'judge it with sonnet-high-ro', '{}', '/ws', 'rev', '/wt', 'DONE', 1, '[]', '[]',
			 0, 1, '[]', '', '', ?, '', 0)`,
			step.id, step.agent, step.endValue); err != nil {
			t.Fatalf("insert step %s: %v", step.id, err)
		}
	}
	runs := []struct{ id, state string }{
		{"ro-run-waiting", "waiting"},
		{"ro-run-ended", "ended"},
	}
	for _, run := range runs {
		if _, err := s.db.DB.ExecContext(ctx, `INSERT INTO evidence_runs
			(id, epic, item, revision, phase, source, state, spec, created)
			VALUES (?, 'ro/epic', 'E1', 'rev', 'green', 'captured', ?, '{"judge":"haiku-high-ro"}', 1)`,
			run.id, run.state); err != nil {
			t.Fatalf("insert evidence run %s: %v", run.id, err)
		}
	}
	stmts := []string{
		`INSERT INTO epic_requirements (epic, position, id, text, evidence, kind, item)
			VALUES ('ro/epic', 0, 'R1', 'it holds', '', 'behaviour', '{"judge":"opus-xhigh-ro"}')`,
		`INSERT INTO epic_tasks (epic, seq, turn, title, deliverable, evidence)
			VALUES ('ro/epic', 1, 1, 'T1', 'it', '[{"judge":"fable-high-ro"},{"judge":"sonnet-low-ro"}]')`,
		`INSERT INTO epics (id, repository, title, approved, intent, care, approach, release_then, checks, phase,
			created, changed)
			VALUES ('ro/epic', '/repo', 'ro', '', '', '', '', '', 'judged by haiku-medium-ro', 'building', 1, 1)`,
		`INSERT INTO planner_actions (epic, turn, position, kind, reason, state, item)
			VALUES ('ro/epic', 1, 0, 'amend_evidence', 'why', 'pending', '{"judge":"opus-high-ro"}')`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.DB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}
}

// readText returns the one text value query reads.
func readText(t *testing.T, s *Store, query string, args ...any) string {
	t.Helper()
	var text string
	if err := s.db.DB.QueryRowContext(context.Background(), query, args...).Scan(&text); err != nil {
		t.Fatalf("read %q: %v", query, err)
	}
	return text
}

// TestPlainAgentNamesMigrationRewritesLiveNames migrates a store holding the read-only names through 00228. Each name
// that work still reads becomes the plain profile: an open step's agent, a waiting run's spec, a Requirement's item, a
// task's evidence, an epic's checks and a planner action's item. An ended step and an ended run keep the name they ran
// under, a step's prompt is not rewritten, and a step already naming a plain profile is unchanged.
func TestPlainAgentNamesMigrationRewritesLiveNames(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, provider := storeAtVersion(t, plainAgentNamesVersion)
	seedReadOnlyNames(t, s)

	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatalf("Up of 00228 from version %d: %v", plainAgentNamesVersion, err)
	}

	cases := []struct {
		name, query, want string
		args              []any
	}{
		{"open step agent", `SELECT agent FROM steps WHERE id = ?`, "sonnet-high", []any{"ro-step-open"}},
		{"ended step agent", `SELECT agent FROM steps WHERE id = ?`, "sonnet-high-ro", []any{"ro-step-ended"}},
		{"plain step agent", `SELECT agent FROM steps WHERE id = ?`, "opus-high", []any{"ro-step-plain"}},
		{"open step prompt", `SELECT prompt FROM steps WHERE id = ?`, "judge it with sonnet-high-ro",
			[]any{"ro-step-open"}},
		{"waiting run spec", `SELECT spec FROM evidence_runs WHERE id = ?`, `{"judge":"haiku-high"}`,
			[]any{"ro-run-waiting"}},
		{"ended run spec", `SELECT spec FROM evidence_runs WHERE id = ?`, `{"judge":"haiku-high-ro"}`,
			[]any{"ro-run-ended"}},
		{
			"requirement item",
			`SELECT item FROM epic_requirements WHERE epic = 'ro/epic'`,
			`{"judge":"opus-xhigh"}`,
			nil,
		},
		{"task evidence", `SELECT evidence FROM epic_tasks WHERE epic = 'ro/epic'`,
			`[{"judge":"fable-high"},{"judge":"sonnet-low"}]`, nil},
		{"epic checks", `SELECT checks FROM epics WHERE id = 'ro/epic'`, "judged by haiku-medium", nil},
		{
			"planner action item",
			`SELECT item FROM planner_actions WHERE epic = 'ro/epic'`,
			`{"judge":"opus-high"}`,
			nil,
		},
	}
	for _, c := range cases {
		if got := readText(t, s, c.query, c.args...); got != c.want {
			t.Errorf("%s after Up = %q, want %q", c.name, got, c.want)
		}
	}
}
