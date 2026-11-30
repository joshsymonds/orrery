package store

import (
	"context"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
)

// This file checks migration 00159_question_threads.sql, which adds choices, reason, concerns and place to
// design_questions and place to design_log. A store at version 158 holds a design with an open question and two answered
// ones, one answered through the owner's serve and one in the conversation, and three design_log lines, all written with
// the columns the versions before 00159 gave them. Migrating it up, as Open does, leaves every question and line reading
// back as it was, with the new fields empty. An older client's ask with bare options and its answer with no place still
// store and read back.

// questionThreadsDesign is the design the seeded store holds its questions and log lines on.
const questionThreadsDesign = "design-one"

// seedQuestionThreadsStore writes the rows a store at version 158 holds for the migration to leave alone: a design, three
// questions on it, and three log lines, with the columns of the versions before 00159.
func seedQuestionThreadsStore(t *testing.T, s *Store) {
	t.Helper()
	seeds := []string{
		`INSERT INTO designs (id, title, conversation, created)
			VALUES ('design-one', 'Design one', 'claude-writer', 1700000400)`,
		`INSERT INTO design_questions (design, seq, contract, text, options, recommendation, asker, asked, answer,
			accepted, maker, quote, maker_reason, delegation, answerer, answered)
			VALUES ('design-one', 1, 'contract-one', 'Which store?', '["sqlite","files"]', 'sqlite', 'claude-writer',
			1700000500, '', 0, '', '', '', '', '', 0)`,
		`INSERT INTO design_questions (design, seq, contract, text, options, recommendation, asker, asked, answer,
			accepted, maker, quote, maker_reason, delegation, answerer, answered)
			VALUES ('design-one', 2, '', 'Keep the log?', '["keep","drop"]', 'keep', 'claude-writer', 1700000600,
			'keep', 1, 'owner_serve', 'keep it', 'the log is the audit', '', 'claude-writer', 1700000700)`,
		`INSERT INTO design_questions (design, seq, contract, text, options, recommendation, asker, asked, answer,
			accepted, maker, quote, maker_reason, delegation, answerer, answered)
			VALUES ('design-one', 3, 'contract-one', 'Which name?', '["orrery","loom"]', 'orrery', 'claude-writer',
			1700000650, 'loom', 0, 'owner_conversation', 'loom, not orrery', 'it is shorter', 'delegation-one',
			'claude-writer', 1700000800)`,
		`INSERT INTO design_log (design, seq, at, maker, session, what, ids, words)
			VALUES ('design-one', 1, 1700000450, 'owner', 'claude-writer', 'created', '["design-one"]',
			'Design the store')`,
		`INSERT INTO design_log (design, seq, at, maker, session, what, ids, words)
			VALUES ('design-one', 2, 1700000550, 'conversation', 'claude-writer', 'asked', '["design-one"]',
			'Asked which store')`,
		`INSERT INTO design_log (design, seq, at, maker, session, what, ids, words)
			VALUES ('design-one', 3, 1700000750, 'orreryd', 'claude-writer', 'answered', '["design-one"]',
			'Recorded the answer')`,
	}
	for _, seed := range seeds {
		if _, err := s.fixtureExec(context.Background(), seed); err != nil {
			t.Fatalf("seed a row: %v", err)
		}
	}
}

