package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

// pendingStepsVersion is the version the migration of the pending rows of steps walks up from: the store as
// 00213_evidence_capture_host.sql left it, which has no pending_work table.
const pendingStepsVersion = 213

// The invented steps the migration test seeds at pendingStepsVersion, each with its caller, end and mark.
const (
	pendingStepsStart = 1700000750
	pendingStepsEnd   = 1700000900
)

// pendingStepRows returns every pending_work row of s, in order of work.
func pendingStepRows(t *testing.T, s *Store) []PendingWork {
	t.Helper()
	rows, err := s.db.DB.QueryContext(context.Background(),
		`SELECT session, kind, work, event, started, ended FROM pending_work ORDER BY work`)
	if err != nil {
		t.Fatalf("read pending_work: %v", err)
	}
	defer rows.Close()
	var out []PendingWork
	for rows.Next() {
		var row PendingWork
		var started, ended int64
		if err = rows.Scan(&row.Session, &row.Kind, &row.Work, &row.Event, &started, &ended); err != nil {
			t.Fatalf("scan pending_work: %v", err)
		}
		row.Started = time.Unix(started, 0)
		if ended != 0 {
			row.Ended = time.Unix(ended, 0)
		}
		out = append(out, row)
	}
	if err = rowsDone(rows); err != nil {
		t.Fatalf("read pending_work: %v", err)
	}
	return out
}

// TestPendingWorkRecordStepStartWritesItsRow starts a step whose caller is a session, and checks that the session waits
// on it: its pending row names the step as the work, its event as the step event, and the step's start.
func TestPendingWorkRecordStepStartWritesItsRow(t *testing.T) {
	t.Parallel()
	s, _ := openPendingStore(t)
	addPendingEngines(t, s, "eng-start")
	startStepAt(t, s, "step-started", "eng-start", pendingAt())

	open := pendingWorkOpen(t, s, "eng-start")
	want := []PendingWork{{
		Session: "eng-start", Kind: stepWorkKind, Work: "step-started", Event: "step:step-started",
		Started: pendingAt(),
	}}
	if !reflect.DeepEqual(open, want) {
		t.Fatalf("OpenWork(eng-start) = %+v, want %+v", open, want)
	}
}

// TestPendingWorkRecordStepFailedWriteLeavesNeitherRow runs a step's insert and a later op in one write, and the later
// op fails. The write rolls back, so the step has no row and no pending row is left under its caller.
func TestPendingWorkRecordStepFailedWriteLeavesNeitherRow(t *testing.T) {
	t.Parallel()
	s, _ := openPendingStore(t)
	addPendingEngines(t, s, "eng-rolled")
	ops := []EngineOp{
		StepAdd{ID: "step-rolled", Agent: "implementer", Prompt: "do it", Caller: EpicCaller{Session: "eng-rolled"}},
		StepReturn{ID: "step-missing", Result: "R"},
	}
	if err := s.ApplyEngine(context.Background(), ops, pendingAt()); err == nil {
		t.Fatal("ApplyEngine with a return of a missing step succeeded, want an error")
	}

	if _, err := s.Step(context.Background(), "step-rolled"); !errors.Is(err, ErrNoStep) {
		t.Errorf("Step(step-rolled) error = %v, want ErrNoStep: the failed write must leave no step", err)
	}
	if open := pendingWorkOpen(t, s, "eng-rolled"); len(open) != 0 {
		t.Errorf("OpenWork(eng-rolled) = %+v after the failed write, want none", open)
	}
}

// TestPendingWorkRecordStepDuplicateInsertLeavesNoRow inserts a step whose id is taken, with a second caller. The
// insert fails, so the second caller gets no pending row, and the first caller keeps the row of the step that was
// stored.
func TestPendingWorkRecordStepDuplicateInsertLeavesNoRow(t *testing.T) {
	t.Parallel()
	s, _ := openPendingStore(t)
	addPendingEngines(t, s, "eng-first", "eng-second")
	startStepAt(t, s, "step-dup", "eng-first", pendingAt())

	dup := StepAdd{ID: "step-dup", Agent: "implementer", Prompt: "do it", Caller: EpicCaller{Session: "eng-second"}}
	if err := s.ApplyEngine(context.Background(), []EngineOp{dup}, pendingAt().Add(time.Minute)); err == nil {
		t.Fatal("ApplyEngine with a duplicate step id succeeded, want an error")
	}

	if open := pendingWorkOpen(t, s, "eng-second"); len(open) != 0 {
		t.Errorf("OpenWork(eng-second) = %+v after the failed insert, want none", open)
	}
	first := pendingWorkOpen(t, s, "eng-first")
	if len(first) != 1 || !first[0].Started.Equal(pendingAt()) {
		t.Errorf("OpenWork(eng-first) = %+v, want the one row the stored step began with at %v", first, pendingAt())
	}
}

