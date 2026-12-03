package store

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// TestUpkeepMigration_CreatesAndDropsTables checks that migration 00189_upkeep.sql creates the six upkeep tables and that
// its Down drops them, and that a second Up creates them again.
func TestUpkeepMigration_CreatesAndDropsTables(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, provider := storeAtVersion(t, 188)
	tables := func() []string {
		return schemaNames(t, s, `SELECT name FROM sqlite_master WHERE type = 'table'
			AND name IN ('upkeep_authorizations', 'upkeep_drafts', 'upkeep_epic_items', 'upkeep_epics',
			'upkeep_notices', 'upkeep_set_asides') ORDER BY name`)
	}
	want := []string{
		"upkeep_authorizations", "upkeep_drafts", "upkeep_epic_items", "upkeep_epics", "upkeep_notices",
		"upkeep_set_asides",
	}
	if got := tables(); len(got) != 0 {
		t.Fatalf("upkeep tables at version 188 = %v, want none", got)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("Up from version 188: %v", err)
	}
	if got := tables(); !slices.Equal(got, want) {
		t.Fatalf("upkeep tables after Up = %v, want %v", got, want)
	}
	if _, err := provider.DownTo(ctx, 188); err != nil {
		t.Fatalf("Down of 00189: %v", err)
	}
	if got := tables(); len(got) != 0 {
		t.Fatalf("upkeep tables after Down = %v, want none", got)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("Up of 00189 again: %v", err)
	}
	if got := tables(); !slices.Equal(got, want) {
		t.Fatalf("upkeep tables after the second Up = %v, want %v", got, want)
	}
}

// TestUpkeepMigration_AcceptMakerUpkeepAuthorization checks that 00189_upkeep.sql lets contract_states name the upkeep
// authorization as its maker, keeping the states stored before it, and that version 188 refuses that maker.
func TestUpkeepMigration_AcceptMakerUpkeepAuthorization(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, provider := storeAtVersion(t, 188)
	const contract = "orrery-0668c87/contract-upkeep"
	if _, err := s.fixtureExec(ctx, `INSERT INTO contracts (id, created) VALUES (?, 1700000300)`,
		contract); err != nil {
		t.Fatalf("insert contract: %v", err)
	}
	insertState := func(seq int, maker string) error {
		_, err := s.fixtureExec(ctx, `INSERT INTO contract_states
			(contract, seq, state, version, session, words, at, maker)
			VALUES (?, ?, 'proposed', 1, 'claude-writer', 'Store the contract', 1700000300, ?)`,
			contract, seq, maker)
		return err
	}
	stateRows := func() int {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM contract_states WHERE contract = ?`,
			contract).Scan(&n); err != nil {
			t.Fatalf("count contract states: %v", err)
		}
		return n
	}

	if err := insertState(1, "owner_serve"); err != nil {
		t.Fatalf("insert owner_serve state at version 188: %v", err)
	}
	err := insertState(2, StageMakerUpkeep)
	if err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
		t.Fatalf("insert upkeep_authorization state at version 188: err = %v, want the CHECK refusal", err)
	}

	if _, err = provider.Up(ctx); err != nil {
		t.Fatalf("Up from version 188: %v", err)
	}
	if got := stateRows(); got != 1 {
		t.Fatalf("contract states after Up = %d, want the 1 stored before it", got)
	}
	if err = insertState(2, StageMakerUpkeep); err != nil {
		t.Fatalf("insert upkeep_authorization state after Up: %v", err)
	}
	if got := stateRows(); got != 2 {
		t.Fatalf("contract states after the upkeep insert = %d, want 2", got)
	}
}