// seededQuestionThreadsQuestions returns the three questions seedQuestionThreadsStore writes, as DesignQuestions reads
// them once the migration has run. Their new fields are empty.
func seededQuestionThreadsQuestions() []DesignQuestion {
	return []DesignQuestion{
		{
			Design: questionThreadsDesign, Seq: 1, Contract: "contract-one", Text: "Which store?",
			Options: []string{"sqlite", "files"}, Recommendation: "sqlite", Asker: "claude-writer",
			Asked: time.Unix(1700000500, 0),
		},
		{
			Design: questionThreadsDesign, Seq: 2, Text: "Keep the log?", Options: []string{"keep", "drop"},
			Recommendation: "keep", Asker: "claude-writer", Asked: time.Unix(1700000600, 0), Answer: "keep",
			Accepted: true,
			Maker:    StageMaker{Kind: StageMakerOwnerServe, Quote: "keep it", Reason: "the log is the audit"},
			Answerer: "claude-writer", Answered: time.Unix(1700000700, 0),
		},
		{
			Design: questionThreadsDesign, Seq: 3, Contract: "contract-one", Text: "Which name?",
			Options: []string{"orrery", "loom"}, Recommendation: "orrery", Asker: "claude-writer",
			Asked: time.Unix(1700000650, 0), Answer: "loom",
			Maker: StageMaker{Kind: StageMakerOwnerConversation, Quote: "loom, not orrery", Reason: "it is shorter",
				Delegation: "delegation-one"},
			Answerer: "claude-writer", Answered: time.Unix(1700000800, 0),
		},
	}
}

// seededQuestionThreadsLines returns the three log lines seedQuestionThreadsStore writes, as DesignLog reads them once the
// migration has run. Their places are empty.
func seededQuestionThreadsLines() []DesignLogLine {
	return []DesignLogLine{
		{Design: questionThreadsDesign, Seq: 1, At: 1700000450, Maker: LogMakerOwner, Session: "claude-writer",
			What: "created", IDs: []string{questionThreadsDesign}, Words: "Design the store"},
		{Design: questionThreadsDesign, Seq: 2, At: 1700000550, Maker: LogMakerConversation, Session: "claude-writer",
			What: "asked", IDs: []string{questionThreadsDesign}, Words: "Asked which store"},
		{Design: questionThreadsDesign, Seq: 3, At: 1700000750, Maker: LogMakerOrreryd, Session: "claude-writer",
			What: "answered", IDs: []string{questionThreadsDesign}, Words: "Recorded the answer"},
	}
}

// questionThreadsUp returns a store at version 158 holding the seeded rows, and the goose provider of its migrations.
// The store is migrated up as Open migrates a store: every pending migration is applied with the provider's Up.
func questionThreadsUp(t *testing.T) (*Store, *goose.Provider) {
	t.Helper()
	s, provider := storeAtVersion(t, 158)
	seedQuestionThreadsStore(t, s)
	if _, err := provider.Up(context.Background()); err != nil {
		t.Fatalf("Up from version 158: %v", err)
	}
	return s, provider
}

// assertQuestionThreadsRead checks that DesignQuestions and DesignLog read the seeded questions and lines, with the extra
// questions given after them, in order.
func assertQuestionThreadsRead(t *testing.T, s *Store, when string, extra []DesignQuestion) {
	t.Helper()
	ctx := context.Background()
	questions, err := s.DesignQuestions(ctx, questionThreadsDesign)
	if err != nil {
		t.Fatalf("DesignQuestions %s: %v", when, err)
	}
	want := append(seededQuestionThreadsQuestions(), extra...)
	if !reflect.DeepEqual(questions, want) {
		t.Fatalf("DesignQuestions %s = %+v, want %+v", when, questions, want)
	}
	lines, err := s.DesignLog(ctx, questionThreadsDesign)
	if err != nil {
		t.Fatalf("DesignLog %s: %v", when, err)
	}
	if want := seededQuestionThreadsLines(); !reflect.DeepEqual(lines, want) {
		t.Fatalf("DesignLog %s = %+v, want %+v", when, lines, want)
	}
}

// TestQuestionThreadsMigrateKeepsRows checks that 00159_question_threads.sql leaves the questions and log lines a store
// at version 158 holds as they were. After Up, each question and line reads back with its text, options, recommendation,
// answer, maker, quote, answerer and times, and its new fields read empty.
func TestQuestionThreadsMigrateKeepsRows(t *testing.T) {
	t.Parallel()
	s, _ := questionThreadsUp(t)
	assertQuestionThreadsRead(t, s, "after Up", nil)
}

