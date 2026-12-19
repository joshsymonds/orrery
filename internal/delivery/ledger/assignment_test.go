package ledger_test

import (
	"database/sql"
	"errors"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/delivery/ledger"
)

func pin(previous int64) delivery.Edit {
	return delivery.Edit{Previous: previous, Actor: "planner", Reason: "pin target"}
}

func verdict(obs delivery.Observation, reviewer string, v delivery.Verdict) delivery.Decision {
	return delivery.Decision{
		Attempt:  obs.Attempt,
		Reviewer: reviewer,
		Verdict:  v,
		Reason:   reviewer + " read the capture",
	}
}

// assigned binds a claim with two authors and two independent reviewers, both
// listed out of order, and records its observation.
func assigned(t *testing.T) (string, *sql.DB, *ledger.Ledger, delivery.Observation, delivery.Claim) {
	t.Helper()
	path, db, obs, text, _ := fixture(t)
	text.Authors = []string{"pair", "engineer"}
	text.Reviewers = []string{"second", "reviewer"}
	l := ledger.New(db)
	requireOK(t, l.Bind(t.Context(), text, pin(0)))
	requireOK(t, l.Start(t.Context(), text, 1, owner(obs)))
	requireOK(t, l.Record(t.Context(), obs))
	return path, db, l, obs, text
}

