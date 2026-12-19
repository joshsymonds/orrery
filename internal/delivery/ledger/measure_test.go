//go:build measure

package ledger

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/delivery/ledger/ledgertest"
)

// TestMeasureAssessment reports the work of the actual current-claim query.
// Keep the planner's timing and choice of scan out of correctness assertions.
func TestMeasureAssessment(t *testing.T) {
	ctx := t.Context()
	_, db := ledgertest.New(t)
	l := New(db)
	m := delivery.Measurement{
		Delivery:  "experiment",
		Candidate: "candidate",
		Recipe:    "cli",
		Inputs:    "manifest",
		Sample:    "sample",
	}
	c := delivery.Claim{
		Authors: []string{"engineer"}, Reviewers: []string{"reviewer", "second"},
		Measurement: m,
		ID:          "current",
		Agreement:   "agreement",
		Assertion:   "prints hello",
		Target:      "target",
	}
	add := func(c delivery.Claim, previous int64) {
		t.Helper()
		attempt := "run-" + c.Inputs
		if err := l.Bind(
			ctx,
			c,
			delivery.Edit{Previous: previous, Actor: "planner", Reason: "pin target"},
		); err != nil {
			t.Fatal(err)
		}
		if err := l.Start(ctx, c, previous+1, delivery.Attempt{ID: attempt, Producer: "writer"}); err != nil {
			t.Fatal(err)
		}
		if err := l.Record(ctx, delivery.Observation{
			Measurement: c.Measurement, Attempt: attempt, Producer: "writer", Artifact: delivery.Digest("capture"),
		}); err != nil {
			t.Fatal(err)
		}
		for _, reviewer := range c.Reviewers {
			if err := l.Decide(ctx, c.Delivery, c.ID, previous+1, delivery.Decision{
				Attempt: attempt, Reviewer: reviewer, Verdict: delivery.Supported, Reason: "prints hello",
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	add(c, 0)
	reportRead(ctx, t, db, c)
	other := c
	other.ID = "unrelated"
	for i := range 1024 {
		other.Inputs = fmt.Sprintf("manifest-%d", i)
		other.Candidate = fmt.Sprintf("candidate-%d", i)
		add(other, int64(i))
	}
	reportRead(ctx, t, db, c)
}

func reportRead(ctx context.Context, t *testing.T, db *sql.DB, c delivery.Claim) {
	t.Helper()
	if _, err := db.ExecContext(
		ctx,
		"ANALYZE delivery.attempts, delivery.candidates, delivery.claims, delivery.observations, delivery.decisions",
	); err != nil {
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