// TestQuestionThreadsMigrateOlderClientWrites checks that a store migrated from version 158 takes an older client's
// writes: an ask with bare options and no reason, concerns or choices, and an answer with no place. Both store and read
// back, with their new fields empty, beside the questions the migration left alone.
func TestQuestionThreadsMigrateOlderClientWrites(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := questionThreadsUp(t)

	pending := DesignQuestion{
		Design: questionThreadsDesign, Text: "Name the tool?", Options: []string{"orreryd", "orrery"},
		Recommendation: "orrery", Asker: "claude-writer", Asked: time.Unix(1700000900, 0),
	}
	asked, err := s.AskDesignQuestion(ctx, pending)
	if err != nil {
		t.Fatalf("ask with bare options: %v", err)
	}
	if asked.Seq != 4 {
		t.Fatalf("ask numbered %d, want 4", asked.Seq)
	}
	pending.Seq = asked.Seq
	assertQuestionThreadsRead(t, s, "after the ask", []DesignQuestion{pending})

	answered := pending
	answered.Answer = "orrery"
	answered.Accepted = true
	answered.Maker = StageMaker{Kind: StageMakerOwnerServe, Quote: "orrery"}
	answered.Answerer = "claude-writer"
	answered.Answered = time.Unix(1700001000, 0)
	stored, err := s.AnswerDesignQuestion(ctx, answered)
	if err != nil {
		t.Fatalf("answer with no place: %v", err)
	}
	if !reflect.DeepEqual(stored, answered) {
		t.Fatalf("answer with no place stored %+v, want %+v", stored, answered)
	}
	assertQuestionThreadsRead(t, s, "after the answer", []DesignQuestion{answered})
}

// TestQuestionThreadsMigrateStepsDownAndUp checks that the Down and the second Up of 00159_question_threads.sql leave the
// rows a store holds as they were. After the Down, the new columns are gone and every row reads with the columns of
// version 158 as it did before the Down, the rows an older client wrote included. After the second Up, the questions and
// lines read back as they did before the Down.
func TestQuestionThreadsMigrateStepsDownAndUp(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, provider := questionThreadsUp(t)

	pending := DesignQuestion{
		Design: questionThreadsDesign, Text: "Name the tool?", Options: []string{"orreryd", "orrery"},
		Recommendation: "orrery", Asker: "claude-writer", Asked: time.Unix(1700000900, 0),
	}
	asked, err := s.AskDesignQuestion(ctx, pending)
	if err != nil {
		t.Fatalf("ask with bare options: %v", err)
	}
	pending.Seq = asked.Seq
	answered := pending
	answered.Answer = "orrery"
	answered.Accepted = true
	answered.Maker = StageMaker{Kind: StageMakerOwnerServe, Quote: "orrery"}
	answered.Answerer = "claude-writer"
	answered.Answered = time.Unix(1700001000, 0)
	if _, err := s.AnswerDesignQuestion(ctx, answered); err != nil {
		t.Fatalf("answer with no place: %v", err)
	}
	assertQuestionThreadsRead(t, s, "after the older client's writes", []DesignQuestion{answered})

	tables := []string{"design_questions", "design_log"}
	before := map[string][][]any{}
	for _, table := range tables {
		before[table] = rowsOf(t, s.db.DB, table)
	}

	// Later migrations, such as 00160_design_idea.sql, are stepped down first, so the store is at version 158.
	if _, err := provider.DownTo(ctx, 158); err != nil {
		t.Fatalf("Down of 00159: %v", err)
	}
	questionColumns := columnsOf(t, s, "design_questions")
	for _, column := range []string{"choices", "reason", "concerns", "place"} {
		if slices.Contains(questionColumns, column) {
			t.Fatalf("design_questions columns after Down = %v, want %s gone", questionColumns, column)
		}
	}
	if slices.Contains(columnsOf(t, s, "design_log"), "place") {
		t.Fatalf("design_log columns after Down still hold place")
	}
	for _, table := range tables {
		got := rowsOf(t, s.db.DB, table)
		if want := leadingColumns(before[table], got); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s after Down = %v, want %v", table, got, want)
		}
	}

	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("Up of 00159 again: %v", err)
	}
	assertQuestionThreadsRead(t, s, "after the second Up", []DesignQuestion{answered})
}
