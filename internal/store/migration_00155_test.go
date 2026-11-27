package store

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
)

// This file checks migration 00155_drop_met_at_base_park.sql, which removes the Met at base park. A store at version 124
// holds an epic its owner ended in met_at_base, an epic parked on an open Met at base question whose red run is parked,
// and a Requirement dropped as met. Open migrates it to the newest version: the ended epic is closed as shipped by its
// owner, the open question offers retry alone and its retry reruns the parked red run, and the table and the column
// are gone.

// The epics TestMetAtBaseParkMigration seeds at version 124.
const (
	metEndedEpic = "orrery-0123456/met-ended"
	metOpenEpic  = "orrery-0123456/met-open"
)

// metAtBaseSeedChoices is the choices JSON a Met at base park question was stored with.
const metAtBaseSeedChoices = `[{"id":"retry","does":"run the red check of R1 again with a fresh judge"},` +
	`{"id":"drop","does":"drop R1 as already met, recorded as your decision, and go on without their red"},` +
	`{"id":"end","does":"end the epic"}]`

// storedEpicRow returns the epic claimEpic as the store reads it back.
func storedEpicRow(t *testing.T, s *Store) EpicRow {
	t.Helper()
	row, err := s.Epic(context.Background(), claimEpic)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	return row
}

// metSeedStatement is one statement seedMetAtBaseStore runs on the store at version 124, with its arguments.
type metSeedStatement struct {
	query string
	args  []any
}

// seedMetAtBaseStore writes a store at version 124 to path holding the two Met at base epics: metEndedEpic in phase
// met_at_base, parked, its park question answered end and a final park question opened after it still open; and
// metOpenEpic accepted and parked on its open park question. Each has its red run parked at attempt 1 and its R1
// dropped by decision 2.
func seedMetAtBaseStore(t *testing.T, path string) {
	t.Helper()
	ctx := context.Background()
	fixture := openStoreAtVersion(t, path, 124)
	defer fixture.Close()
	epics := []struct{ id, phase, question, choice string }{
		{metEndedEpic, "met_at_base", "answered", "end"},
		{metOpenEpic, "accepted", "open", ""},
	}
	statements := make([]metSeedStatement, 0, 5*len(epics)+1)
	for _, epic := range epics {
		statements = append(statements,
			metSeedStatement{
				`INSERT INTO epics (id, repository, title, approved, intent, care, approach, release_then, checks,
				phase, created, changed, phase_at, parked, park_class, paused, pause_source)
				VALUES (?, '/work/repo', 'Epic', 'approved line', 'intent', 'serious', 'approach', 'then', 'checks', ?,
				1700000000, 1700000000, 1700000100, 'workflow node red: R1 met at the epic''s base', 'met_at_base', 1,
				'owner')`,
				[]any{epic.id, epic.phase},
			},
			metSeedStatement{
				`INSERT INTO epic_questions (epic, seq, turn, text, state, label, choices, recommended, why,
				confidence, choice) VALUES (?, 1, 0, 'workflow node red: R1 met at the epic''s base', ?, 'park', ?,
				'retry', 'the judge read the conclusion as already holding at the base', 'medium', ?)`,
				[]any{epic.id, epic.question, metAtBaseSeedChoices, epic.choice},
			},
			metSeedStatement{
				`INSERT INTO epic_met_at_base (epic, question, path, attempt, requirements)
				VALUES (?, 1, 'red', 1, '["R1"]')`,
				[]any{epic.id},
			},
			metSeedStatement{
				`INSERT INTO epic_node_runs (epic, path, id, node, kind, state, outcome, attempt, output, started,
				ended) VALUES (?, 'red', 'id-red', 'red', 'evidence', 'parked', 'failed', 1, 'R1 red: failed',
				1700000000, 1700000100)`,
				[]any{epic.id},
			},
			metSeedStatement{
				`INSERT INTO epic_requirements (epic, position, id, text, evidence, kind, dropped_by)
				VALUES (?, 0, 'R1', 'R1 holds', 'evidence', 'behavior', 2)`,
				[]any{epic.id},
			},
		)
	}
	statements = append(statements, metSeedStatement{
		`INSERT INTO epic_questions (epic, seq, turn, text, state, label, choices)
		VALUES (?, 2, 0, 'credit ran out', 'open', 'park', '[]')`,
		[]any{metEndedEpic},
	})
	for _, statement := range statements {
		if _, err := fixture.ExecContext(ctx, statement.query, statement.args...); err != nil {
			t.Fatalf("seed at version 124: %v\n%s", err, statement.query)
		}
	}
}

func TestMetAtBaseParkMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	seedMetAtBaseStore(t, path)

	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open at version 124: %v", err)
	}
	defer s.Close()

	if tableNames(t, s)["epic_met_at_base"] {
		t.Errorf("epic_met_at_base after Open = present, want dropped")
	}
	if columns := columnsOf(t, s, "epic_requirements"); slices.Contains(columns, "dropped_by") {
		t.Errorf("epic_requirements columns after Open = %v, want no dropped_by", columns)
	}

	ended, err := s.Epic(ctx, metEndedEpic)
	if err != nil {
		t.Fatalf("Epic %s: %v", metEndedEpic, err)
	}
	if ended.Phase != PhaseClosedShipped || ended.ClosedBy != CloserOwner || ended.Parked != "" ||
		ended.ParkClass != "" || ended.Paused || ended.PauseSource != "" {
		t.Errorf("ended epic after Open = phase %q closed by %q park %q %q paused %v %q, want closed_shipped by "+
			"owner, no park, no pause", ended.Phase, ended.ClosedBy, ended.Parked, ended.ParkClass, ended.Paused,
			ended.PauseSource)
	}
	questions := ended.Questions
	if len(questions) != 2 || questions[0].State != QuestionAnswered || questions[0].Choice != "end" ||
		questions[1].State != QuestionOvertaken {
		t.Errorf("ended epic's questions after Open = %+v, want its park question answered end, as it was, and its "+
			"final park question overtaken", questions)
	}

	open, err := s.Epic(ctx, metOpenEpic)
	if err != nil {
		t.Fatalf("Epic %s: %v", metOpenEpic, err)
	}
	if open.Phase != "accepted" || open.Parked == "" || open.ParkClass != "" {
		t.Errorf("open epic after Open = phase %q park %q class %q, want accepted, still parked, the empty class",
			open.Phase, open.Parked, open.ParkClass)
	}
	if !open.ParkClass.OpensQuestion() {
		t.Errorf("the open epic's park class %q opens no question, want a question park", open.ParkClass)
	}
	wantQuestion := parkQuestionOf(1, "workflow node red: R1 met at the epic's base")
	if !reflect.DeepEqual(open.Questions, []EpicQuestion{wantQuestion}) {
		t.Errorf("open epic's questions after Open = %+v, want %+v", open.Questions, []EpicQuestion{wantQuestion})
	}

	if err := s.RetryEpic(ctx, metOpenEpic, Maker{By: MakerOwner}, time.Unix(1700000200, 0)); err != nil {
		t.Fatalf("RetryEpic of the open epic: %v", err)
	}
	runs, err := s.NodeRuns(ctx, metOpenEpic)
	if err != nil {
		t.Fatalf("NodeRuns: %v", err)
	}
	if len(runs) != 1 || runs[0].State != NodeRunning || runs[0].Attempt != 2 {
		t.Errorf("red run after the retry = %+v, want it running at attempt 2", runs)
	}

	// The owner's drop of R1 is forgotten with the column: each epic still reads R1 back, whole, as a Requirement
	// with no drop, so on the epic still running it counts again.
	wantR1 := []EpicRequirement{{ID: "R1", Text: "R1 holds", Evidence: "evidence", Kind: "behavior"}}
	for _, epic := range []EpicRow{ended, open} {
		if !reflect.DeepEqual(epic.Requirements, wantR1) {
			t.Errorf("requirements of %s after Open = %+v, want %+v", epic.ID, epic.Requirements, wantR1)
		}
	}
}

// metAtBaseParkDownAndUp is the walk's check of 00155_drop_met_at_base_park.sql: a Requirement stored at 155 keeps its
// row through the Down, which adds epic_requirements.dropped_by back at 0 and epic_met_at_base back empty, and through
// the Up, which drops both again.
func metAtBaseParkDownAndUp() migrationCheck {
	return migrationCheck{
		seed: func(t *testing.T, s *Store) {
			t.Helper()
			if _, err := s.db.DB.Exec(`INSERT INTO epic_requirements (epic, position, id, text, evidence, kind)
				VALUES ('repo/epic', 0, 'R1', 'R1 holds', 'evidence', 'behavior')`); err != nil {
				t.Fatalf("insert requirement row: %v", err)
			}
		},
		down: func(t *testing.T, s *Store) {
			t.Helper()
			if !tableNames(t, s)["epic_met_at_base"] {
				t.Errorf("epic_met_at_base after Down: absent, want it back")
			}
			var dropped int64
			if err := s.db.DB.QueryRow(`SELECT dropped_by FROM epic_requirements WHERE id = 'R1'`).
				Scan(&dropped); err != nil || dropped != 0 {
				t.Errorf("R1's dropped_by after Down = %d (err %v), want 0", dropped, err)
			}
		},
		up: func(t *testing.T, s *Store) {
			t.Helper()
			if tableNames(t, s)["epic_met_at_base"] {
				t.Errorf("epic_met_at_base after Down and Up: present, want dropped")
			}
			if columns := columnsOf(t, s, "epic_requirements"); slices.Contains(columns, "dropped_by") {
				t.Errorf("epic_requirements columns after Down and Up = %v, want no dropped_by", columns)
			}
			var text string
			if err := s.db.DB.QueryRow(`SELECT text FROM epic_requirements WHERE id = 'R1'`).Scan(&text); err != nil ||
				text != "R1 holds" {
				t.Errorf("R1 after Down and Up = %q (err %v), want its row kept", text, err)
			}
		},
	}
}
