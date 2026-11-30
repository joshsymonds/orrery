package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// parkBoundVersion is the version migration 00130_drop_park_bound.sql walks up from: the store as 00127_conversation_rows
// left it, which still holds the bound state and the retry_bound class.
const parkBoundVersion = 127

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

// seedParkBoundQuestion stores question 1 of epic as the open park question of a park, at parkBoundVersion: it offers retry.
func seedParkBoundQuestion(t *testing.T, db *sql.DB, epic, text string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), `INSERT INTO epic_questions
		(epic, seq, turn, text, state, label, choices)
		VALUES (?, 1, 0, ?, 'open', ?, '[{"id":"retry","does":"run the park again"}]')`,
		epic, text, ParkLabel); err != nil {
		t.Fatalf("insert park question of epic %s: %v", epic, err)
	}
}

// parkBoundMigrate takes the store at parkBoundVersion through every migration after it, to the newest version.
func parkBoundMigrate(t *testing.T, provider *goose.Provider) {
	t.Helper()
	if _, err := provider.Up(context.Background()); err != nil {
		t.Fatalf("Up from version %d: %v", parkBoundVersion, err)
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

// parkStateVersion is the version the park-state migration 00170_park_state_hand_over.sql walks up from: the store as
// 00169_planner_action_waits.sql left it, whose epic_parks has no state column.
const parkStateVersion = 169

// seedParkRow stores park seq of epic in class with reason, in the one chain 1, at parkStateVersion, which has no state
// column.
func seedParkRow(t *testing.T, db *sql.DB, epic string, seq int64, class, reason string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), `INSERT INTO epic_parks
		(epic, seq, class, subject, chain, reason, created, stored_base, candidate)
		VALUES (?, ?, ?, '', 1, ?, 1700000100, 'base-'||?, 'cand-'||?)`,
		epic, seq, class, reason, epic, epic); err != nil {
		t.Fatalf("insert park %d of epic %s: %v", seq, epic, err)
	}
}

// parkStateMigrateUp takes the store at parkStateVersion through the park-state migration, to the newest version.
func parkStateMigrateUp(t *testing.T, provider *goose.Provider) {
	t.Helper()
	if _, err := provider.Up(context.Background()); err != nil {
		t.Fatalf("Up from version %d: %v", parkStateVersion, err)
	}
}

// parkStateCounts returns the row counts of epic_parks, epics, epic_triggers and epic_questions as one line.
func parkStateCounts(t *testing.T, db *sql.DB) []string {
	t.Helper()
	return parkBoundRows(t, db, `SELECT (SELECT COUNT(*) FROM epic_parks), (SELECT COUNT(*) FROM epics),
		(SELECT COUNT(*) FROM epic_triggers), (SELECT COUNT(*) FROM epic_questions)`)
}