func countFindings(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	requireOK(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM delivery.decisions").Scan(&n))
	return n
}

func TestAssignmentRefusedAtBind(t *testing.T) {
	ctx := t.Context()
	_, db, _, text, _ := fixture(t)
	l := ledger.New(db)
	for name, alter := range map[string]func(*delivery.Claim){
		"no authors":        func(c *delivery.Claim) { c.Authors = nil },
		"no reviewers":      func(c *delivery.Claim) { c.Reviewers = []string{} },
		"blank author":      func(c *delivery.Claim) { c.Authors = []string{"engineer", " "} },
		"padded reviewer":   func(c *delivery.Claim) { c.Reviewers = []string{"reviewer "} },
		"repeated reviewer": func(c *delivery.Claim) { c.Reviewers = []string{"reviewer", "reviewer"} },
		"author reviews":    func(c *delivery.Claim) { c.Reviewers = []string{"reviewer", "engineer"} },
	} {
		c := text.Clone()
		alter(&c)
		if err := l.Bind(ctx, c, pin(0)); !errors.Is(err, delivery.ErrInvalid) {
			t.Errorf("%s: got %v, want ErrInvalid", name, err)
		}
	}
	if _, err := l.Read(ctx, text.Delivery, text.ID, 0); !errors.Is(err, delivery.ErrMissing) {
		t.Fatalf("refused assignment was stored: %v", err)
	}
}

func TestAssignmentIsASet(t *testing.T) {
	ctx := t.Context()
	_, _, l, _, text := assigned(t)
	reordered := text.Clone()
	slices.Reverse(reordered.Authors)
	slices.Reverse(reordered.Reviewers)
	a := read(t, l, reordered, 0)
	if !a.Claim.Equal(reordered) {
		t.Fatalf("lost assignment: %+v", a.Claim)
	}
	if err := l.Bind(ctx, reordered, pin(1)); !errors.Is(err, delivery.ErrStale) {
		t.Fatalf("reordering the assignment was taken as a change: %v", err)
	}
	requireOK(t, l.Bind(ctx, reordered, pin(0)))
	widened := text.Clone()
	widened.Reviewers = append(widened.Reviewers, "third")
	requireOK(t, l.Bind(ctx, widened, pin(1)))
	if a = read(t, l, widened, 0); a.Revision != 2 || a.DecisionRevision != 2 || len(a.Decisions) != 0 {
		t.Fatalf("changed assignment: %+v", a)
	}
}

func TestIndependentReviewersDisagree(t *testing.T) {
	ctx := t.Context()
	_, db, l, obs, text := assigned(t)
	decide := func(d delivery.Decision) error { return l.Decide(ctx, text.Delivery, text.ID, 1, d) }
	for name, d := range map[string]delivery.Decision{
		"author":            verdict(obs, "pair", delivery.Supported),
		"unassigned":        verdict(obs, "stranger", delivery.Supported),
		"padded reviewer":   verdict(obs, " second", delivery.Supported),
		"uncited attempt":   {Attempt: "run-0", Reviewer: "second", Verdict: delivery.Refuted, Reason: "stale"},
		"unknown verdict":   {Attempt: obs.Attempt, Reviewer: "second", Verdict: "approved", Reason: "ok"},
		"no reason":         {Attempt: obs.Attempt, Reviewer: "second", Verdict: delivery.Refuted, Reason: " "},
		"no reviewer named": {Attempt: obs.Attempt, Verdict: delivery.Refuted, Reason: "nobody"},
	} {
		if err := decide(d); !errors.Is(err, delivery.ErrInvalid) {
			t.Errorf("%s: got %v, want ErrInvalid", name, err)
		}
	}
	supported := verdict(obs, "reviewer", delivery.Supported)
	refuted := verdict(obs, "second", delivery.Refuted)
	for _, d := range []delivery.Decision{supported, refuted, supported, refuted} {
		requireOK(t, decide(d))
	}
	changed := refuted
	changed.Verdict = delivery.Supported
	if err := decide(changed); !errors.Is(err, delivery.ErrStale) {
		t.Fatalf("finding replaced: %v", err)
	}
	a := read(t, l, text, 0)
	if len(a.Decisions) != 2 || a.DecisionRevision != 1 ||
		a.Decisions["reviewer"].Decision != supported || a.Decisions["second"].Decision != refuted ||
		a.Decisions["reviewer"].DecidedAt.IsZero() || a.Decisions["second"].DecidedAt.IsZero() {
		t.Fatalf("findings lost: %+v", a)
	}
	if n := countFindings(t, db); n != 2 {
		t.Fatalf("stored %d findings, want 2", n)
	}
}

func TestConcurrentReviewers(t *testing.T) {
	ctx := t.Context()
	path, db, l, obs, text := assigned(t)
	peer := ledger.New(connect(t, path))
	writes := []struct {
		via      *ledger.Ledger
		decision delivery.Decision
	}{
		{l, verdict(obs, "reviewer", delivery.Supported)},
		{peer, verdict(obs, "reviewer", delivery.Refuted)},
		{l, verdict(obs, "second", delivery.Contradictory)},
		{peer, verdict(obs, "second", delivery.Contradictory)},
	}
	start := make(chan struct{})
	results := make([]chan error, len(writes))
	for i, w := range writes {
		results[i] = make(chan error, 1)
		go func() {
			<-start
			results[i] <- w.via.Decide(ctx, text.Delivery, text.ID, 1, w.decision)
		}()
	}
	close(start)
	errs := make([]error, len(writes))
	for i := range writes {
		errs[i] = <-results[i]
	}
	requireOK(t, errs[2])
	requireOK(t, errs[3])
	winner := 0
	switch {
	case errs[0] == nil && errors.Is(errs[1], delivery.ErrStale):
	case errs[1] == nil && errors.Is(errs[0], delivery.ErrStale):
		winner = 1
	default:
		t.Fatalf("one reviewer's competing findings need one winner and one stale result: %v, %v", errs[0], errs[1])
	}
	a := read(t, l, text, 0)
	if a.Decisions["reviewer"].Decision != writes[winner].decision ||
		a.Decisions["second"].Decision != writes[2].decision || countFindings(t, db) != 2 {
		t.Fatalf("concurrent findings: %+v", a.Decisions)
	}
}

// Dropping a coauthor on a sibling or a later revision cannot make them
// independent. The roster belongs to the candidate, across measurements.
func TestCandidateAuthors(t *testing.T) {
	ctx := t.Context()
	path, _, l, _, c := assigned(t)
	peer := ledger.New(connect(t, path))
	other := c.Clone()
	other.Authors = []string{"engineer"}
	other.Reviewers = []string{"pair"}
	other.Sample = "later"
	if err := l.Bind(ctx, other, pin(1)); err == nil {
		t.Error("dropped a coauthor on rebind")
	}
	other.ID = "sibling"
	if err := peer.Bind(ctx, other, pin(0)); err == nil {
		t.Error("coauthor can review a sibling")
	}
	other.Candidate = "another"
	requireOK(t, peer.Bind(ctx, other, pin(0)))
}
