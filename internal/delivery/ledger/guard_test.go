package ledger_test

import (
	"database/sql"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/store/postgres"
)

const (
	insertFinding = `INSERT INTO delivery.decisions (delivery, id, revision, reviewer, attempt, verdict, reason)
		VALUES ($1, $2, $3, $4, $5, 'supported', 'read the capture')`
	insertClaim = `INSERT INTO delivery.claims (delivery, id, revision, decision_revision, candidate, recipe,
		inputs, sample, agreement, assertion, target, reviewers, actor, reason, withdrawn)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::text[], 'shipper', 'moved', false)`
)

// claimRow lists the insertClaim arguments with the assignment in canonical order.
func claimRow(revision, decisionRevision int64, c delivery.Claim) []any {
	return []any{
		c.Delivery, c.ID, revision, decisionRevision, c.Candidate, c.Recipe, c.Inputs, c.Sample, c.Agreement,
		c.Assertion, c.Target, slices.Sorted(slices.Values(c.Reviewers)),
	}
}

// TestDatabaseGuards writes through the store's guarded writer but around the
// ledger's own checks. Each refusal has an accepted counterpart.
func TestDatabaseGuards(t *testing.T) {
	ctx := t.Context()
	_, db, l, obs, text := assigned(t)
	write := func(query string, args ...any) error {
		_, err := postgres.Writer{Pool: db}.Write(ctx, nil, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, query, args...)
			return err
		})
		return err
	}
	refuse := func(what, query string, args ...any) {
		t.Helper()
		if err := write(query, args...); err == nil {
			t.Errorf("database accepted %s", what)
		}
	}
	other := obs
	other.Sample, other.Attempt = "independent", "run-2"
	separate := text.Clone()
	separate.ID, separate.Sample = "another", other.Sample
	requireOK(t, l.Bind(ctx, separate, pin(0)))
	requireOK(t, l.Start(ctx, separate, 1, owner(other)))
	requireOK(t, l.Record(ctx, other))
	finding := func(revision int64, reviewer, attempt string) []any {
		return []any{text.Delivery, text.ID, revision, reviewer, attempt}
	}
	refuse("a finding by an unassigned reviewer", insertFinding, finding(1, "stranger", obs.Attempt)...)
	refuse("a finding by an author", insertFinding, finding(1, "engineer", obs.Attempt)...)
	refuse("a finding citing another measurement", insertFinding, finding(1, "reviewer", other.Attempt)...)
	requireOK(t, write(insertFinding, finding(1, "reviewer", obs.Attempt)...))
	refuse("a second finding by one reviewer", insertFinding, finding(1, "reviewer", obs.Attempt)...)

	moved := text.Clone()
	moved.Target = "main-2"
	refuse("a carry missing a reviewer's finding", insertClaim, claimRow(2, 1, moved)...)
	requireOK(t, write(insertFinding, finding(1, "second", obs.Attempt)...))
	remeasured := moved.Clone()
	remeasured.Inputs = "manifest-2"
	refuse("a carry that changes the measurement", insertClaim, claimRow(2, 1, remeasured)...)
	reassigned := moved.Clone()
	reassigned.Reviewers = []string{"reviewer", "third"}
	refuse("a carry that changes the assignment", insertClaim, claimRow(2, 1, reassigned)...)
	refuse("a carry that keeps the target", insertClaim, claimRow(2, 1, text)...)
	refuse("a revision that skips one", insertClaim, claimRow(3, 3, moved)...)
	overlap := moved.Clone()
	overlap.Reviewers = []string{"engineer", "reviewer"}
	refuse("an author assigned to review", insertClaim, claimRow(2, 2, overlap)...)
	unordered := claimRow(2, 2, moved)
	unordered[11] = []string{"second", "reviewer"}
	refuse("an unordered assignment", insertClaim, unordered...)
	padded := claimRow(2, 2, moved)
	padded[11] = []string{"reviewer", "second "}
	refuse("a padded reviewer", insertClaim, padded...)
	repeated := claimRow(2, 2, moved)
	repeated[11] = []string{"reviewer", "reviewer"}
	refuse("a repeated reviewer", insertClaim, repeated...)
	empty := claimRow(2, 2, moved)
	empty[11] = []string{}
	refuse("a claim without reviewers", insertClaim, empty...)
	requireOK(t, write(insertClaim, claimRow(2, 1, moved)...))

	refuse("a finding on a carried revision", insertFinding, finding(2, "reviewer", obs.Attempt)...)
	refuse("a changed finding", `UPDATE delivery.decisions SET verdict = 'refuted'`)
	refuse("a removed finding", `DELETE FROM delivery.decisions`)
	refuse("a changed claim", `UPDATE delivery.claims SET target = 'elsewhere'`)
	refuse("a changed observation", `UPDATE delivery.observations SET artifact = repeat('a',64)`)
	refuse("emptied evidence", `TRUNCATE delivery.decisions`)

	a := read(t, l, moved, 0)
	if a.Revision != 2 || a.DecisionRevision != 1 || len(a.Decisions) != 2 || countFindings(t, db) != 2 {
		t.Fatalf("guarded ledger: %+v", a)
	}
}
