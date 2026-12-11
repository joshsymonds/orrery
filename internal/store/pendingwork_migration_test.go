package store

import (
	"context"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// The invented sessions of the record migration tests: recordCaller waits on steps, recordMarkedCaller waits on a step
// whose end it has marked already, and recordAsker is the step that asks for the captures.
const (
	recordCaller       = "rec-caller"
	recordMarkedCaller = "rec-marked-caller"
	recordAsker        = "rec-asker"
)

// deliveredRead matches the word delivered in SQL, as the column evidence_captures.delivered is named. A column whose
// name ends in _delivered is another column, and does not match.
var deliveredRead = regexp.MustCompile(`\bdelivered\b`)

// seedPendingRecord stores the invented sessions, steps and captures of the record migration tests at
// pendingStepsVersion, by raw statements, since the pending_work table does not exist there yet. Two steps wait on
// recordCaller, a running one and an ended one; a step whose caller has its mark already, a step with no caller, and
// rec-step-orphan, an ended step whose caller has no sessions row, get no row. The captures are a running one, one ended and unsettled, one ended and settled, one ended and settled whose
// end is marked after the migration, and one delivered before it.
func seedPendingRecord(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	for _, id := range []string{recordCaller, recordMarkedCaller} {
		if _, err := s.db.DB.ExecContext(ctx,
			`INSERT INTO sessions (id, server, pane) VALUES (?, '', '')`, id); err != nil {
			t.Fatalf("insert session %s: %v", id, err)
		}
	}
	if _, err := s.db.DB.ExecContext(ctx,
		`INSERT INTO caller_events (event, session, at) VALUES ('step:rec-step-marked', ?, ?)`,
		recordMarkedCaller, pendingCaptureAt(90).Unix()); err != nil {
		t.Fatalf("insert caller event of rec-step-marked: %v", err)
	}
	steps := []struct {
		id, caller, endValue string
	}{
		{"rec-step-running", recordCaller, ""},
		{"rec-step-ended", recordCaller, "done"},
		{"rec-step-marked", recordMarkedCaller, "done"},
		{"rec-step-callerless", "", "done"},
		{"rec-step-orphan", "rec-gone", "done"},
	}
	for _, step := range steps {
		var ended int64
		if step.endValue != "" {
			ended = pendingCaptureAt(90).Unix()
		}
		if _, err := s.db.DB.ExecContext(ctx, `INSERT INTO steps
			(id, agent, prompt, output_schema, workspace, revision, worktree, done_value, read_only, owned, gate,
			 gate_limit, started, checks, result, status, end_value, reason, ended, caller)
			VALUES (?, 'implementer', 'do it', '{}', '/ws', 'rev', '/wt', 'DONE', 0, '[]', '[]',
			 0, ?, '[]', '', '', ?, '', ?, ?)`,
			step.id, pendingCaptureAt(50).Unix(), step.endValue, ended, step.caller,
		); err != nil {
			t.Fatalf("insert step %s: %v", step.id, err)
		}
	}
	captures := []struct {
		id                string
		created, ended    int64
		settled, delivery int
	}{
		{id: "rec-cap-running", created: pendingCaptureAt(100).Unix()},
		{id: "rec-cap-unsettled", created: pendingCaptureAt(110).Unix(), ended: pendingCaptureAt(120).Unix()},
		{id: "rec-cap-settled", created: pendingCaptureAt(130).Unix(), ended: pendingCaptureAt(140).Unix(), settled: 1},
		{id: "rec-cap-marked", created: pendingCaptureAt(150).Unix(), ended: pendingCaptureAt(160).Unix(), settled: 1},
		{
			id: "rec-cap-delivered", created: pendingCaptureAt(170).Unix(), ended: pendingCaptureAt(180).Unix(),
			settled: 1, delivery: 1,
		},
	}
	for _, c := range captures {
		state := "ended"
		if c.ended == 0 {
			state = "running"
		}
		if _, err := s.db.DB.ExecContext(ctx, `INSERT INTO evidence_captures (id, epic, repository, step, role, runner,
			commit_sha, argv, files, limit_seconds, state, created, ended, delivered, settled)
			VALUES (?, 'orrery-record/migrate', '/repo-record', ?, 'step', 'local', 'abc1234', '[]', '[]', 60,
			?, ?, ?, ?, ?)`,
			c.id, recordAsker, state, c.created, c.ended, c.delivery, c.settled,
		); err != nil {
			t.Fatalf("seed capture %s: %v", c.id, err)
		}
	}
}

// captureHasDelivered reports whether evidence_captures still has the delivered column, as the store's schema names it.
func captureHasDelivered(t *testing.T, s *Store) bool {
	t.Helper()
	var n int
	if err := s.db.DB.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM pragma_table_info('evidence_captures') WHERE name = 'delivered'`).Scan(&n); err != nil {
		t.Fatalf("read the columns of evidence_captures: %v", err)
	}
	return n > 0
}

// TestPendingWorkRecordMigrationUpRecordsWorkInFlightAndDropsDelivered migrates a store at pendingStepsVersion holding
// invented steps and captures up through 00223. The record holds exactly the work in flight: each step with a caller
// whose end has no mark, and each capture not yet delivered, with the end of the ended ones that are settled. The
// delivered column is gone.
func TestPendingWorkRecordMigrationUpRecordsWorkInFlightAndDropsDelivered(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, provider := storeAtVersion(t, pendingStepsVersion)
	seedPendingRecord(t, s)

	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatalf("Up of 00223 from version %d: %v", pendingStepsVersion, err)
	}

	want := []PendingWork{
		{Session: recordAsker, Kind: "capture", Work: "rec-cap-marked", Event: "capture:rec-cap-marked",
			Started: pendingCaptureAt(150), Ended: pendingCaptureAt(160)},
		{Session: recordAsker, Kind: "capture", Work: "rec-cap-running", Event: "capture:rec-cap-running",
			Started: pendingCaptureAt(100)},
		{Session: recordAsker, Kind: "capture", Work: "rec-cap-settled", Event: "capture:rec-cap-settled",
			Started: pendingCaptureAt(130), Ended: pendingCaptureAt(140)},
		{Session: recordAsker, Kind: "capture", Work: "rec-cap-unsettled", Event: "capture:rec-cap-unsettled",
			Started: pendingCaptureAt(110)},
		{Session: recordCaller, Kind: stepWorkKind, Work: "rec-step-ended", Event: "step:rec-step-ended",
			Started: pendingCaptureAt(50), Ended: pendingCaptureAt(90)},
		{Session: recordCaller, Kind: stepWorkKind, Work: "rec-step-running", Event: "step:rec-step-running",
			Started: pendingCaptureAt(50)},
	}
	if got := pendingStepRows(t, s); !reflect.DeepEqual(got, want) {
		t.Fatalf("pending_work after Up = %+v, want %+v", got, want)
	}
	if captureHasDelivered(t, s) {
		t.Errorf("evidence_captures still has the delivered column after Up, want it dropped")
	}
}

// TestPendingWorkRecordMigrationDownRestoresDeliveredFromMarks migrates the seeded store up, then records the mark of
// one settled capture's end under its asking step, as the caller pass does after the migration, and migrates down. The
// capture with the mark and the one delivered before the migration are restored as delivered; the captures still owed
// are restored as not delivered, the settled one included, since its end is not marked.
func TestPendingWorkRecordMigrationDownRestoresDeliveredFromMarks(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	// The seed is one version older than the others: the store walks up through 00222 and then 00223.
	s, provider := storeAtVersion(t, pendingStepsVersion-1)
	seedPendingRecord(t, s)
	for range 2 {
		if _, err := provider.UpByOne(ctx); err != nil {
			t.Fatalf("Up from version %d: %v", pendingStepsVersion-1, err)
		}
	}
	if _, err := s.db.DB.ExecContext(ctx,
		`INSERT INTO caller_events (event, session, at) VALUES ('capture:rec-cap-marked', ?, ?)`,
		recordAsker, pendingCaptureAt(170).Unix()); err != nil {
		t.Fatalf("mark the end of rec-cap-marked: %v", err)
	}

	if _, err := provider.Down(ctx); err != nil {
		t.Fatalf("Down of 00223: %v", err)
	}

	rows, err := s.db.DB.QueryContext(ctx, `SELECT id, delivered FROM evidence_captures`)
	if err != nil {
		t.Fatalf("read delivered of the captures: %v", err)
	}
	got := map[string]int64{}
	for rows.Next() {
		var id string
		var delivered int64
		if err = rows.Scan(&id, &delivered); err != nil {
			t.Fatalf("scan delivered of a capture: %v", err)
		}
		got[id] = delivered
	}
	if err = rowsDone(rows); err != nil {
		t.Fatalf("read delivered of the captures: %v", err)
	}
	want := map[string]int64{
		"rec-cap-running":   0,
		"rec-cap-unsettled": 0,
		"rec-cap-settled":   0,
		"rec-cap-marked":    1,
		"rec-cap-delivered": 1,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("delivered of the captures after Down = %v, want %v", got, want)
	}
	if !captureHasDelivered(t, s) {
		t.Errorf("evidence_captures has no delivered column after Down, want it restored")
	}
	var tables int
	if err = s.db.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'pending_work'`).Scan(&tables); err != nil {
		t.Fatalf("read the tables after Down: %v", err)
	}
	if tables != 0 {
		t.Errorf("pending_work exists after Down, want it dropped")
	}
}

// TestPendingWorkRecordMigrationQueriesReadNoDeliveredColumn reads queries.sql and checks that no query naming
// evidence_captures reads its delivered column: the readers of the captures in flight read the pending work instead.
func TestPendingWorkRecordMigrationQueriesReadNoDeliveredColumn(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("queries.sql")
	if err != nil {
		t.Fatalf("read queries.sql: %v", err)
	}
	// Each query opens with a "-- name:" line; the text before the first one is the file's header.
	queries := strings.Split(string(src), "-- name: ")[1:]
	var captureQueries int
	for _, query := range queries {
		if !strings.Contains(query, "evidence_captures") {
			continue
		}
		captureQueries++
		name, _, _ := strings.Cut(query, " ")
		if deliveredRead.MatchString(query) {
			t.Errorf("query %s reads evidence_captures.delivered, want it to read pending_work", name)
		}
	}
	if captureQueries == 0 {
		t.Fatal("no query of queries.sql names evidence_captures: the file was not read")
	}
}
