package store

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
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
	checkMetAtBaseArchives(t, s)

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
	// The question was stored before offers_other, so it offers other as every question stored before that column did
	// (00167_epic_waits.sql): parkQuestionOf is the question a park with no plan run opens, which offers none.
	wantQuestion := parkQuestionOf(1, "workflow node red: R1 met at the epic's base")
	wantQuestion.OffersOther = true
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

// metAtBaseArchiveQueries returns the queries that read the archives of 00155_drop_met_at_base_park.sql, each without
// its archive time.
func metAtBaseArchiveQueries() []string {
	return []string{
		`SELECT epic, question, path, attempt, requirements, run_added FROM archived_met_at_base ORDER BY epic, question`,
		`SELECT epic, position, requirement, dropped_by FROM archived_met_at_base_drops ORDER BY epic, position`,
		`SELECT id, phase, closed_by, parked, park_class, paused, pause_source FROM archived_met_at_base_epics ORDER BY id`,
		`SELECT epic, seq, state, choices, recommended, why, confidence FROM archived_met_at_base_questions
		ORDER BY epic, seq`,
	}
}

// metAtBaseArchived is what the archives hold once the store seedMetAtBaseStore writes is migrated: both Met at base
// rows, the open epic's marked for the park question run the migration adds; both drops of R1; both epics as they
// stood; and the two open questions the migration rewrites or overtakes as they stood.
func metAtBaseArchived() [][][]any {
	const parked = "workflow node red: R1 met at the epic's base"
	return [][][]any{
		{
			{metEndedEpic, int64(1), "red", int64(1), `["R1"]`, int64(0)},
			{metOpenEpic, int64(1), "red", int64(1), `["R1"]`, int64(1)},
		},
		{{metEndedEpic, int64(0), "R1", int64(2)}, {metOpenEpic, int64(0), "R1", int64(2)}},
		{
			{metEndedEpic, "met_at_base", "", parked, "met_at_base", int64(1), "owner"},
			{metOpenEpic, "accepted", "", parked, "met_at_base", int64(1), "owner"},
		},
		{
			{metEndedEpic, int64(2), "open", "[]", "", "", ""},
			{metOpenEpic, int64(1), "open", metAtBaseSeedChoices, "retry",
				"the judge read the conclusion as already holding at the base", "medium"},
		},
	}
}

// checkMetAtBaseArchives checks that the archives of s hold exactly what 00155_drop_met_at_base_park.sql removed or
// rewrote in the store seedMetAtBaseStore writes.
func checkMetAtBaseArchives(t *testing.T, s *Store) {
	t.Helper()
	if got, want := snapshot(
		t,
		s.db.DB,
		metAtBaseArchiveQueries(),
	), metAtBaseArchived(); !reflect.DeepEqual(
		got,
		want,
	) {
		t.Errorf("Met at base archives = %v, want %v", got, want)
	}
}

