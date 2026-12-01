package store

import (
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// This file checks migration 00173_contract_row_steps.sql, which adds the step, value and rated columns to
// contract_row_writes and the doing column to design_steps. The interfaces commit named that migration 00171 before it
// was renumbered. A store at version 170 holds invented row writes of one contract and one design step, and Open takes
// it to the newest version: each write reads with no step, no value and no rating, and the step with no doing. The
// migration's Down drops the four columns and keeps every row.

// contractRowStepsVersion is the version the migration walks up from: the store as 00170_park_state_hand_over.sql left
// it, whose contract_row_writes and design_steps have none of the columns the migration adds.
const contractRowStepsVersion = 170

// The invented records the row steps tests seed at contractRowStepsVersion.
const (
	rowStepsContract = "orrery-5e6f7a8/contract-older"
	rowStepsDesign   = "orrery-5e6f7a8/design-older"
	rowStepsStep     = "step-older"
	rowStepsWriter   = "claude-older-writer"
	rowStepsStart    = 1700000750
)

// seedRowStepsOlder writes two row writes of rowStepsContract and one design step of rowStepsDesign to s, which holds
// the columns of contractRowStepsVersion.
func seedRowStepsOlder(t *testing.T, s *Store) {
	t.Helper()
	writes := []sqlcgen.ContractRowWrite{
		{
			Contract: rowStepsContract, Seq: 1, Version: 1, Row: "F1", Action: RowActionWrite,
			Words: "Keep the failure", Maker: "owner_serve", Session: rowStepsWriter, At: 1700000700,
		},
		{
			Contract: rowStepsContract, Seq: 2, Version: 1, Row: "R1", Action: RowActionWrite, Depends: "F1",
			Words: "Keep the requirement", Session: rowStepsWriter, At: 1700000710,
		},
	}
	for _, write := range writes {
		if err := insertRowWrite107(t.Context(), s, write); err != nil {
			t.Fatalf("insert row write %d of %s: %v", write.Seq, write.Contract, err)
		}
	}
	if _, err := s.db.DB.ExecContext(t.Context(), `INSERT INTO design_steps
		(step, design, kind, subject, repository, revision, delta, created)
		VALUES (?, ?, 'research', 'Is the failure read?', '/work/older-repo', 'rev-older', 'an older delta', ?)`,
		rowStepsStep, rowStepsDesign, rowStepsStart); err != nil {
		t.Fatalf("insert design step %s: %v", rowStepsStep, err)
	}
}

// rowStepsWantWrites returns the row writes seedRowStepsOlder stores, each with no step, no value and no rating, as the
// migration gives every older row.
func rowStepsWantWrites() []ContractRowWrite {
	return []ContractRowWrite{
		{
			Contract: rowStepsContract, Seq: 1, Version: 1, Row: "F1", Action: RowActionWrite,
			Words: "Keep the failure", Maker: "owner_serve", Session: rowStepsWriter, At: 1700000700,
		},
		{
			Contract: rowStepsContract, Seq: 2, Version: 1, Row: "R1", Action: RowActionWrite, Depends: "F1",
			Words: "Keep the requirement", Session: rowStepsWriter, At: 1700000710,
		},
	}
}

// TestServerRestCompatMigrationReadsOlderRowWritesAndSteps migrates a store at contractRowStepsVersion to the migration
// and reads its row writes and design step back as they were, with the new fields empty: each write has no step and no
// value and sets no rating, and the step has no doing.
func TestServerRestCompatMigrationReadsOlderRowWritesAndSteps(t *testing.T) {
	t.Parallel()
	s, provider := storeAtVersion(t, contractRowStepsVersion)
	seedRowStepsOlder(t, s)
	if _, err := provider.UpByOne(t.Context()); err != nil {
		t.Fatalf("Up of 00173 from version %d: %v", contractRowStepsVersion, err)
	}

	writes, err := s.ContractRowWrites(t.Context(), rowStepsContract)
	if err != nil {
		t.Fatalf("ContractRowWrites after Up: %v", err)
	}
	if want := rowStepsWantWrites(); !reflect.DeepEqual(writes, want) {
		t.Fatalf("row writes after Up = %+v, want %+v", writes, want)
	}

	steps, err := s.DesignSteps(t.Context(), rowStepsDesign)
	if err != nil {
		t.Fatalf("DesignSteps after Up: %v", err)
	}
	want := []DesignStep{{
		Step: rowStepsStep, Design: rowStepsDesign, Kind: StepResearch, Subject: "Is the failure read?",
		Repository: "/work/older-repo", Revision: "rev-older", Delta: "an older delta", Doing: "",
		Created: time.Unix(rowStepsStart, 0),
	}}
	if !reflect.DeepEqual(steps, want) {
		t.Fatalf("design steps after Up = %+v, want %+v", steps, want)
	}
}

// TestServerRestCompatMigrationDownRemovesNewColumnsKeepsRows sets the new columns of a migrated store, so the Down has
// values to lose: the first write's step, its row value and its rating, and the step's doing. The Down removes the four
// columns and keeps every row with the columns it had before.
func TestServerRestCompatMigrationDownRemovesNewColumnsKeepsRows(t *testing.T) {
	t.Parallel()
	s, provider := storeAtVersion(t, contractRowStepsVersion)
	seedRowStepsOlder(t, s)
	if _, err := provider.UpByOne(t.Context()); err != nil {
		t.Fatalf("Up of 00173 from version %d: %v", contractRowStepsVersion, err)
	}
	if _, err := s.db.DB.ExecContext(t.Context(),
		`UPDATE contract_row_writes SET step = ?, value = ?, rated = 1 WHERE seq = 1`,
		rowStepsStep, `{"text":"Keep the failure."}`,
	); err != nil {
		t.Fatalf("set the new columns of row write 1: %v", err)
	}
	if _, err := s.db.DB.ExecContext(t.Context(),
		`UPDATE design_steps SET doing = ? WHERE step = ?`, "Read the failure rows", rowStepsStep,
	); err != nil {
		t.Fatalf("set the doing of step %s: %v", rowStepsStep, err)
	}
	seededWrites := rowsOf(t, s.db.DB, "contract_row_writes")
	seededSteps := rowsOf(t, s.db.DB, "design_steps")

	if _, err := provider.Down(t.Context()); err != nil {
		t.Fatalf("Down of 00173: %v", err)
	}
	if cols := columnsOf(t, s, "contract_row_writes"); hasAny(cols, "step", "value", "rated") {
		t.Errorf("contract_row_writes columns after Down = %v, want no step, value or rated", cols)
	}
	if hasAny(columnsOf(t, s, "design_steps"), "doing") {
		t.Errorf("design_steps columns after Down = %v, want no doing", columnsOf(t, s, "design_steps"))
	}

	keptWrites := rowsOf(t, s.db.DB, "contract_row_writes")
	if len(keptWrites) != len(seededWrites) {
		t.Fatalf("contract_row_writes after Down has %d rows, want %d", len(keptWrites), len(seededWrites))
	}
	if want := leadingColumns(seededWrites, keptWrites); !reflect.DeepEqual(keptWrites, want) {
		t.Errorf("contract_row_writes after Down = %v, want %v", keptWrites, want)
	}
	keptSteps := rowsOf(t, s.db.DB, "design_steps")
	if len(keptSteps) != len(seededSteps) {
		t.Fatalf("design_steps after Down has %d rows, want %d", len(keptSteps), len(seededSteps))
	}
	if want := leadingColumns(seededSteps, keptSteps); !reflect.DeepEqual(keptSteps, want) {
		t.Errorf("design_steps after Down = %v, want %v", keptSteps, want)
	}
}
