//go:build measure && orrery_private_delivery

package store

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

// TestMeasureDeliveryAttention reports the work inside the dispatch queries
// separately from the store calls. Planner choices are diagnostics.
func TestMeasureDeliveryAttention(t *testing.T) {
	requireOrdinary(t)
	ctx := t.Context()
	s := graphStore(t)
	installDeliveryPin(t, s, graphFirstID, "fulfillment")
	shipDelivery(t, s)
	id, err := s.FulfillmentAssessments(ctx, currentGraph(t, s), steerTellAt())
	if err != nil || id == "" {
		t.Fatalf("assessment wake %q: %v", id, err)
	}
	addMarkedDeliveries(t, s, 1024)
	path := fixturePath(s)
	db := pgtest.Admin(t, path)
	defer db.Close()
	if _, err = db.ExecContext(ctx, `ANALYZE delivery_attention, delivery_agreements, caller_events,
		designs, design_conversations, design_log, sessions`); err != nil {
		t.Fatal(err)
	}

	trace := new(statementTrace)
	observed, err := Open(ctx, path, WithCallObserver(trace))
	if err != nil {
		t.Fatal(err)
	}
	defer observed.Close()
	texts := sqlcQueryTexts(t)
	addQueryTexts(t, texts, "sqlcgen/delivery_attention.sql.go")
	report := func(name string, args ...any) {
		t.Helper()
		rows, readErr := observed.read.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, TIMING OFF) "+texts[name], args...)
		if readErr != nil {
			t.Fatal(readErr)
		}
		defer rows.Close()
		for rows.Next() {
			var line string
			if scanErr := rows.Scan(&line); scanErr != nil {
				t.Fatal(scanErr)
			}
			t.Log(name, line)
		}
		if readErr = rows.Err(); readErr != nil {
			t.Fatal(readErr)
		}
	}
	report("ListDeliveryAttention")
	report("ListOwedDesignLines")
	trace.calls = nil
	requireDirectorWake(t, observed, "writer", "context=assessment")
	trace.report(t, "dispatch")
	turnEnded(t, observed, "writer")
	trace.report(t, "unserved")
	if err = s.MarkCallerEvent(ctx, id, "writer", steerTellAt()); err != nil {
		t.Fatal(err)
	}
	report("ListConsumedDeliveryWakes", "writer")
	trace.calls = nil
	turnEnded(t, observed, "writer")
	trace.report(t, "served")
	if got := requireDirectorWake(t, s, "writer", "context=assessment"); got.ID == id {
		t.Fatal("served assessment was not raised again")
	}
}
