package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// parkBoundVersion is the version migration 00129_park_bound_migrates.sql walks up from: the store as 00128 left it,
// which still holds the bound state and the retry_bound class.
const parkBoundVersion = 128

// seedParkBoundEpic inserts epic id in phase, parked with reason as park class parkClass, at parkBoundVersion.
func seedParkBoundEpic(t *testing.T, db *sql.DB, id, phase, parked, parkClass string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), `INSERT INTO epics
		(id, repository, title, approved, intent, care, approach, release_then, checks, phase, created, changed,
		parked, park_class)
		VALUES (?, '/work/repo', 'Epic', 'approved line', 'intent', 'serious', 'approach', 'then', 'checks', ?,
		1700000000, 1700000000, ?, ?)`, id, phase, parked, parkClass); err != nil {
		t.Fatalf("insert epic %s: %v", id, err)
	}
}

// seedParkBoundPark stores park seq of epic in class and state with reason, starting a chain of its own.
func seedParkBoundPark(t *testing.T, db *sql.DB, epic string, seq int64, class, state, reason string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), `INSERT INTO epic_parks
		(epic, seq, class, subject, chain, reason, created, state, stored_base, candidate)
		VALUES (?, ?, ?, '', ?, ?, 1700000100, ?, 'base-'||?, 'cand-'||?)`,
		epic, seq, class, seq, reason, state, epic, epic); err != nil {
		t.Fatalf("insert park %d of epic %s: %v", seq, epic, err)
	}
}

// seedParkBoundTrigger stores trigger id of epic with cause in state, at parkBoundVersion.
func seedParkBoundTrigger(t *testing.T, db *sql.DB, epic, id, cause, state string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), `INSERT INTO epic_triggers (epic, id, cause, state, turn, created)
		VALUES (?, ?, ?, ?, 0, 1700000100)`, epic, id, cause, state); err != nil {
		t.Fatalf("insert trigger %s of epic %s: %v", id, epic, err)
	}
}

// seedParkBoundQuestion stores question 1 of epic as the open park question of a park that is not final: it offers retry.
func seedParkBoundQuestion(t *testing.T, db *sql.DB, epic, text string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), `INSERT INTO epic_questions
		(epic, seq, turn, text, state, label, choices, offers_other)
		VALUES (?, 1, 0, ?, 'open', ?, '[{"id":"retry","does":"run the park again"}]', 0)`,
		epic, text, ParkLabel); err != nil {
		t.Fatalf("insert park question of epic %s: %v", epic, err)
	}
}

// parkBoundMigrate takes the store at parkBoundVersion through migration 00129.
func parkBoundMigrate(t *testing.T, provider *goose.Provider) {
	t.Helper()
	if _, err := provider.UpByOne(context.Background()); err != nil {
		t.Fatalf("Up of 00129 from version %d: %v", parkBoundVersion, err)
	}
}

// parkBoundRows returns each row of query as one line, its columns joined by spaces, in the order query gives.
func parkBoundRows(t *testing.T, db *sql.DB, query string, args ...any) []string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), query, args...)
	if err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns of %q: %v", query, err)
	}
	var lines []string
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err = rows.Scan(pointers...); err != nil {
			t.Fatalf("scan %q: %v", query, err)
		}
		parts := make([]string, len(values))
		for i, value := range values {
			parts[i] = fmt.Sprint(value)
		}
		lines = append(lines, strings.Join(parts, " "))
	}
	if err = rowsDone(rows); err != nil {
		t.Fatalf("read %q: %v", query, err)
	}
	return lines
}

// parkBoundParks returns the parks of epic as seq class state lines.
func parkBoundParks(t *testing.T, db *sql.DB, epic string) []string {
	t.Helper()
	return parkBoundRows(t, db, `SELECT seq, class, state FROM epic_parks WHERE epic = ? ORDER BY seq`, epic)
}

// parkBoundTriggers returns the triggers of epic as id state cause lines.
func parkBoundTriggers(t *testing.T, db *sql.DB, epic string) []string {
	t.Helper()
	return parkBoundRows(t, db, `SELECT id, state, cause FROM epic_triggers WHERE epic = ? ORDER BY id`, epic)
}

