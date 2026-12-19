//go:build measure

package ledger

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

// TestMeasureAssessment reports the work of the actual current-claim query.
// Keep the planner's timing and choice of scan out of correctness assertions.
func TestMeasureAssessment(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "controller")
	pgtest.Seed(t, path)
	db := pgtest.Admin(t, path)
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := Install(ctx, db); err != nil {
		t.Fatal(err)
	}
	l := New(db)
	m := delivery.Measurement{
		Delivery:  "experiment",
		Candidate: "candidate",
		Recipe:    "cli",
		Inputs:    "manifest",
		Sample:    "sample",
	}
	c := delivery.Claim{
		Author:      "engineer",
		Measurement: m,
		ID:          "current",
		Agreement:   "agreement",
		Assertion:   "prints hello",
		Target:      "target",
	}
	if err := l.Bind(ctx, c, delivery.Edit{Previous: 0, Actor: "planner", Reason: "pin target"}); err != nil {
		t.Fatal(err)
	}
	if err := l.Record(
		ctx,
		delivery.Observation{Measurement: m, Attempt: "first", Producer: "writer", Artifact: "capture"},
	); err != nil {
		t.Fatal(err)
	}
	reportRead(ctx, t, db, c)
	other := c
	other.ID = "unrelated"
	for i := range 1024 {
		other.Target = fmt.Sprintf("target-%d", i)
		if err := l.Bind(
			ctx,
			other,
			delivery.Edit{Previous: int64(i), Actor: "planner", Reason: "pin target"},
		); err != nil {
			t.Fatal(err)
		}
	}
	reportRead(ctx, t, db, c)
}

func reportRead(ctx context.Context, t *testing.T, db *sql.DB, c delivery.Claim) {
	t.Helper()
	if _, err := db.ExecContext(ctx, "ANALYZE delivery.claims"); err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(
		ctx,
		"EXPLAIN (ANALYZE, BUFFERS, TIMING OFF) "+readAssessment,
		c.Delivery,
		c.ID,
		int64(math.MaxInt64),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	for rows.Next() {
		var line string
		if scanErr := rows.Scan(&line); scanErr != nil {
			t.Fatal(scanErr)
		}
		t.Log(line)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
}