// TestParkBoundMigrates walks the store from parkBoundVersion to the newest version, through migration 00130, which hands
// each epic parked retry_bound back to the planner, and migration 00170, which adds epic_parks.state back with every row
// planner. It reads each seeded epic after the Up as the planner's to answer, and checks that no row is lost.
func TestParkBoundMigrates(t *testing.T) {
	t.Parallel()

	t.Run("retry_bound_handed_back_to_planner", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s, provider := storeAtVersion(t, parkBoundVersion)
		db := s.db.DB
		seedParkBoundEpic(t, db, "owned", phaseAccepted, "the node failed twice", "retry_bound")
		seedParkBoundPark(t, db, "owned", 1, "node", "owner", "the node failed twice")
		seedParkBoundQuestion(t, db, "owned", "the node failed twice")
		// final is in a final phase, which gets no trigger, as insertTrigger gives.
		seedParkBoundEpic(t, db, "final", phaseDone, "the node failed twice", "retry_bound")
		seedParkBoundPark(t, db, "final", 1, "node", "owner", "the node failed twice")
		seedParkBoundQuestion(t, db, "final", "the node failed twice")
		parkBoundMigrate(t, provider)

		for _, epic := range []string{"owned", "final"} {
			if class := textOf(t, db, `SELECT park_class FROM epics WHERE id = ?`, epic); class != "node" {
				t.Errorf("park class of %s after Up = %q, want the class of its latest park row, node", epic, class)
			}
			if got, want := parkBoundParks(t, db, epic), []string{"1 node planner"}; !slices.Equal(got, want) {
				t.Errorf("parks of %s after Up = %v, want %v", epic, got, want)
			}
			question := textOf(t, db, `SELECT state FROM epic_questions WHERE epic = ? AND seq = 1`, epic)
			if question != QuestionOvertaken {
				t.Errorf("park question of %s after Up = %q, want %q", epic, question, QuestionOvertaken)
			}
		}
		if got, want := parkBoundTriggers(
			t,
			db,
			"owned",
		), []string{
			"park:1 pending the node failed twice",
		}; !slices.Equal(
			got,
			want,
		) {
			t.Errorf("triggers of owned after Up = %v, want %v", got, want)
		}
		if got := parkBoundTriggers(t, db, "final"); len(got) != 0 {
			t.Errorf("triggers of final after Up = %v, want none: a final phase takes no trigger", got)
		}
		if err := checkClaimable(ctx, sqlcgen.New(s.read), "owned"); err != nil {
			t.Errorf("owned after Up is not claimable: %v", err)
		}
	})

	t.Run("bound_parks_read_planner", func(t *testing.T) {
		t.Parallel()
		s, provider := storeAtVersion(t, parkBoundVersion)
		db := s.db.DB
		seedParkBoundEpic(t, db, "held", phaseAccepted, "the node failed", "node")
		seedParkBoundPark(t, db, "held", 1, "node", "bound", "the node failed")
		// older holds a bound park that is not its latest: its latest park is planner, and that one holds the epic.
		seedParkBoundEpic(t, db, "older", phaseAccepted, "the release step", "release_step")
		seedParkBoundPark(t, db, "older", 1, "release_step", "bound", "an earlier step")
		seedParkBoundPark(t, db, "older", 2, "release_step", "planner", "the release step")
		parkBoundMigrate(t, provider)

		wantParks := map[string][]string{
			"held":  {"1 node planner"},
			"older": {"1 release_step planner", "2 release_step planner"},
		}
		for epic, want := range wantParks {
			if got := parkBoundParks(t, db, epic); !slices.Equal(got, want) {
				t.Errorf("parks of %s after Up = %v, want %v", epic, got, want)
			}
		}
	})

	t.Run("no_row_lost", func(t *testing.T) {
		t.Parallel()
		s, provider := storeAtVersion(t, parkBoundVersion)
		db := s.db.DB
		seedParkBoundEpic(t, db, "a", phaseAccepted, "the node failed twice", "retry_bound")
		seedParkBoundPark(t, db, "a", 1, "node", "owner", "the node failed twice")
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
		const epicRows = `SELECT id, phase, parked FROM epics ORDER BY id`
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
		// Up adds the one trigger a's handed-back park needs, and no other.
		if !slices.Contains(got, "a park:1 pending the node failed twice") || len(got) != len(wantTriggers)+1 {
			t.Errorf("trigger rows after Up = %v, want the %d before them and a's park:1", got, len(wantTriggers))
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

	t.Run("down_of_00170_drops_state", func(t *testing.T) {
		t.Parallel()
		s, provider := storeAtVersion(t, parkBoundVersion)
		db := s.db.DB
		seedParkBoundEpic(t, db, "held", phaseAccepted, "the node failed", "node")
		seedParkBoundPark(t, db, "held", 1, "node", "bound", "the node failed")
		parkBoundMigrate(t, provider)
		// The store is at the newest version, 00171 above 00170, so Down of 00171 runs first and Down of 00170 second.
		if _, err := provider.Down(context.Background()); err != nil {
			t.Fatalf("Down of 00171: %v", err)
		}
		if _, err := provider.Down(context.Background()); err != nil {
			t.Fatalf("Down of 00170: %v", err)
		}

		if columns := columnsOf(t, s, "epic_parks"); slices.Contains(columns, "state") {
			t.Errorf("epic_parks columns after Down = %v, want no state", columns)
		}
		if got, want := parkBoundRows(t, db, `SELECT seq, class FROM epic_parks WHERE epic = ?`, "held"),
			[]string{"1 node"}; !slices.Equal(got, want) {
			t.Errorf("parks of held after Down = %v, want %v", got, want)
		}
	})

	t.Run("up_from_the_previous_version_reads_planner", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s, provider := storeAtVersion(t, parkStateVersion)
		db := s.db.DB
		// planned holds a planner park, a node run that failed again, with its pending park trigger.
		seedParkBoundEpic(t, db, "planned", phaseAccepted, "the node failed again", "node")
		seedParkRow(t, db, "planned", 1, "node", "the node failed")
		seedParkRow(t, db, "planned", 2, "node", "the node failed again")
		seedParkBoundTrigger(t, db, "planned", "park:1", "the node failed again", "pending")
		// asked holds a question park, a branch that is gone, with its open park question, after an earlier park.
		seedParkBoundEpic(t, db, "asked", phaseAccepted, "the branch is gone", "branch")
		seedParkRow(t, db, "asked", 1, "node", "the node failed")
		seedParkRow(t, db, "asked", 2, "branch", "the branch is gone")
		seedParkBoundQuestion(t, db, "asked", "the branch is gone")
		before := parkStateCounts(t, db)
		parkStateMigrateUp(t, provider)

		if got := parkStateCounts(t, db); !slices.Equal(got, before) {
			t.Errorf("row counts of epic_parks, epics, epic_triggers and epic_questions after Up = %v, want %v",
				got, before)
		}
		wantStates := []string{"asked 1 planner", "asked 2 planner", "planned 1 planner", "planned 2 planner"}
		if got := parkBoundRows(t, db, `SELECT epic, seq, state FROM epic_parks ORDER BY epic, seq`); !slices.Equal(
			got,
			wantStates,
		) {
			t.Errorf("park states after Up = %v, want %v", got, wantStates)
		}
		wantTriggers := []string{"park:1 pending the node failed again"}
		if got := parkBoundTriggers(t, db, "planned"); !slices.Equal(got, wantTriggers) {
			t.Errorf("triggers of planned after Up = %v, want %v", got, wantTriggers)
		}
		if err := checkClaimable(ctx, sqlcgen.New(s.read), "planned"); err != nil {
			t.Errorf("planned after Up is not claimable: %v", err)
		}
		state := textOf(t, db, `SELECT state FROM epic_questions WHERE epic = ? AND seq = 1`, "asked")
		if state != "open" {
			t.Errorf("park question of asked after Up = %q, want open", state)
		}
		if _, err := s.AnswerQuestion(ctx, "asked", "D-retry", "", 1, ChoiceRetry, Maker{}, closeAt()); err != nil {
			t.Errorf("answer the park question of asked after Up: %v", err)
		}
	})

	t.Run("hand_over_reads_owner", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s, provider := storeAtVersion(t, parkStateVersion)
		db := s.db.DB
		// handed holds a planner park, the second of its chain, with its pending park trigger.
		seedParkBoundEpic(t, db, "handed", phaseAccepted, "the node failed again", "node")
		seedParkRow(t, db, "handed", 1, "node", "the node failed")
		seedParkRow(t, db, "handed", 2, "node", "the node failed again")
		seedParkBoundTrigger(t, db, "handed", "park:1", "the node failed again", "pending")
		// other holds a planner park of its own, which the hand over of handed leaves as it is.
		seedParkBoundEpic(t, db, "other", phaseAccepted, "the step failed", "release_step")
		seedParkRow(t, db, "other", 1, "release_step", "the step failed")
		seedParkBoundTrigger(t, db, "other", "park:1", "the step failed", "pending")
		parkStateMigrateUp(t, provider)

		turn, err := s.ClaimTurn(ctx, "handed", claimedAt())
		if err != nil {
			t.Fatalf("ClaimTurn of handed: %v", err)
		}
		plan := EpicPlan{Actions: []EpicActionInput{handOverAction("the node cannot run")}}
		if err = s.CompleteTurn(ctx, "handed", turn.Seq, plan, completedAt()); err != nil {
			t.Fatalf("CompleteTurn of handed: %v", err)
		}
		for _, action := range pendingActionsOf(t, s, "handed") {
			if _, err := s.CarryOutAction(ctx, action, closeAt()); err != nil {
				t.Fatalf("CarryOutAction of action %d of turn %d: %v", action.Position, action.Turn, err)
			}
		}

		if got, want := textOf(t, db, `SELECT park_class FROM epics WHERE id = ?`, "handed"),
			string(ParkClassHandedOver); got != want {
			t.Errorf("park class of handed after the hand over = %q, want %q", got, want)
		}
		wantStates := []string{"handed 1 planner", "handed 2 owner", "other 1 planner"}
		if got := parkBoundRows(t, db, `SELECT epic, seq, state FROM epic_parks ORDER BY epic, seq`); !slices.Equal(
			got,
			wantStates,
		) {
			t.Errorf("park states after the hand over = %v, want %v", got, wantStates)
		}
		wantQuestions := []string{"1 park open"}
		if got := parkBoundRows(t, db, `SELECT seq, label, state FROM epic_questions WHERE epic = ? ORDER BY seq`,
			"handed"); !slices.Equal(got, wantQuestions) {
			t.Errorf("questions of handed after the hand over = %v, want %v", got, wantQuestions)
		}
	})

	t.Run("down_drops_state", func(t *testing.T) {
		t.Parallel()
		s, provider := storeAtVersion(t, parkStateVersion)
		db := s.db.DB
		seedParkBoundEpic(t, db, "kept", phaseAccepted, "the node failed", "node")
		seedParkRow(t, db, "kept", 1, "node", "the node failed")
		seedParkBoundEpic(t, db, "asked", phaseAccepted, "the branch is gone", "branch")
		seedParkRow(t, db, "asked", 1, "branch", "the branch is gone")
		seedParkBoundQuestion(t, db, "asked", "the branch is gone")
		const parkRows = `SELECT epic, seq, class, subject, chain, reason, created, stored_base, candidate
			FROM epic_parks ORDER BY epic, seq`
		const epicRows = `SELECT id, phase, parked, park_class FROM epics ORDER BY id`
		wantParks := parkBoundRows(t, db, parkRows)
		wantEpics := parkBoundRows(t, db, epicRows)
		parkStateMigrateUp(t, provider)
		if _, err := provider.DownTo(context.Background(), parkStateVersion); err != nil {
			t.Fatalf("DownTo %d: %v", parkStateVersion, err)
		}

		if columns := columnsOf(t, s, "epic_parks"); slices.Contains(columns, "state") {
			t.Errorf("epic_parks columns after Down = %v, want no state", columns)
		}
		if got := parkBoundRows(t, db, parkRows); !slices.Equal(got, wantParks) {
			t.Errorf("park rows after Down = %v, want %v", got, wantParks)
		}
		if got := parkBoundRows(t, db, epicRows); !slices.Equal(got, wantEpics) {
			t.Errorf("epic rows after Down = %v, want %v", got, wantEpics)
		}
	})
}
