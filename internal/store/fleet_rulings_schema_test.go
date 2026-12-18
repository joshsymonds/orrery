package store

import (
	"database/sql"
	"io/fs"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func TestFleetRulings_Schema(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "rulings.db")
	sqliteSnapshot(t, path)

	// Migrate outside the store's write observer with foreign keys enforced.
	db := sql.OpenDB(newConnector(path + "?_synchronous=OFF&_foreign_keys=on"))
	db.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	migrations, err := fs.Sub(migrationFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrations)
	if err != nil {
		t.Fatal(err)
	}
	sources := provider.ListSources()
	i := slices.IndexFunc(sources, func(src *goose.Source) bool {
		return filepath.Base(src.Path) == "00242_fleet_rulings.sql"
	})
	if i < 1 {
		t.Fatal("missing 00242_fleet_rulings or its predecessor")
	}
	previous, rulings := sources[i-1].Version, sources[i].Version
	if rulings != 242 {
		t.Fatalf("ruling version %05d, want 00242", rulings)
	}
	if _, err = provider.DownTo(ctx, rulings); err != nil {
		t.Fatal(err)
	}
	fresh := schemaObjects(t, db)
	q := sqlcgen.New(sqliteMigrationFixture{db})
	checkEmptyFleetRelief(t, q)
	// Exclude only the ruling tables and their indexes, independently of Down.
	rulingTables := []string{
		"fleet_ruling_head", "fleet_queue", "fleet_snapshots", "fleet_decisions",
		"fleet_decision_targets", "fleet_reasons", "fleet_warden_holds", "fleet_attempt_fences",
	}
	prior := slices.DeleteFunc(slices.Clone(fresh), func(o schemaObject) bool {
		return slices.Contains(rulingTables, o.table)
	})
	if _, err = provider.DownTo(ctx, previous); err != nil {
		t.Fatal(err)
	}
	if len(prior) >= len(fresh) || !slices.Equal(prior, schemaObjects(t, db)) {
		t.Fatalf("%05d Down did not restore exactly the %05d schema", rulings, previous)
	}
	history := interruptedJournal()
	for n, r := range history.Records {
		r.RequestId = history.Request.RequestId
		r.Recorded = &timestamppb.Timestamp{Seconds: 103 + int64(n)}
	}
	if err = saveFleetRequestTx(ctx, q, history.Request); err != nil {
		t.Fatal(err)
	}
	if err = appendFleetRecords(
		ctx, q,
		fleet.Append{RequestID: history.Request.RequestId, Records: history.Records}, nil,
	); err != nil {
		t.Fatal(err)
	}
	retained := func() {
		t.Helper()
		row, readErr := q.GetFleetRequest(ctx, history.Request.RequestId)
		if readErr != nil {
			t.Fatal(readErr)
		}
		got, readErr := loadFleetHistory(ctx, q, row)
		if readErr != nil {
			t.Fatal(readErr)
		}
		checkJournalHistory(t, got, history)
		pins, pinErr := (&Store{read: &pool{DB: db, slow: &slowCalls{now: time.Now}}}).ReadFleetPins(
			ctx,
			history.Request.Keys[0],
		)
		if pinErr != nil || !proto.Equal(pins, history.Request.Pins) {
			t.Fatalf("R1 lost pins: %v, %v", pins, pinErr)
		}
	}
	for pass := range 2 {
		if _, err = provider.UpTo(ctx, rulings); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(fresh, schemaObjects(t, db)) {
			t.Fatalf("Up from populated %05d to %05d differs from fresh schema", previous, rulings)
		}
		retained()
		if pass == 0 {
			checkEmptyFleetRelief(t, q)
			checkRulingRevisions(t, q)
			checkAttemptClaims(t, q)
			if _, err = provider.DownTo(ctx, previous); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(prior, schemaObjects(t, db)) {
				t.Fatal("Down changed prior schema")
			}
			retained()
		}
	}
	t.Logf(
		"rulings %05d, populated predecessor %05d: Up/Down/Up matches fresh schema; "+
			"retained R1 request, work pin and %d linked records",
		rulings, previous, len(history.Records),
	)
}

