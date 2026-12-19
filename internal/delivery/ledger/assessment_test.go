package ledger_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/delivery/ledger"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

func connect(t *testing.T, path string) *sql.DB {
	t.Helper()
	db := pgtest.Admin(t, path)
	t.Cleanup(func() { requireOK(t, db.Close()) })
	return db
}

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) (string, *sql.DB, delivery.Observation, delivery.Claim, delivery.Claim) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "controller")
	pgtest.Seed(t, path)
	db := connect(t, path)
	requireOK(t, ledger.Install(t.Context(), db))
	m := delivery.Measurement{Delivery: "greeting", Candidate: "commit-1", Recipe: "run-cli", Inputs: "manifest-1", Sample: "first"}
	obs := delivery.Observation{Measurement: m, Attempt: "run-1", Producer: "engineer", Artifact: "capture-1"}
	text := delivery.Claim{Measurement: m, ID: "text", Agreement: "contract-1", Assertion: "says hello", Target: "main-1"}
	status := text
	status.ID, status.Assertion = "exit", "exits successfully"
	return path, db, obs, text, status
}

func read(t *testing.T, l delivery.Ledger, claim delivery.Claim, rev int64) delivery.Assessment {
	t.Helper()
	a, err := l.Read(t.Context(), claim.Delivery, claim.ID, rev)
	requireOK(t, err)
	if a.Claim != claim || (rev != 0 && rev != a.Revision) {
		t.Fatalf("read wrong claim: %+v", a)
	}
	return a
}

func TestSharedObservation(t *testing.T) {
	ctx := t.Context()
	path, db, obs, text, status := fixture(t)
	l := ledger.New(db)
	requireOK(t, l.Bind(ctx, text, 0))
	requireOK(t, l.Bind(ctx, status, 0))
	requireOK(t, l.Record(ctx, obs))
	requireOK(t, db.Close())

	l = ledger.New(connect(t, path))
	calls := 0
	judge := func(_ context.Context, got delivery.Observation, claims []delivery.Claim) (map[string]delivery.Decision, error) {
		calls++
		if got != obs || len(claims) != 2 {
			t.Fatalf("lost shared evidence: %+v %+v", got, claims)
		}
		return map[string]delivery.Decision{
			text.ID:   {Attempt: obs.Attempt, Reviewer: "reviewer", Verdict: delivery.Refuted, Reason: "stdout was empty"},
			status.ID: {Attempt: obs.Attempt, Reviewer: "reviewer", Verdict: delivery.Supported, Reason: "exit 0"},
		}, nil
	}
	for range 2 {
		requireOK(t, delivery.Review(ctx, l, []delivery.Claim{text, status}, judge))
	}
	if calls != 1 {
		t.Fatalf("got %d review calls, want one", calls)
	}
	requireOK(t, l.Withdraw(ctx, text.Delivery, text.ID, 1, "wrong reference"))
	old := read(t, l, text, 1)
	other := read(t, l, status, 0)
	withdrawn := read(t, l, text, 0)
	if old.Decision == nil || old.Decision.Verdict != delivery.Refuted || other.Decision == nil ||
		other.Decision.Verdict != delivery.Supported || withdrawn.Withdrawn != "wrong reference" || withdrawn.Decision != nil {
		t.Fatalf("withdrawal altered history or sibling: %+v %+v %+v", old, other, withdrawn)
	}
}

func TestMovedTarget(t *testing.T) {
	path, db, obs, text, _ := fixture(t)
	ctx := t.Context()
	l := ledger.New(db)
	requireOK(t, l.Bind(ctx, text, 0))
	requireOK(t, l.Record(ctx, obs))
	next := text
	next.Target = "main-2"
	other := ledger.New(connect(t, path))
	err := delivery.Review(ctx, l, []delivery.Claim{text}, func(ctx context.Context, _ delivery.Observation, _ []delivery.Claim) (map[string]delivery.Decision, error) {
		requireOK(t, other.Bind(ctx, next, 1))
		return map[string]delivery.Decision{text.ID: {Attempt: obs.Attempt, Reviewer: "reviewer", Verdict: delivery.Supported, Reason: "hello"}}, nil
	})
	if !errors.Is(err, delivery.ErrStale) {
		t.Fatalf("target moved during review: %v", err)
	}
	got := read(t, l, next, 0)
	if got.Decision != nil || got.Observation == nil || *got.Observation != obs {
		t.Fatalf("target moved: %+v", got)
	}
	next.Inputs = "manifest-2"
	requireOK(t, l.Bind(ctx, next, 2))
	if changed := read(t, l, next, 0); changed.Observation != nil || changed.Decision != nil {
		t.Fatalf("stale credit: %+v", changed)
	}
}