// metAtBaseParkDownAndUp is the walk's check of 00155_drop_met_at_base_park.sql. The store at 155 holds the two epics
// TestMetAtBaseParkMigration migrates, as the Up leaves them, and the archives it wrote. The Down puts back the Met at
// base rows, the drops, the epics' phase, closer, park and pause and the questions' state and choices, and takes out the
// park question run the Up added; the Up after it leaves every row as it was.
func metAtBaseParkDownAndUp() migrationCheck {
	const parked = "workflow node red: R1 met at the epic''s base"
	epic := func(id, phase, closedBy, park string, paused int, pauseSource string) string {
		return `INSERT INTO epics (id, repository, title, approved, intent, care, approach, release_then, checks, phase,
			created, changed, phase_at, parked, park_class, paused, pause_source, closed_by)
			VALUES ('` + id + `', '/work/repo', 'Epic', 'approved line', 'intent', 'serious', 'approach', 'then',
			'checks', '` + phase + `', 1700000000, 1700000000, 1700000100, '` + park + `', '', ` +
			strconv.Itoa(paused) + `, '` + pauseSource + `', '` + closedBy + `')`
	}
	seed := []string{
		epic(metEndedEpic, "closed_shipped", "owner", "", 0, ""),
		epic(metOpenEpic, "accepted", "", parked, 1, "owner"),
		`INSERT INTO epic_questions (epic, seq, turn, text, state, label, choices, recommended, why, confidence, choice)
			VALUES
			('` + metEndedEpic + `', 1, 0, '` + parked + `', 'answered', 'park', '` + metAtBaseSeedChoices + `',
			'retry', 'the judge read the conclusion as already holding at the base', 'medium', 'end'),
			('` + metEndedEpic + `', 2, 0, 'credit ran out', 'overtaken', 'park', '[]', '', '', '', ''),
			('` + metOpenEpic + `', 1, 0, '` + parked + `', 'open', 'park',
			'[{"id":"retry","does":"end the park and start a turn on the waiting triggers, as orrery epic retry does"}]',
			'retry', 'no model judges a park; retry runs the epic again on its waiting triggers', 'low', '')`,
		`INSERT INTO epic_park_question_runs (epic, question, path) VALUES ('` + metOpenEpic + `', 1, 'red')`,
		`INSERT INTO epic_requirements (epic, position, id, text, evidence, kind) VALUES
			('` + metEndedEpic + `', 0, 'R1', 'R1 holds', 'evidence', 'behavior'),
			('` + metOpenEpic + `', 0, 'R1', 'R1 holds', 'evidence', 'behavior')`,
		`INSERT INTO archived_met_at_base (epic, question, path, attempt, requirements, run_added, archived) VALUES
			('` + metEndedEpic + `', 1, 'red', 1, '["R1"]', 0, 1700000500),
			('` + metOpenEpic + `', 1, 'red', 1, '["R1"]', 1, 1700000500)`,
		`INSERT INTO archived_met_at_base_drops (epic, position, requirement, dropped_by, archived) VALUES
			('` + metEndedEpic + `', 0, 'R1', 2, 1700000500), ('` + metOpenEpic + `', 0, 'R1', 2, 1700000500)`,
		`INSERT INTO archived_met_at_base_epics (id, phase, closed_by, parked, park_class, paused, pause_source,
			archived) VALUES
			('` + metEndedEpic + `', 'met_at_base', '', '` + parked + `', 'met_at_base', 1, 'owner', 1700000500),
			('` + metOpenEpic + `', 'accepted', '', '` + parked + `', 'met_at_base', 1, 'owner', 1700000500)`,
		`INSERT INTO archived_met_at_base_questions (epic, seq, state, choices, recommended, why, confidence,
			archived) VALUES
			('` + metEndedEpic + `', 2, 'open', '[]', '', '', '', 1700000500),
			('` + metOpenEpic + `', 1, 'open', '` + metAtBaseSeedChoices + `', 'retry',
			'the judge read the conclusion as already holding at the base', 'medium', 1700000500)`,
	}
	state := append([]string{
		`SELECT id, phase, closed_by, parked, park_class, paused, pause_source FROM epics ORDER BY id`,
		`SELECT epic, seq, state, choices, recommended, why, confidence, choice FROM epic_questions ORDER BY epic, seq`,
		`SELECT epic, question, path FROM epic_park_question_runs ORDER BY epic, question`,
		`SELECT epic, position, id, text FROM epic_requirements ORDER BY epic, position`,
	}, metAtBaseArchiveQueries()...)
	return losslessCheck(seed, state, func(t *testing.T, s *Store) {
		t.Helper()
		for _, table := range []string{
			"archived_met_at_base", "archived_met_at_base_drops", "archived_met_at_base_epics",
			"archived_met_at_base_questions",
		} {
			if tableNames(t, s)[table] {
				t.Errorf("%s after Down: present, want dropped", table)
			}
		}
		archived := metAtBaseArchived()
		checks := []struct {
			query string
			want  [][]any
		}{
			{`SELECT epic, question, path, attempt, requirements FROM epic_met_at_base ORDER BY epic`, [][]any{
				archived[0][0][:5], archived[0][1][:5],
			}},
			{`SELECT epic, position, id, dropped_by FROM epic_requirements ORDER BY epic`, archived[1]},
			{`SELECT id, phase, closed_by, parked, park_class, paused, pause_source FROM epics ORDER BY id`,
				archived[2]},
			{`SELECT epic, seq, state, choices, recommended, why, confidence FROM epic_questions
				WHERE (epic = '` + metEndedEpic + `' AND seq = 2) OR epic = '` + metOpenEpic + `' ORDER BY epic, seq`,
				archived[3]},
			{`SELECT epic, question FROM epic_park_question_runs`, nil},
		}
		for _, check := range checks {
			if got := queryRows(t, s.db.DB, check.query); !reflect.DeepEqual(got, check.want) {
				t.Errorf("after Down, %s = %v, want %v", check.query, got, check.want)
			}
		}
	}, "")
}
