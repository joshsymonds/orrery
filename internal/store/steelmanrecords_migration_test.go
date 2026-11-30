package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
)

// This file checks migration 00163_steelman_records.sql, which adds finding to design_questions and revised to
// design_dispositions. A store at version 160 holds an invented design with a discovery step and a closure step, each
// ended with a steelman return that has only the fields the steelman return had before this migration, their design_steps
// rows, two questions, and two dispositions of one item. Migrating it up, as Open does, leaves every step result, question
// and disposition reading back as it was, with Finding and Revised empty. A question asked with a finding and a disposition
// with a revision note store and read back, and the migration steps down and up again.

// The invented records seedSteelmanRecords writes at version 160.
const (
	steelmanDesign     = "orrery-5c6d7e8/design-steelman"
	steelmanWriter     = "claude-steelman-writer"
	steelmanHost       = "host-steelman"
	steelmanRepository = "/work/steelman-repo"
	steelmanRevision   = "rev-steelman-1"
	steelmanDiscovery  = "step-steelman-discovery"
	steelmanClosure    = "step-steelman-closure"
	steelmanItem       = "item-steelman"
)

// The times of the invented records, in unix seconds. Each design_steps row is created when its step starts.
const (
	steelmanCreated       = 1700000400
	steelmanDiscoveryAt   = 1700000500
	steelmanDiscoveryEnd  = 1700000600
	steelmanFirstAsked    = 1700000550
	steelmanFirstAnswered = 1700000560
	steelmanSecondAsked   = 1700000750
	steelmanOpenedAt      = 1700000650
	steelmanClosureAt     = 1700000700
	steelmanClosureEnd    = 1700000800
	steelmanAdoptedAt     = 1700000850
	steelmanAddedAt       = 1700000900
)

// steelmanDiscoveryReturn and steelmanClosureReturn are the kept returns of the seeded steps. Each has the fields the
// steelman return had before this migration and no others.
const (
	steelmanDiscoveryReturn = `{"status":"done","pass":"discovery","verdict":"REVISE",` +
		`"strongest_case":"the packet holds","strongest_alternative":"a file per return",` +
		`"findings":[{"id":"F1","contract":"contract-steelman","impact":"a return is lost",` +
		`"evidence":"the row is absent","change":"keep the row"}],` +
		`"ledger":[{"id":"L1","word":"not_satisfied","note":"the return is not kept"}],` +
		`"concerns":[{"id":"C1","contract":"contract-steelman","text":"the read is thin"}],` +
		`"evidence_and_coverage":"read the contract"}`
	steelmanClosureReturn = `{"status":"done","pass":"closure","verdict":"READY",` +
		`"strongest_case":"the change holds","strongest_alternative":"no change",` +
		`"findings":[],"ledger":[{"id":"L1","word":"satisfied","note":"the return is kept"}],` +
		`"concerns":[],"evidence_and_coverage":"read the contract again"}`
)