func checkEmptyFleetRelief(t *testing.T, q *sqlcgen.Queries) {
	t.Helper()
	ctx := t.Context()
	queue, err := q.ListFleetQueue(ctx)
	if err != nil || len(queue) != 0 {
		t.Fatalf("expected empty queue: %v %v", queue, err)
	}
	look := sqlcgen.InsertFleetReasonParams{
		ReasonID:   "look",
		Lane:       "distress",
		IncidentID: "pressure",
		RaisedUsec: 10,
		DueUsec:    40,
		Detail:     `{"cause":"oom"}`,
	}
	if err = q.InsertFleetReason(ctx, look); err != nil {
		t.Fatal(err)
	}
	rejectFleetDuplicate(t, "reason_id", q.InsertFleetReason(ctx, look))
	if err = q.InsertFleetSnapshot(
		ctx,
		sqlcgen.InsertFleetSnapshotParams{SnapshotID: "empty", Board: `{}`},
	); err != nil {
		t.Fatal(err)
	}
	decision := sqlcgen.InsertFleetDecisionParams{
		DecisionID: "protect",
		SnapshotID: "empty",
		Actions:    `[{"kind":"hold"}]`,
	}
	if err = q.InsertFleetDecision(ctx, decision); err != nil {
		t.Fatal(err)
	}
	decision.DecisionID = "replay"
	rejectFleetDuplicate(t, "one decision per snapshot", q.InsertFleetDecision(ctx, decision))
	hold := sqlcgen.InsertFleetWardenHoldParams{
		HoldID: "hot", DecisionID: "protect", Scope: `{"fleet":true}`, Reason: "oom", LookID: "look",
	}
	if err = q.InsertFleetWardenHold(ctx, hold); err != nil {
		t.Fatal(err)
	}
	rejectFleetDuplicate(t, "hold_id", q.InsertFleetWardenHold(ctx, hold))
	holds, err := q.ActiveFleetWardenHolds(ctx)
	if err != nil || len(holds) != 1 || holds[0].Scope != hold.Scope || holds[0].LookID != look.ReasonID {
		t.Fatalf("empty fleet lost scoped hold/next look: %v %v", holds, err)
	}
	pending, err := q.PendingFleetReasons(ctx)
	if err != nil || len(pending) != 1 || pending[0].DueUsec != look.DueUsec {
		t.Fatalf("fleet look: %v %v", pending, err)
	}
	t.Log("empty queue retains fleet-wide Warden hold and due distress reason")
}

