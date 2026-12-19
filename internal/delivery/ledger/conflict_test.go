package ledger_test

import (
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/delivery/ledger"
)

func TestImmutableEvidence(t *testing.T) {
	ctx := t.Context()
	_, db, obs, text, _ := fixture(t)
	l := ledger.New(db)
	requireOK(t, l.Bind(ctx, text, 0))
	requireOK(t, l.Record(ctx, obs))
	requireOK(t, l.Record(ctx, obs))
	forged := obs
	forged.Artifact = "rewritten"
	if err := l.Record(ctx, forged); err == nil {
		t.Fatal("accepted replacement artifact")
	}

	issue := delivery.Decision{
		Attempt:  obs.Attempt,
		Reviewer: "reviewer",
		Verdict:  delivery.Refuted,
		Reason:   "mismatch",
	}
	decide := func(d delivery.Decision) error { return l.Decide(ctx, text.Delivery, text.ID, 1, d) }
	wrong := issue
	wrong.Attempt = "unrelated"
	if err := decide(wrong); err == nil {
		t.Fatal("accepted unrelated attempt")
	}
	wrong = issue
	wrong.Reviewer = obs.Producer
	if err := decide(wrong); err == nil {
		t.Fatal("producer supplied independent review")
	}
	wrong.Reviewer = " " + obs.Producer
	if err := decide(wrong); err == nil {
		t.Fatal("padded producer identity accepted")
	}
	requireOK(t, decide(issue))
	requireOK(t, decide(issue))
	wrong = issue
	wrong.Verdict = delivery.Supported
	if err := decide(wrong); err == nil {
		t.Fatal("verdict overwritten without revising the claim")
	}
	got := read(t, l, text, 1)
	if got.Observation == nil || *got.Observation != obs || got.Decision == nil || *got.Decision != issue {
		t.Fatalf("evidence lost after conflicting writes: %+v", got)
	}
}

func TestMeasurementBoundary(t *testing.T) {
	ctx := t.Context()
	_, db, obs, text, _ := fixture(t)
	l := ledger.New(db)
	requireOK(t, l.Bind(ctx, text, 0))
	requireOK(t, l.Record(ctx, obs))
	for id, alter := range map[string]func(*delivery.Measurement){
		"candidate": func(m *delivery.Measurement) { m.Candidate = "other" },
		"recipe":    func(m *delivery.Measurement) { m.Recipe = "other" },
		"sample":    func(m *delivery.Measurement) { m.Sample = "independent" },
		"delivery":  func(m *delivery.Measurement) { m.Delivery = "other" },
	} {
		changed := text
		changed.ID = id
		alter(&changed.Measurement)
		requireOK(t, l.Bind(ctx, changed, 0))
		if a := read(t, l, changed, 0); a.Observation != nil || a.Decision != nil {
			t.Errorf("shared across %s", id)
		}
	}
	text.Inputs = " "
	if err := l.Bind(ctx, text, 1); err == nil {
		t.Fatal("accepted unknown measurement inputs")
	}
}

func TestCompetingClaimChanges(t *testing.T) {
	path, db, obs, text, _ := fixture(t)
	ctx := t.Context()
	one, two := ledger.New(db), ledger.New(connect(t, path))
	requireOK(t, one.Bind(ctx, text, 0))
	requireOK(t, one.Record(ctx, obs))
	start := make(chan struct{})
	results := make(chan error, 2)
	for target, l := range map[string]delivery.Ledger{"main-2": one, "main-3": two} {
		go func() {
			next := text
			next.Target = target
			<-start
			results <- l.Bind(ctx, next, 1)
		}()
	}
	close(start)
	a, b := <-results, <-results
	if b == nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, delivery.ErrStale) {
		t.Fatalf("competing claims need one winner and one stale result: %v, %v", a, b)
	}
	// Returning to the same target does not restore a superseded reviewer's authority.
	requireOK(t, two.Bind(ctx, text, 2))
	d := delivery.Decision{Attempt: obs.Attempt, Reviewer: "reviewer", Verdict: delivery.Supported, Reason: "matched"}
	if err := one.Decide(ctx, text.Delivery, text.ID, 1, d); !errors.Is(err, delivery.ErrStale) {
		t.Fatalf("revived the original review: %v", err)
	}
	if a := read(t, two, text, 0); a.Revision != 3 || a.Decision != nil {
		t.Fatalf("unexpected revision: %+v", a)
	}
}
