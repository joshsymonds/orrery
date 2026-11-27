package store

import (
	"context"
	"testing"
)

// TestIntegrateRoundSignatureMigrationBackfillsRestarts checks that the migration adding integrate_rounds' signature
// gives a round recorded before it, at the version just before it, whose step ended engine_restarted the signature of a restarted round, so the rounds
// after it pass over it, and leaves every other round with none.
func TestIntegrateRoundSignatureMigrationBackfillsRestarts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	images, err := storeImages.versions()
	if err != nil {
		t.Fatalf("make store version images: %v", err)
	}
	var before int64
	for version := range images {
		if version < 145 {
			before = max(before, version)
		}
	}
	s, provider := storeAtVersion(t, before)
	for _, step := range []struct{ id, end string }{{"step-restarted", "engine_restarted"}, {"step-stopped", "stopped"}} {
		if _, err := s.fixtureExec(ctx, `INSERT INTO steps (id, agent, prompt, output_schema, workspace, revision,
			worktree, done_value, read_only, owned, gate, gate_limit, started, checks, result, status, end_value, reason,
			ended) VALUES (?, 'a', 'p', '{}', '/w', 'r', '/wt', 'done', 0, '[]', '[]', 0, 1, '[]', '', 'failed', ?, '',
			2)`, step.id, step.end); err != nil {
			t.Fatalf("insert step %s: %v", step.id, err)
		}
	}
	for round, step := range []string{"step-restarted", "step-stopped"} {
		if _, err := s.fixtureExec(ctx, `INSERT INTO integrate_rounds
			(epic, path, attempt, task, round, step, verdict, created) VALUES ('e', 'p', 1, 2, ?, ?, 'ended', 3)`,
			round+1, step); err != nil {
			t.Fatalf("insert round %d: %v", round+1, err)
		}
	}
	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	for round, want := range map[int]string{1: "end engine_restarted", 2: ""} {
		var got string
		if err := s.db.QueryRowContext(ctx, `SELECT signature FROM integrate_rounds WHERE round = ?`, round).
			Scan(&got); err != nil {
			t.Fatalf("read round %d: %v", round, err)
		}
		if got != want {
			t.Errorf("round %d signature = %q, want %q", round, got, want)
		}
	}
}