func checkRulingRevisions(t *testing.T, q *sqlcgen.Queries) {
	t.Helper()
	ctx := t.Context()
	id := sql.NullString{String: "interrupted", Valid: true}
	entry := sqlcgen.InsertFleetQueueEntryParams{RequestID: id.String, State: "waiting", ArrivedUsec: 1}
	if err := q.InsertFleetQueueEntry(ctx, entry); err == nil {
		t.Fatal("queue accepted an entry without pins or diagnostic")
	}
	entry.BoundID = id
	diagnostic := sql.NullString{String: `{"code":"missing-profile"}`, Valid: true}
	entry.Diagnostic = diagnostic
	if err := q.InsertFleetQueueEntry(ctx, entry); err == nil {
		t.Fatal("queue accepted a diagnostic as a bound request")
	}
	entry.Diagnostic = sql.NullString{}
	if err := q.InsertFleetQueueEntry(ctx, entry); err != nil {
		t.Fatal(err)
	}
	rejectFleetDuplicate(t, "one queue entry", q.InsertFleetQueueEntry(ctx, entry))
	entry.RequestID, entry.ArrivedUsec = "invalid", 0
	entry.Diagnostic = diagnostic
	entry.BoundID = sql.NullString{}
	if err := q.InsertFleetQueueEntry(ctx, entry); err != nil {
		t.Fatal(err)
	}
	change := sqlcgen.AdvanceFleetQueueEntryParams{RequestID: id.String, Revision: 1, State: "cancelled"}
	for _, want := range []int64{1, 0} {
		if n, err := q.AdvanceFleetGeneration(ctx, 0); err != nil || n != want {
			t.Fatalf("generation CAS changed %d, want %d: %v", n, want, err)
		}
		if n, err := q.AdvanceFleetQueueEntry(ctx, change); err != nil || n != want {
			t.Fatalf("queue CAS changed %d, want %d: %v", n, want, err)
		}
		change.State = "admitted"
	}
	rows, err := q.ListFleetQueue(ctx)
	if err != nil || len(rows) != 2 || rows[0].BoundID.Valid || rows[0].Diagnostic != entry.Diagnostic ||
		rows[1].Revision != 2 || rows[1].State != "cancelled" {
		t.Fatalf("diagnostic or cancelled revision changed: %v %v", rows, err)
	}
	for _, decision := range []string{"review", "stale"} {
		if err = q.InsertFleetSnapshot(ctx, sqlcgen.InsertFleetSnapshotParams{
			SnapshotID: decision, Generation: 1, Board: `{"waiting":2}`,
		}); err != nil {
			t.Fatal(err)
		}
		if err = q.InsertFleetDecision(ctx, sqlcgen.InsertFleetDecisionParams{
			DecisionID: decision, SnapshotID: decision, Actions: `[{"kind":"defer"}]`,
		}); err != nil {
			t.Fatal(err)
		}
	}
	target := sqlcgen.InsertFleetDecisionTargetParams{
		DecisionID: "review", RequestID: id.String, Revision: 1, Sequence: 4, LatencyUsec: 13,
		RulingID: sql.NullString{String: "allow", Valid: true},
	}
	if err = q.InsertFleetDecisionTarget(ctx, target); err != nil {
		t.Fatal(err)
	}
	target.DecisionID = "stale"
	rejectFleetDuplicate(t, "affected request revision", q.InsertFleetDecisionTarget(ctx, target))
	targets, err := q.ListFleetDecisionTargets(ctx, id.String)
	if err != nil || len(targets) != 1 || targets[0].DecisionID != "review" || targets[0].LatencyUsec != 13 {
		t.Fatalf("immutable target: %v %v", targets, err)
	}
	if err = q.InsertFleetReason(ctx, sqlcgen.InsertFleetReasonParams{
		ReasonID: "new", IncidentID: "demand", Lane: "arrival", Detail: `{"cause":"arrival"}`,
	}); err != nil {
		t.Fatal(err)
	}
	// Missing decision, winning decision, replay.
	for i, want := range []int64{0, 1, 0} {
		by := sql.NullString{String: "review", Valid: i != 0}
		n, ackErr := q.AckFleetReason(ctx, sqlcgen.AckFleetReasonParams{ReasonID: "look", AcknowledgedBy: by})
		if ackErr != nil || n != want {
			t.Fatalf("ack changed %d, want %d: %v", n, want, ackErr)
		}
		n, liftErr := q.LiftFleetWardenHold(ctx, sqlcgen.LiftFleetWardenHoldParams{HoldID: "hot", LiftedBy: by})
		if liftErr != nil || n != want {
			t.Fatalf("lift changed %d, want %d: %v", n, want, liftErr)
		}
	}
	pending, err := q.PendingFleetReasons(ctx)
	if err != nil || len(pending) != 1 || pending[0].ReasonID != "new" {
		t.Fatalf("ack lost concurrent arrival: %v %v", pending, err)
	}
	t.Log("stale generation, request revision, ack and lift rejected; diagnostic without pins and new arrival retained")
}

func checkAttemptClaims(t *testing.T, q *sqlcgen.Queries) {
	t.Helper()
	ctx := t.Context()
	claim := sqlcgen.ClaimFleetAttemptParams{
		AttemptID: "first",
		RequestID: "interrupted",
		ClaimID:   "one",
		Cause:     "stop",
	}
	if err := q.ClaimFleetAttempt(ctx, claim); err != nil {
		t.Fatal(err)
	}
	claim.ClaimID = "other"
	rejectFleetDuplicate(t, "one stop per attempt", q.ClaimFleetAttempt(ctx, claim))
	result := sql.NullString{String: "failed", Valid: true}
	finish := sqlcgen.FinishFleetAttemptParams{AttemptID: "first", ClaimID: "other", ResultID: result}
	if n, err := q.FinishFleetAttempt(ctx, finish); err != nil || n != 0 {
		t.Fatalf("stale stop result changed %d: %v", n, err)
	}
	finish.ClaimID = "one"
	for i, want := range []int64{0, 1, 0} {
		finish.ResultID.Valid = i != 0
		if n, err := q.FinishFleetAttempt(ctx, finish); err != nil || n != want {
			t.Fatalf("finish changed %d, want %d: %v", n, want, err)
		}
	}
	for i, want := range []int64{0, 1, 0} {
		n, err := q.ReofferFleetAttempt(ctx, sqlcgen.ReofferFleetAttemptParams{
			AttemptID: "first", ResultID: result, ReofferedRevision: sql.NullInt64{Int64: 2, Valid: i != 0},
		})
		if err != nil || n != want {
			t.Fatalf("reoffer changed %d, want %d: %v", n, want, err)
		}
	}
	t.Log("attempt fence admits only the winning result and one reoffer")
}