// TestPendingWorkRecordStepWithoutCallerWritesNone starts a step with no caller and a step whose caller names no
// sessions row. Both steps are stored, and neither writes a pending row.
func TestPendingWorkRecordStepWithoutCallerWritesNone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openPendingStore(t)
	ops := []EngineOp{
		StepAdd{ID: "step-callerless", Agent: "implementer", Prompt: "do it"},
		StepAdd{
			ID: "step-unresolved", Agent: "implementer", Prompt: "do it",
			Caller: EpicCaller{Session: "no-such-session"},
		},
	}
	if err := s.ApplyEngine(ctx, ops, pendingAt()); err != nil {
		t.Fatalf("ApplyEngine add steps: %v", err)
	}
	for _, id := range []string{"step-callerless", "step-unresolved"} {
		if _, err := s.Step(ctx, id); err != nil {
			t.Errorf("Step(%s): %v, want the step stored", id, err)
		}
	}
	if rows := pendingStepRows(t, s); len(rows) != 0 {
		t.Errorf("pending_work after steps with no caller = %+v, want none", rows)
	}
}

// TestPendingWorkRecordStepEndRecordsEndedOnce ends a step, and ends it again at a later time. The pending row keeps
// the first end, and the session's open work lists the ended row with it.
func TestPendingWorkRecordStepEndRecordsEndedOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openPendingStore(t)
	addPendingEngines(t, s, "eng-ended")
	startStepAt(t, s, "step-ended", "eng-ended", pendingAt())

	first := pendingAt().Add(30 * time.Second)
	endPendingStep(t, s, "step-ended", "E", first)
	later := first.Add(time.Minute)
	end := StepEnd{ID: "step-ended", End: "done", Status: "passed", Reason: "gate green"}
	if err := s.ApplyEngine(ctx, []EngineOp{end}, later); err != nil {
		t.Fatalf("ApplyEngine second end of step-ended: %v", err)
	}

	open := pendingWorkOpen(t, s, "eng-ended")
	if len(open) != 1 || !open[0].Ended.Equal(first) {
		t.Errorf("OpenWork(eng-ended) = %+v, want the one ended row with its first end %v", open, first)
	}
}

// TestPendingWorkRecordStepMigrationRecordsStepsInFlight seeds five invented steps at pendingStepsVersion and migrates
// the store up. A running step with a caller and an ended step with a caller that has no mark get a row, the running
// one with no end. An ended step whose caller has its mark, a step with no caller, and a step whose caller has no
// sessions row get none.
func TestPendingWorkRecordStepMigrationRecordsStepsInFlight(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, provider := storeAtVersion(t, pendingStepsVersion)
	seedPendingStepsOlder(t, s)
	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatalf("Up of 00214 from version %d: %v", pendingStepsVersion, err)
	}

	want := []PendingWork{
		{
			Session: "eng-ended", Kind: stepWorkKind, Work: "step-ended", Event: "step:step-ended",
			Started: time.Unix(pendingStepsStart, 0), Ended: time.Unix(pendingStepsEnd, 0),
		},
		{
			Session: "eng-running", Kind: stepWorkKind, Work: "step-running", Event: "step:step-running",
			Started: time.Unix(pendingStepsStart, 0),
		},
	}
	if got := pendingStepRows(t, s); !reflect.DeepEqual(got, want) {
		t.Fatalf("pending_work after Up = %+v, want %+v", got, want)
	}
}

// seedPendingStepsOlder stores the invented sessions, caller events and steps of the migration test at
// pendingStepsVersion, by raw statements, since the pending_work table does not exist there yet.
func seedPendingStepsOlder(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	for _, id := range []string{"eng-running", "eng-ended", "eng-marked"} {
		if _, err := s.db.DB.ExecContext(ctx,
			`INSERT INTO sessions (id, server, pane) VALUES (?, '', '')`, id); err != nil {
			t.Fatalf("insert session %s: %v", id, err)
		}
	}
	if _, err := s.db.DB.ExecContext(ctx,
		`INSERT INTO caller_events (event, session, at) VALUES ('step:step-marked', 'eng-marked', ?)`,
		pendingStepsEnd); err != nil {
		t.Fatalf("insert caller event of step-marked: %v", err)
	}
	steps := []struct {
		id, caller, endValue string
	}{
		{"step-running", "eng-running", ""},
		{"step-ended", "eng-ended", "done"},
		{"step-marked", "eng-marked", "done"},
		{"step-callerless", "", "done"},
		{"step-orphan", "eng-gone", "done"},
	}
	for _, step := range steps {
		var ended int64
		if step.endValue != "" {
			ended = pendingStepsEnd
		}
		if _, err := s.db.DB.ExecContext(ctx, `INSERT INTO steps
			(id, agent, prompt, output_schema, workspace, revision, worktree, done_value, read_only, owned, gate,
			 gate_limit, started, checks, result, status, end_value, reason, ended, caller)
			VALUES (?, 'implementer', 'do it', '{}', '/ws', 'rev', '/wt', 'DONE', 0, '[]', '[]',
			 0, ?, '[]', '', '', ?, '', ?, ?)`,
			step.id, pendingStepsStart, step.endValue, ended, step.caller,
		); err != nil {
			t.Fatalf("insert step %s: %v", step.id, err)
		}
	}
}
