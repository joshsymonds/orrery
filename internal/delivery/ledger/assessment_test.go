package ledger_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/delivery/ledger"
	"github.com/joshsymonds/orrery/internal/delivery/ledger/ledgertest"
	"github.com/joshsymonds/orrery/internal/journeys/project"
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
	path, db := ledgertest.New(t)
	m := delivery.Measurement{
		Delivery:  "greeting",
		Candidate: "commit-1",
		Recipe:    "run-cli",
		Inputs:    "manifest-1",
		Sample:    "first",
	}
	obs := delivery.Observation{
		Measurement: m,
		Attempt:     "run-1",
		Producer:    "engineer",
		Artifact:    delivery.Digest("capture-1"),
	}
	text := delivery.Claim{
		Authors: []string{"engineer"}, Reviewers: []string{"reviewer"},
		Measurement: m,
		ID:          "text",
		Agreement:   "contract-1",
		Assertion:   "says hello",
		Target:      "main-1",
	}
	status := text
	status.ID, status.Assertion = "exit", "exits successfully"
	return path, db, obs, text, status
}

func read(t *testing.T, l delivery.Ledger, claim delivery.Claim, rev int64) delivery.Assessment {
	t.Helper()
	a, err := l.Read(t.Context(), claim.Delivery, claim.ID, rev)
	requireOK(t, err)
	if !a.Claim.Equal(claim) || (rev != 0 && rev != a.Revision) {
		t.Fatalf("read wrong claim: %+v", a)
	}
	return a
}

// Capture the actual greeting program's base output and exit status. Only the
// reviewer is scripted. Its verdicts are conditional on reading the capture.
func runGreeting(ctx context.Context, t *testing.T, obs delivery.Observation, path string) delivery.Observation {
	t.Helper()
	dir := t.TempDir()
	files := project.Files()
	for _, name := range []string{"main.go", "greeting.go", "go.mod"} {
		requireOK(t, os.WriteFile(filepath.Join(dir, name), []byte(files[name]), 0600))
	}
	cmd := exec.CommandContext(ctx, "go", "run", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local")
	output, err := cmd.Output()
	requireOK(t, err)
	obs.Artifact = delivery.Digest("exit 0\n" + string(output))
	requireOK(t, os.WriteFile(path, append([]byte("exit 0\n"), output...), 0600))
	return obs
}

func TestSharedObservation(t *testing.T) {
	ctx := t.Context()
	path, db, obs, text, status := fixture(t)
	l := ledger.New(db)
	requireOK(t, l.Bind(ctx, text, delivery.Edit{Previous: 0, Actor: "planner", Reason: "pin target"}))
	requireOK(t, l.Bind(ctx, status, delivery.Edit{Previous: 0, Actor: "planner", Reason: "pin target"}))
	capturePath := filepath.Join(t.TempDir(), "capture")
	launches := 0
	capture := func(ctx context.Context, _ delivery.Measurement) (delivery.Observation, error) {
		launches++
		obs = runGreeting(ctx, t, obs, capturePath)
		return obs, nil
	}
	requireOK(t, delivery.Collect(ctx, retained{l, capturePath, obs.Attempt}, text, owner(obs), capture))
	requireOK(t, db.Close())

	l = ledger.New(connect(t, path))
	requireOK(t, delivery.Collect(ctx, retained{l, capturePath, obs.Attempt}, status, owner(obs), capture))
	calls := 0
	judge := func(_ context.Context, got delivery.Capture, claims []delivery.Claim) (map[string]delivery.Decision, error) {
		calls++
		if got.Observation != obs || len(claims) != 2 {
			t.Fatalf("lost shared evidence: %+v %+v", got, claims)
		}
		artifact := got.Content
		if artifact != "exit 0\nbefore\n" {
			t.Fatalf("unexpected capture %q", artifact)
		}
		return map[string]delivery.Decision{
			text.ID: {
				Attempt:  obs.Attempt,
				Reviewer: "reviewer",
				Verdict:  delivery.Refuted,
				Reason:   "stdout was before",
			},
			status.ID: {Attempt: obs.Attempt, Reviewer: "reviewer", Verdict: delivery.Supported, Reason: "exit 0"},
		}, nil
	}
	for range 2 {
		requireOK(
			t,
			delivery.Review(
				ctx,
				retained{l, capturePath, obs.Attempt},
				"reviewer",
				[]delivery.Claim{text, status},
				judge,
			),
		)
	}
	if calls != 1 || launches != 1 {
		t.Fatalf("got %d review calls and %d launches, want one each", calls, launches)
	}
	requireOK(
		t,
		l.Withdraw(ctx, text.Delivery, text.ID, delivery.Edit{Previous: 1, Actor: "owner", Reason: "wrong reference"}),
	)
	old := read(t, l, text, 1)
	other := read(t, l, status, 0)
	withdrawn := read(t, l, text, 0)
	if old.ObservedAt == nil || old.Decisions["reviewer"].DecidedAt.IsZero() || old.ChangedAt.IsZero() ||
		old.ChangedBy != "planner" {
		t.Fatalf("missing provenance: %+v", old)
	}
	if len(old.Decisions) == 0 || old.Decisions["reviewer"].Verdict != delivery.Refuted || len(other.Decisions) == 0 ||
		other.Decisions["reviewer"].Verdict != delivery.Supported || !withdrawn.Withdrawn || withdrawn.Reason != "wrong reference" || withdrawn.ChangedBy != "owner" || len(withdrawn.Decisions) != 0 {
		t.Fatalf("withdrawal altered history or sibling: %+v %+v %+v", old, other, withdrawn)
	}
}

func TestMovedTarget(t *testing.T) {
	path, db, obs, text, _ := fixture(t)
	ctx := t.Context()
	l := ledger.New(db)
	requireOK(t, l.Bind(ctx, text, delivery.Edit{Previous: 0, Actor: "planner", Reason: "pin target"}))
	requireOK(t, l.Start(ctx, text, 1, owner(obs)))
	requireOK(t, l.Record(ctx, obs))
	next := text
	next.Target = "main-2"
	other := ledger.New(connect(t, path))
	err := delivery.Review(
		ctx,
		labelCapture{l},
		"reviewer",
		[]delivery.Claim{text},
		func(ctx context.Context, _ delivery.Capture, _ []delivery.Claim) (map[string]delivery.Decision, error) {
			requireOK(t, other.Bind(ctx, next, delivery.Edit{Previous: 1, Actor: "planner", Reason: "pin target"}))
			return map[string]delivery.Decision{
				text.ID: {Attempt: obs.Attempt, Reviewer: "reviewer", Verdict: delivery.Supported, Reason: "hello"},
			}, nil
		},
	)
	if !errors.Is(err, delivery.ErrStale) {
		t.Fatalf("target moved during review: %v", err)
	}
	got := read(t, l, next, 0)
	if len(got.Decisions) != 0 || got.Observation == nil || *got.Observation != obs {
		t.Fatalf("target moved: %+v", got)
	}
	next.Inputs = "manifest-2"
	requireOK(t, l.Bind(ctx, next, delivery.Edit{Previous: 2, Actor: "planner", Reason: "pin target"}))
	if changed := read(t, l, next, 0); changed.Observation != nil || len(changed.Decisions) != 0 {
		t.Fatalf("stale credit: %+v", changed)
	}
}