// TestParkBoundMigrates walks the store from parkBoundVersion through migration 00129, which moves the bound parks to
// planner and the retry_bound parks to handed_over, and reads each seeded epic after the Up as claimable or answerable.
func TestParkBoundMigrates(t *testing.T) {
	t.Parallel()

	t.Run("bound_becomes_planner_with_trigger", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s, provider := storeAtVersion(t, parkBoundVersion)
		db := s.db.DB
		// held holds its bound node park as its planner park, so the park gets the trigger that wakes the planner for it.
		seedParkBoundEpic(t, db, "held", phaseAccepted, "the node failed", "node")
		seedParkBoundPark(t, db, "held", 1, "node", "bound", "the node failed")
		// stored already holds the trigger its park would add, pending with another cause, which is left as it is.
		seedParkBoundEpic(t, db, "stored", phaseAccepted, "the task built", "task")
		seedParkBoundPark(t, db, "stored", 1, "task", "bound", "the task built")
		seedParkBoundTrigger(t, db, "stored", "park:1", "an earlier cause", "pending")
		// final is in a final phase, which gets no trigger, as insertTrigger gives.
		seedParkBoundEpic(t, db, "final", phaseDone, "the loop ran out", "loop")
		seedParkBoundPark(t, db, "final", 1, "loop", "bound", "the loop ran out")
		// older holds a bound park that is not its held park: its latest park is planner, and that one holds the epic.
		seedParkBoundEpic(t, db, "older", phaseAccepted, "the release step", "release_step")
		seedParkBoundPark(t, db, "older", 1, "release_step", "bound", "an earlier step")
		seedParkBoundPark(t, db, "older", 2, "release_step", "planner", "the release step")
		parkBoundMigrate(t, provider)

		wantParks := map[string][]string{
			"held":   {"1 node planner"},
			"stored": {"1 task planner"},
			"final":  {"1 loop planner"},
			"older":  {"1 release_step planner", "2 release_step planner"},
		}
		for epic, want := range wantParks {
			if got := parkBoundParks(t, db, epic); !slices.Equal(got, want) {
				t.Errorf("parks of %s after Up = %v, want %v", epic, got, want)
			}
		}
		wantTriggers := map[string][]string{
			"held":   {"park:1 pending the node failed"},
			"stored": {"park:1 pending an earlier cause"},
			"final":  nil,
			"older":  nil,
		}
		for epic, want := range wantTriggers {
			if got := parkBoundTriggers(t, db, epic); !slices.Equal(got, want) {
				t.Errorf("triggers of %s after Up = %v, want %v", epic, got, want)
			}
		}
		for _, epic := range []string{"held", "stored"} {
			if err := checkClaimable(ctx, sqlcgen.New(s.read), epic); err != nil {
				t.Errorf("epic %s after Up is not claimable: %v", epic, err)
			}
		}
		for _, epic := range []string{"final", "older"} {
			if err := checkClaimable(ctx, sqlcgen.New(s.read), epic); !errors.Is(err, ErrNotClaimable) {
				t.Errorf("epic %s after Up: checkClaimable = %v, want ErrNotClaimable", epic, err)
			}
		}
	})

	t.Run("retry_bound_becomes_handed_over_answerable", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s, provider := storeAtVersion(t, parkBoundVersion)
		db := s.db.DB
		seedParkBoundEpic(t, db, "owned", phaseAccepted, "the node failed twice", "retry_bound")
		seedParkBoundPark(t, db, "owned", 1, "retry_bound", "owner", "the node failed twice")
		seedParkBoundQuestion(t, db, "owned", "the node failed twice")
		parkBoundMigrate(t, provider)

		class := textOf(t, db, `SELECT park_class FROM epics WHERE id = ?`, "owned")
		if class != string(ParkClassHandedOver) {
			t.Errorf("park class of owned after Up = %q, want %q", class, ParkClassHandedOver)
		}
		if got, want := parkBoundParks(t, db, "owned"), []string{"1 handed_over owner"}; !slices.Equal(got, want) {
			t.Errorf("parks of owned after Up = %v, want %v", got, want)
		}
		question := textOf(t, db, `SELECT state FROM epic_questions WHERE epic = ? AND seq = 1`, "owned")
		if question != QuestionOpen {
			t.Errorf("park question of owned after Up = %q, want %q", question, QuestionOpen)
		}
		if _, err := requireAnswerable(ctx, sqlcgen.New(s.read), "owned", "", 1, ChoiceRetry); err != nil {
			t.Errorf("retry of the park question of owned after Up: %v, want it answerable", err)
		}
		if err := checkClaimable(ctx, sqlcgen.New(s.read), "owned"); !errors.Is(err, ErrNotClaimable) {
			t.Errorf("owned after Up: checkClaimable = %v, want ErrNotClaimable: the owner holds it", err)
		}
	})

	t.Run("state_admits_planner_and_owner_only", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s, provider := storeAtVersion(t, parkBoundVersion)
		parkBoundMigrate(t, provider)
		db := s.db.DB
		for seq, state := range []string{"planner", "owner"} {
			if _, err := db.ExecContext(ctx, `INSERT INTO epic_parks
				(epic, seq, class, subject, chain, reason, created, state)
				VALUES ('admits', ?, 'node', '', ?, 'the node failed', 1700000100, ?)`,
				seq+1, seq+1, state); err != nil {
				t.Errorf("insert a park in state %s: %v, want it admitted", state, err)
			}
		}
		_, err := db.ExecContext(ctx, `INSERT INTO epic_parks
			(epic, seq, class, subject, chain, reason, created, state)
			VALUES ('admits', 3, 'node', '', 3, 'the node failed', 1700000100, 'bound')`)
		assertCheckRefused(t, err)
	})

	t.Run("no_row_lost", func(t *testing.T) {
		t.Parallel()
		s, provider := storeAtVersion(t, parkBoundVersion)
		db := s.db.DB
		seedParkBoundEpic(t, db, "a", phaseAccepted, "the node failed twice", "retry_bound")
		seedParkBoundPark(t, db, "a", 1, "retry_bound", "owner", "the node failed twice")
		seedParkBoundEpic(t, db, "b", phaseAccepted, "the node failed", "node")
		seedParkBoundPark(t, db, "b", 1, "node", "bound", "the node failed")
		seedParkBoundEpic(t, db, "c", phaseAccepted, "", "")
		seedParkBoundEpic(t, db, "d", phaseDone, "the loop ran out", "loop")
		seedParkBoundPark(t, db, "d", 1, "loop", "bound", "the loop ran out")
		seedParkBoundEpic(t, db, "e", phaseAccepted, "the step failed", "release_step")
		seedParkBoundPark(t, db, "e", 1, "release_step", "planner", "the step failed")
		seedParkBoundTrigger(t, db, "e", "answer:1", "an answer", "consumed")

		const parkRows = `SELECT epic, seq, subject, chain, reason, created, stored_base, candidate
			FROM epic_parks ORDER BY epic, seq`
		const epicRows = `SELECT id, phase, parked, created, changed FROM epics ORDER BY id`
		const triggerRows = `SELECT epic, id, state, cause FROM epic_triggers ORDER BY epic, id`
		wantParks := parkBoundRows(t, db, parkRows)
		wantEpics := parkBoundRows(t, db, epicRows)
		wantTriggers := parkBoundRows(t, db, triggerRows)
		parkBoundMigrate(t, provider)

		if got := parkBoundRows(t, db, parkRows); !slices.Equal(got, wantParks) {
			t.Errorf("park rows after Up = %v, want %v", got, wantParks)
		}
		if got := parkBoundRows(t, db, epicRows); !slices.Equal(got, wantEpics) {
			t.Errorf("epic rows after Up = %v, want %v", got, wantEpics)
		}
		got := parkBoundRows(t, db, triggerRows)
		for _, row := range wantTriggers {
			if !slices.Contains(got, row) {
				t.Errorf("trigger row %q lost by Up; triggers after Up = %v", row, got)
			}
		}
		// Up adds the one trigger b's held bound park needs, and no other.
		if !slices.Contains(got, "b park:1 pending the node failed") || len(got) != len(wantTriggers)+1 {
			t.Errorf("trigger rows after Up = %v, want the %d before them and b's park:1", got, len(wantTriggers))
		}
	})

	t.Run("down_maps_back", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s, provider := storeAtVersion(t, parkBoundVersion)
		db := s.db.DB
		seedParkBoundEpic(t, db, "owned", phaseAccepted, "the node failed twice", "retry_bound")
		seedParkBoundPark(t, db, "owned", 1, "retry_bound", "owner", "the node failed twice")
		parkBoundMigrate(t, provider)
		if _, err := provider.Down(ctx); err != nil {
			t.Fatalf("Down of 00129: %v", err)
		}

		if got := textOf(t, db, `SELECT park_class FROM epics WHERE id = ?`, "owned"); got != "retry_bound" {
			t.Errorf("park class of owned after Down = %q, want retry_bound", got)
		}
		if got, want := parkBoundParks(t, db, "owned"), []string{"1 retry_bound owner"}; !slices.Equal(got, want) {
			t.Errorf("parks of owned after Down = %v, want %v", got, want)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO epic_parks
			(epic, seq, class, subject, chain, reason, created, state)
			VALUES ('owned', 2, 'node', '', 2, 'the node failed', 1700000100, 'bound')`); err != nil {
			t.Errorf("insert a park in state bound after Down: %v, want it admitted", err)
		}
	})
}