// steelmanExecer is what seedSteelmanRecords writes its rows through: the database of a fixture at version 160, or the
// fixture writes of a store at version 160.
type steelmanExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// seedSteelmanRecords writes the invented design, its two steps with their steps rows and kept returns, their design_steps
// rows, two questions and two dispositions of one item, with the columns of the versions before 00163.
func seedSteelmanRecords(t *testing.T, db steelmanExecer) {
	t.Helper()
	ctx := context.Background()
	statements := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO sessions (id, server, pane) VALUES (?, '', '%5')`, []any{steelmanWriter}},
		{
			`INSERT INTO designs (id, title, conversation, created, host) VALUES (?, 'Steelman design', ?, ?, ?)`,
			[]any{steelmanDesign, steelmanWriter, steelmanCreated, steelmanHost},
		},
		{
			`INSERT INTO steps (id, agent, prompt, output_schema, workspace, revision, worktree, done_value, read_only, owned,
			gate, gate_limit, started, checks, result, status, end_value, reason, ended)
			VALUES (?, ?, 'Check the packet', '{}', ?, ?, '', 'done', 1, '[]', '[]', 0, ?, '[]', ?, 'done', 'done',
			'returned', ?)`,
			[]any{steelmanDiscovery, StepDiscovery, steelmanRepository, steelmanRevision, steelmanDiscoveryAt,
				steelmanDiscoveryReturn, steelmanDiscoveryEnd},
		},
		{
			`INSERT INTO steps (id, agent, prompt, output_schema, workspace, revision, worktree, done_value, read_only, owned,
			gate, gate_limit, started, checks, result, status, end_value, reason, ended)
			VALUES (?, ?, 'Check the packet', '{}', ?, ?, '', 'done', 1, '[]', '[]', 0, ?, '[]', ?, 'done', 'done',
			'returned', ?)`,
			[]any{steelmanClosure, StepClosure, steelmanRepository, steelmanRevision, steelmanClosureAt,
				steelmanClosureReturn, steelmanClosureEnd},
		},
		{
			`INSERT INTO design_steps (step, design, kind, subject, repository, revision, delta, created)
			VALUES (?, ?, ?, 'Discovery pass', ?, ?, 'the discovery delta', ?)`,
			[]any{steelmanDiscovery, steelmanDesign, StepDiscovery, steelmanRepository, steelmanRevision,
				steelmanDiscoveryAt},
		},
		{
			`INSERT INTO design_steps (step, design, kind, subject, repository, revision, delta, created)
			VALUES (?, ?, ?, 'Closure pass', ?, ?, 'the closure delta', ?)`,
			[]any{steelmanClosure, steelmanDesign, StepClosure, steelmanRepository, steelmanRevision,
				steelmanClosureAt},
		},
		{
			`INSERT INTO design_questions (design, seq, contract, text, options, recommendation, asker, asked, answer,
			accepted, maker, quote, maker_reason, delegation, answerer, answered, place)
			VALUES (?, 1, '', 'Keep the steelman?', '["keep","drop"]', 'keep', ?, ?, 'keep', 1, 'owner_serve', 'keep it',
			'it is the audit', '', ?, ?, 'design')`,
			[]any{steelmanDesign, steelmanWriter, steelmanFirstAsked, steelmanWriter, steelmanFirstAnswered},
		},
		{
			`INSERT INTO design_questions (design, seq, contract, text, options, recommendation, asker, asked, answer,
			accepted, maker, quote, maker_reason, delegation, answerer, answered, place)
			VALUES (?, 2, '', 'Name the record?', '["steelman","returns"]', 'returns', ?, ?, '', 0, '', '', '', '', '', 0,
			'')`,
			[]any{steelmanDesign, steelmanWriter, steelmanSecondAsked},
		},
		{
			`INSERT INTO design_dispositions (design, seq, item, disposition, reason, boundary, maker, quote, maker_reason,
			delegation, session, at)
			VALUES (?, 1, ?, 'open', 'the item is open', 'the design', 'conversation', '', 'the steelman raised it',
			'delegation-steelman', ?, ?)`,
			[]any{steelmanDesign, steelmanItem, steelmanWriter, steelmanOpenedAt},
		},
		{
			`INSERT INTO design_dispositions (design, seq, item, disposition, reason, boundary, maker, quote, maker_reason,
			delegation, session, at)
			VALUES (?, 2, ?, 'adopted', 'the owner adopted it', 'the design', 'owner_serve', 'adopt it', 'it fits', '',
			?, ?)`,
			[]any{steelmanDesign, steelmanItem, steelmanWriter, steelmanAdoptedAt},
		},
	}
	for _, statement := range statements {
		if _, err := db.ExecContext(ctx, statement.query, statement.args...); err != nil {
			t.Fatalf("seed at version 160: %v\n%s", err, statement.query)
		}
	}
}

// openSteelmanRecords seeds a store at version 160 at path and opens it, which migrates it to the newest version. Its
// slow-call clock is a fake clock that does not move, so the open reads no wall clock. The store is closed when the test
// ends.
func openSteelmanRecords(t *testing.T, path string) *Store {
	t.Helper()
	fixture := openStoreAtVersion(t, path, 160)
	seedSteelmanRecords(t, fixture)
	if err := fixture.Close(); err != nil {
		t.Fatalf("close fixture at version 160: %v", err)
	}
	clock := &slowCallClock{now: time.Unix(steelmanAddedAt, 0)}
	s, err := Open(context.Background(), path, noSync(), withCallClock(clock.Now))
	if err != nil {
		t.Fatalf("Open at version 160: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close migrated store: %v", err)
		}
	})
	return s
}

// steelmanStepRow is the steps row of a seeded step, ended, as Store.Step reads it.
func steelmanStepRow(id, agent, result string, started, ended int64) StepRow {
	return StepRow{
		ID: id, Agent: agent, Prompt: "Check the packet", Schema: "{}", Workspace: steelmanRepository,
		Revision: steelmanRevision, DoneValue: "done", ReadOnly: true, Owned: []string{}, Gate: []string{},
		Started: time.Unix(started, 0), Checks: []StepCheck{}, Result: result, Status: "done", End: "done",
		Reason: "returned", Ended: time.Unix(ended, 0), GateNeeds: []StepNeed{}, Verdicts: []StepVerdict{},
	}
}

// steelmanQuestions are the two questions the seed wrote, as DesignQuestions reads them once migrated: Finding is empty,
// and the answered question keeps its answer and place.
func steelmanQuestions() []DesignQuestion {
	return []DesignQuestion{
		{
			Design: steelmanDesign, Seq: 1, Text: "Keep the steelman?", Options: []string{"keep", "drop"},
			Recommendation: "keep", Asker: steelmanWriter, Asked: time.Unix(steelmanFirstAsked, 0), Answer: "keep",
			Accepted: true,
			Maker:    StageMaker{Kind: StageMakerOwnerServe, Quote: "keep it", Reason: "it is the audit"},
			Answerer: steelmanWriter, Answered: time.Unix(steelmanFirstAnswered, 0), Place: "design",
		},
		{
			Design: steelmanDesign, Seq: 2, Text: "Name the record?", Options: []string{"steelman", "returns"},
			Recommendation: "returns", Asker: steelmanWriter, Asked: time.Unix(steelmanSecondAsked, 0),
		},
	}
}

// steelmanDispositions are the two dispositions of steelmanItem the seed wrote, as DesignDispositions reads them once
// migrated, with Revised empty.
func steelmanDispositions() []DesignDisposition {
	return []DesignDisposition{
		{
			Design: steelmanDesign, Seq: 1, Item: steelmanItem, Disposition: DispositionOpen,
			Reason: "the item is open", Boundary: "the design",
			Maker: StageMaker{
				Kind: StageMakerConversation, Reason: "the steelman raised it", Delegation: "delegation-steelman",
			},
			Session: steelmanWriter, At: time.Unix(steelmanOpenedAt, 0),
		},
		{
			Design: steelmanDesign, Seq: 2, Item: steelmanItem, Disposition: DispositionAdopted,
			Reason: "the owner adopted it", Boundary: "the design",
			Maker:   StageMaker{Kind: StageMakerOwnerServe, Quote: "adopt it", Reason: "it fits"},
			Session: steelmanWriter, At: time.Unix(steelmanAdoptedAt, 0),
		},
	}
}

// steelmanSteps are the design's steps as DesignSteps reads them, oldest first.
func steelmanSteps() []DesignStep {
	return []DesignStep{
		{
			Step: steelmanDiscovery, Design: steelmanDesign, Kind: StepDiscovery, Subject: "Discovery pass",
			Repository: steelmanRepository, Revision: steelmanRevision, Delta: "the discovery delta",
			Created: time.Unix(steelmanDiscoveryAt, 0),
		},
		{
			Step: steelmanClosure, Design: steelmanDesign, Kind: StepClosure, Subject: "Closure pass",
			Repository: steelmanRepository, Revision: steelmanRevision, Delta: "the closure delta",
			Created: time.Unix(steelmanClosureAt, 0),
		},
	}
}

// assertSteelmanRecords checks that the store reads the seeded steps, their steps rows, questions and dispositions as they
// were, with the new fields empty. extraQuestions and extraDispositions are the records written after the seeded ones,
// which read after them.
func assertSteelmanRecords(t *testing.T, s *Store, when string, extraQuestions []DesignQuestion,
	extraDispositions []DesignDisposition,
) {
	t.Helper()
	ctx := context.Background()
	steps := []StepRow{
		steelmanStepRow(steelmanDiscovery, StepDiscovery, steelmanDiscoveryReturn, steelmanDiscoveryAt,
			steelmanDiscoveryEnd),
		steelmanStepRow(steelmanClosure, StepClosure, steelmanClosureReturn, steelmanClosureAt, steelmanClosureEnd),
	}
	for _, want := range steps {
		got, err := s.Step(ctx, want.ID)
		if err != nil {
			t.Fatalf("Step %s %s: %v", want.ID, when, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Step %s %s = %+v, want %+v", want.ID, when, got, want)
		}
	}
	designSteps, err := s.DesignSteps(ctx, steelmanDesign)
	if err != nil {
		t.Fatalf("DesignSteps %s: %v", when, err)
	}
	if want := steelmanSteps(); !reflect.DeepEqual(designSteps, want) {
		t.Fatalf("DesignSteps %s = %+v, want %+v", when, designSteps, want)
	}
	questions, err := s.DesignQuestions(ctx, steelmanDesign)
	if err != nil {
		t.Fatalf("DesignQuestions %s: %v", when, err)
	}
	if want := append(steelmanQuestions(), extraQuestions...); !reflect.DeepEqual(questions, want) {
		t.Fatalf("DesignQuestions %s = %+v, want %+v", when, questions, want)
	}
	dispositions, err := s.DesignDispositions(ctx, steelmanDesign)
	if err != nil {
		t.Fatalf("DesignDispositions %s: %v", when, err)
	}
	if want := append(steelmanDispositions(), extraDispositions...); !reflect.DeepEqual(dispositions, want) {
		t.Fatalf("DesignDispositions %s = %+v, want %+v", when, dispositions, want)
	}
}

// TestSteelmanRecordsMigrateKeepsRecords checks that a store from before 00163_steelman_records.sql opens, migrates and
// reads back its steps, their steps rows and results, its questions and its dispositions as they were, with Finding and
// Revised empty.
func TestSteelmanRecordsMigrateKeepsRecords(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openSteelmanRecords(t, path)
	assertSteelmanRecords(t, s, "after Open", nil, nil)
}

// TestSteelmanRecordsMigrateStoresFindingAndRevision checks that a store migrated from version 160 stores a question asked
// with a finding and a disposition with a revision note, and reads each back beside the seeded records, with the other
// records' new fields still empty.
func TestSteelmanRecordsMigrateStoresFindingAndRevision(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openSteelmanRecords(t, path)

	asked, err := s.AskDesignQuestion(ctx, DesignQuestion{
		Design: steelmanDesign, Text: "Which finding stands?", Options: []string{"the first", "the second"},
		Recommendation: "the first", Asker: steelmanWriter, Asked: time.Unix(steelmanAddedAt, 0),
		Finding: "the closure return drops a concern",
	})
	if err != nil {
		t.Fatalf("ask with a finding: %v", err)
	}
	if asked.Seq != 3 {
		t.Fatalf("ask numbered %d, want 3", asked.Seq)
	}
	question := DesignQuestion{
		Design: steelmanDesign, Seq: 3, Text: "Which finding stands?", Options: []string{"the first", "the second"},
		Recommendation: "the first", Asker: steelmanWriter, Asked: time.Unix(steelmanAddedAt, 0),
		Finding: "the closure return drops a concern",
	}
	if !reflect.DeepEqual(asked, question) {
		t.Fatalf("ask with a finding returned %+v, want %+v", asked, question)
	}
	got, err := s.DesignQuestion(ctx, steelmanDesign, 3)
	if err != nil {
		t.Fatalf("DesignQuestion: %v", err)
	}
	if !reflect.DeepEqual(got, question) {
		t.Fatalf("DesignQuestion = %+v, want %+v", got, question)
	}

	revised := DesignDisposition{
		Design: steelmanDesign, Item: steelmanItem, Disposition: DispositionRevisedAfterClosure,
		Reason: "the closure found a gap", Boundary: "the design", Revised: "the item now names the closure gap",
		Maker:   StageMaker{Kind: StageMakerConversation, Reason: "the closure found the gap"},
		Session: steelmanWriter, At: time.Unix(steelmanAddedAt, 0),
	}
	if err := s.AddDesignDisposition(ctx, revised); err != nil {
		t.Fatalf("add a disposition with a revision note: %v", err)
	}
	revised.Seq = 3
	assertSteelmanRecords(t, s, "after the ask and the disposition", []DesignQuestion{question},
		[]DesignDisposition{revised})
}

// TestSteelmanRecordsMigrateStepsDownAndUp checks that the Down and the second Up of 00163_steelman_records.sql leave the
// rows a store holds as they were. After the Down, finding and revised are gone and every row of the two tables reads
// with the columns of version 160, as it did before the Down. After the second Up, the records read back as they did
// before the Down.
func TestSteelmanRecordsMigrateStepsDownAndUp(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, provider := storeAtVersion(t, 160)
	seedSteelmanRecords(t, fixtureDB{s: s})
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("Up from version 160: %v", err)
	}
	assertSteelmanRecords(t, s, "after Up", nil, nil)

	tables := []string{"design_questions", "design_dispositions"}
	before := map[string][][]any{}
	for _, table := range tables {
		before[table] = rowsOf(t, s.db.DB, table)
	}

	if _, err := provider.DownTo(ctx, 160); err != nil {
		t.Fatalf("Down of 00163: %v", err)
	}
	if columns := columnsOf(t, s, "design_questions"); slices.Contains(columns, "finding") {
		t.Fatalf("design_questions columns after Down = %v, want finding gone", columns)
	}
	if columns := columnsOf(t, s, "design_dispositions"); slices.Contains(columns, "revised") {
		t.Fatalf("design_dispositions columns after Down = %v, want revised gone", columns)
	}
	for _, table := range tables {
		got := rowsOf(t, s.db.DB, table)
		if want := leadingColumns(before[table], got); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s after Down = %v, want %v", table, got, want)
		}
	}

	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("Up of 00163 again: %v", err)
	}
	assertSteelmanRecords(t, s, "after the second Up", nil, nil)
}
