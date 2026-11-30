package store

import (
	"context"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
)

// TestMigration00134MovesIntegratorRoundsToOnePositionAGeneration checks migration 00134_integrator_positions.sql on a
// store at version 133 that holds the rows of an integrator that ran up to three rounds a generation: the first round
// of generations 0, 1 and 2 at positions 1, 4 and 7, and the second and third rounds of generation 0 at 2 and 3. The
// first rounds move to positions 1, 2 and 3, the later rounds are gone, and a release run of another part keeps its
// position.
func TestMigration00134MovesIntegratorRoundsToOnePositionAGeneration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	fixture := openStoreAtVersion(t, path, 133)
	const epic = "orrery-0123456/integrator-rounds"
	for _, row := range []struct {
		part     string
		position int64
		head     string
	}{
		{"integrator", 1, "gen0-round1"}, {"integrator", 2, "gen0-round2"}, {"integrator", 3, "gen0-round3"},
		{"integrator", 4, "gen1-round1"}, {"integrator", 7, "gen2-round1"}, {"step", 2, "step-2"},
	} {
		if _, err := fixture.ExecContext(
			ctx,
			`INSERT INTO epic_release_runs (epic, part, position, attempt, step, start,
			head, finish, commits, evidence, passed, reason, at) VALUES (?, ?, ?, 1, '', '', ?, '', '', '', 1, '', 0)`,
			epic,
			row.part,
			row.position,
			row.head,
		); err != nil {
			t.Fatalf("seed release run: %v", err)
		}
	}
	if err := fixture.Close(); err != nil {
		t.Fatalf("close fixture: %v", err)
	}
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open at version 133: %v", err)
	}
	defer s.Close()

	rows, err := s.db.QueryContext(ctx, `SELECT part, position, head FROM epic_release_runs WHERE epic = ?
		ORDER BY part, position`, epic)
	if err != nil {
		t.Fatalf("read release runs: %v", err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var part, head string
		var position int64
		if err = rows.Scan(&part, &position, &head); err != nil {
			t.Fatalf("scan release run: %v", err)
		}
		got = append(got, part+" "+head+" at "+strconv.FormatInt(position, 10))
	}
	if err = rows.Err(); err != nil {
		t.Fatalf("read release runs: %v", err)
	}
	want := []string{
		"integrator gen0-round1 at 1", "integrator gen1-round1 at 2", "integrator gen2-round1 at 3", "step step-2 at 2",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("release runs after Open = %q, want %q", got, want)
	}
	if want := ReleaseIntegratorPosition(2); want != 3 {
		t.Errorf("ReleaseIntegratorPosition(2) = %d, want 3, where the migration moved generation 2's round", want)
	}
}
