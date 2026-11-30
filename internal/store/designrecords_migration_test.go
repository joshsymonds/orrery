package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// This file checks migration 00160_design_idea.sql, which adds the idea columns to designs. A store at version 156
// holds an invented design with one contract, a draft, a step whose steps row has ended and read that contract, and two
// lines of the design's log. Open migrates it to the newest version, and the design, its contract, its draft, its step,
// the step's read and its log read back as they were, with the idea empty.

// The invented records seedDesignRecordsStore writes at version 155.
const (
	keptDesign   = "orrery-7a8b9c0/design-kept"
	keptContract = "orrery-7a8b9c0/contract-kept"
	keptDraft    = "orrery-7a8b9c0/draft-kept"
	keptStep     = "step-kept"
	keptWriter   = "claude-kept-writer"
	keptHost     = "host-kept"
)

// The times of the invented records, in unix seconds. The fake clock of openMigratedDesignRecords is set after them.
const (
	keptContractAt = 1700000300
	keptCreated    = 1700000400
	keptDraftAt    = 1700000450
	keptDraftEdit  = 1700000460
	keptStepStart  = 1700000500
	keptStepEnd    = 1700000600
	keptLineOne    = 1700000510
	keptLineTwo    = 1700000520
)

// seedDesignRecordsStore writes a store at version 156 to path, holding the invented design keptDesign: its contract,
// its draft, its step with the step's steps row ended and the read of its contract, and its two log lines.
func seedDesignRecordsStore(t *testing.T, path string) {
	t.Helper()
	ctx := context.Background()
	fixture := openStoreAtVersion(t, path, 156)
	statements := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO sessions (id, server, pane) VALUES (?, '', '%5')`, []any{keptWriter}},
		{`INSERT INTO contracts (id, created) VALUES (?, ?)`, []any{keptContract, keptContractAt}},
		{`INSERT INTO contract_versions (contract, version, repository, title, care, body, decisions, open_decisions,
			words, writer, at, changed_rows, changed_sections)
			VALUES (?, 1, '/work/kept-repo', 'Kept contract', 'serious', '{}', '[]', 0, 'Keep the design', ?, ?, '[]', '[]')`,
			[]any{keptContract, keptWriter, keptContractAt}},
		{`INSERT INTO contract_states (contract, seq, state, version, session, words, at)
			VALUES (?, 1, ?, 1, ?, 'Keep the design', ?)`,
			[]any{keptContract, ContractProposed, keptWriter, keptContractAt}},
		{`INSERT INTO designs (id, title, conversation, created, host) VALUES (?, 'Kept design', ?, ?, ?)`,
			[]any{keptDesign, keptWriter, keptCreated, keptHost}},
		{`INSERT INTO design_contracts (contract, design, position, added) VALUES (?, ?, 1, ?)`,
			[]any{keptContract, keptDesign, keptCreated}},
		{`INSERT INTO contract_drafts (id, design, repository, title, body, decisions, words, writer, created, updated)
			VALUES (?, ?, '/work/kept-repo', 'Kept draft', '{}', '[]', 'Keep the draft', ?, ?, ?)`,
			[]any{keptDraft, keptDesign, keptWriter, keptDraftAt, keptDraftEdit}},
		{
			`INSERT INTO steps (id, agent, prompt, output_schema, workspace, revision, worktree, done_value, read_only, owned,
			gate, gate_limit, started, checks, result, status, end_value, reason, ended)
			VALUES (?, 'research', 'Is the contract read?', '{}', '/work/kept-repo', 'rev-kept', '', 'done', 1,
			'["internal/store/designs.go"]', '[]', 0, ?, '[]', '', 'done', 'done', 'returned', ?)`,
			[]any{keptStep, keptStepStart, keptStepEnd},
		},
		{`INSERT INTO design_steps (step, design, kind, subject, repository, revision, delta, created)
			VALUES (?, ?, 'research', 'Is the contract read?', '/work/kept-repo', 'rev-kept', 'a kept delta', ?)`,
			[]any{keptStep, keptDesign, keptStepStart}},
		{`INSERT INTO design_step_reads (step, contract, version) VALUES (?, ?, 1)`,
			[]any{keptStep, keptContract}},
		{`INSERT INTO design_log (design, seq, at, maker, session, what, ids, words)
			VALUES (?, 1, ?, 'conversation', ?, 'asked', '["Q1"]', 'Keep the design?')`,
			[]any{keptDesign, keptLineOne, keptWriter}},
		{`INSERT INTO design_log (design, seq, at, maker, session, what, ids, words)
			VALUES (?, 2, ?, 'orreryd', '', 'step ended', '[]', 'research returned')`,
			[]any{keptDesign, keptLineTwo}},
	}
	for _, statement := range statements {
		if _, err := fixture.ExecContext(ctx, statement.query, statement.args...); err != nil {
			t.Fatalf("seed at version 156: %v\n%s", err, statement.query)
		}
	}
	if err := fixture.Close(); err != nil {
		t.Fatalf("close fixture at version 156: %v", err)
	}
}

// openMigratedDesignRecords opens the store at path, which migrates it to the newest version. Its slow-call clock is a
// fake clock that does not move, so the open reads no wall clock. The store is closed when the test ends.
func openMigratedDesignRecords(t *testing.T, path string) *Store {
	t.Helper()
	clock := &slowCallClock{now: time.Unix(1700000700, 0)}
	s, err := Open(context.Background(), path, noSync(), withCallClock(clock.Now))
	if err != nil {
		t.Fatalf("Open at version 156: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close migrated store: %v", err)
		}
	})
	return s
}

// keptDesignRecord is the design keptDesign reads back as once it is migrated: its record with its one contract, its
// draft, and an idea that is empty, with no text, no messages, no writer and the zero time.
func keptDesignRecord() DesignRecord {
	return DesignRecord{
		Design: Design{
			ID: keptDesign, Title: "Kept design", Conversation: keptWriter, Host: keptHost,
			Created: time.Unix(keptCreated, 0), Idea: DesignIdea{},
		},
		OfOne: true,
		State: "drafting: 0 of 1 accepted",
		Contracts: []DesignContract{
			{
				ID:         keptContract,
				Title:      "Kept contract",
				Repository: "/work/kept-repo",
				State:      ContractProposed,
				Position:   1,
			},
		},
		Drafts: []ContractDraft{keptDraftRow()},
	}
}

// keptDraftRow is the draft the seed wrote under keptDraft.
func keptDraftRow() ContractDraft {
	return ContractDraft{
		ID: keptDraft, Design: keptDesign, Repository: "/work/kept-repo", Title: "Kept draft", Body: "{}",
		Words: "Keep the draft", Writer: keptWriter, Created: time.Unix(keptDraftAt, 0),
		Updated: time.Unix(keptDraftEdit, 0),
	}
}

// keptDesignStep is the design step the seed wrote under keptStep.
func keptDesignStep() DesignStep {
	return DesignStep{
		Step:       keptStep,
		Design:     keptDesign,
		Kind:       StepResearch,
		Subject:    "Is the contract read?",
		Repository: "/work/kept-repo",
		Revision:   "rev-kept",
		Delta:      "a kept delta",
		Created:    time.Unix(keptStepStart, 0),
	}
}

// keptStepRow is the steps row the seed wrote under keptStep, ended, as Store.Step reads it.
func keptStepRow() StepRow {
	return StepRow{
		ID: keptStep, Agent: StepResearch, Prompt: "Is the contract read?", Schema: "{}",
		Workspace: "/work/kept-repo", Revision: "rev-kept", DoneValue: "done", ReadOnly: true,
		Owned: []string{"internal/store/designs.go"}, Gate: []string{}, Started: time.Unix(keptStepStart, 0),
		Checks: []StepCheck{}, Status: "done", End: "done", Reason: "returned", Ended: time.Unix(keptStepEnd, 0),
		GateNeeds: []StepNeed{}, Verdicts: []StepVerdict{},
	}
}

// keptLines are the two log lines the seed wrote under keptDesign.
func keptLines() []DesignLogLine {
	return []DesignLogLine{
		{Design: keptDesign, Seq: 1, At: keptLineOne, Maker: LogMakerConversation, Session: keptWriter,
			What: "asked", IDs: []string{"Q1"}, Words: "Keep the design?"},
		{Design: keptDesign, Seq: 2, At: keptLineTwo, Maker: LogMakerOrreryd, What: "step ended",
			Words: "research returned"},
	}
}

// TestDesignRecordsMigrateServesDesigns checks that a store from before 00160_design_idea.sql opens, migrates and
// serves its design through the Reader, both by Design and by Designs, as the design was before the migration, with
// its idea empty.
func TestDesignRecordsMigrateServesDesigns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	seedDesignRecordsStore(t, path)
	openMigratedDesignRecords(t, path)

	want := keptDesignRecord()
	reader := NewReader(path)
	got, err := reader.Design(ctx, keptDesign)
	if err != nil {
		t.Fatalf("Reader.Design: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Reader.Design = %+v, want %+v", got, want)
	}
	listed, err := reader.Designs(ctx)
	if err != nil {
		t.Fatalf("Reader.Designs: %v", err)
	}
	if !reflect.DeepEqual(listed, []DesignRecord{want}) {
		t.Fatalf("Reader.Designs = %+v, want %+v", listed, []DesignRecord{want})
	}
}

// TestDesignRecordsMigrateKeepsRecords checks that a store from before 00160_design_idea.sql opens, migrates and serves
// the rows the design's steps, log, drafts and step reads hold, as they were before the migration.
func TestDesignRecordsMigrateKeepsRecords(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	seedDesignRecordsStore(t, path)
	s := openMigratedDesignRecords(t, path)

	steps, err := s.DesignSteps(ctx, keptDesign)
	if err != nil {
		t.Fatalf("DesignSteps: %v", err)
	}
	if want := []DesignStep{keptDesignStep()}; !reflect.DeepEqual(steps, want) {
		t.Fatalf("DesignSteps = %+v, want %+v", steps, want)
	}
	step, err := s.Step(ctx, keptStep)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if want := keptStepRow(); !reflect.DeepEqual(step, want) {
		t.Fatalf("Step = %+v, want %+v", step, want)
	}
	reads, err := s.StepReadsOf(ctx, keptStep)
	if err != nil {
		t.Fatalf("StepReadsOf: %v", err)
	}
	if want := []StepRead{{Step: keptStep, Contract: keptContract, Version: 1}}; !reflect.DeepEqual(reads, want) {
		t.Fatalf("StepReadsOf = %+v, want %+v", reads, want)
	}
	lines, err := s.DesignLog(ctx, keptDesign)
	if err != nil {
		t.Fatalf("DesignLog: %v", err)
	}
	if want := keptLines(); !reflect.DeepEqual(lines, want) {
		t.Fatalf("DesignLog = %+v, want %+v", lines, want)
	}
	drafts, err := s.DesignDrafts(ctx, keptDesign)
	if err != nil {
		t.Fatalf("DesignDrafts: %v", err)
	}
	if want := []ContractDraft{keptDraftRow()}; !reflect.DeepEqual(drafts, want) {
		t.Fatalf("DesignDrafts = %+v, want %+v", drafts, want)
	}
}
