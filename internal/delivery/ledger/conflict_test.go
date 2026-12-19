package ledger_test

import (
	"context"
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/delivery/ledger"
)

func TestImmutableEvidence(t *testing.T) {
	ctx := t.Context()
	_, db, obs, text, _ := fixture(t)
	l := ledger.New(db)
	requireOK(t, l.Bind(ctx, text, delivery.Edit{Previous: 0, Actor: "planner", Reason: "pin target"}))
	invalid := obs
	invalid.Artifact = "unverified-path"
	if err := l.Record(ctx, invalid); !errors.Is(err, delivery.ErrInvalid) {
		t.Fatalf("accepted a path as a capture digest: %v", err)
	}
	requireOK(t, l.Start(ctx, text, 1, owner(obs)))
	requireOK(t, l.Record(ctx, obs))
	requireOK(t, l.Record(ctx, obs))
	forged := obs
	forged.Artifact = delivery.Digest("rewritten")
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
	if got.Observation == nil || *got.Observation != obs || len(got.Decisions) == 0 ||
		got.Decisions["reviewer"].Decision != issue {
		t.Fatalf("evidence lost after conflicting writes: %+v", got)
	}
}

func TestMeasurementBoundary(t *testing.T) {
	ctx := t.Context()
	_, db, obs, text, _ := fixture(t)
	l := ledger.New(db)
	requireOK(t, l.Bind(ctx, text, delivery.Edit{Previous: 0, Actor: "planner", Reason: "pin target"}))
	requireOK(t, l.Start(ctx, text, 1, owner(obs)))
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
		requireOK(t, l.Bind(ctx, changed, delivery.Edit{Previous: 0, Actor: "planner", Reason: "pin target"}))
		if a := read(t, l, changed, 0); a.Observation != nil || len(a.Decisions) != 0 {
			t.Errorf("shared across %s", id)
		}
	}
	text.Inputs = " "
	if err := l.Bind(ctx, text, delivery.Edit{Previous: 1, Actor: "planner", Reason: "pin target"}); err == nil {
		t.Fatal("accepted unknown measurement inputs")
	}
}

func TestCompetingClaimChanges(t *testing.T) {
	path, db, obs, text, _ := fixture(t)
	ctx := t.Context()
	one, two := ledger.New(db), ledger.New(connect(t, path))
	requireOK(t, one.Bind(ctx, text, delivery.Edit{Previous: 0, Actor: "planner", Reason: "pin target"}))
	requireOK(t, one.Start(ctx, text, 1, owner(obs)))
	requireOK(t, one.Record(ctx, obs))
	start := make(chan struct{})
	results := make(chan error, 2)
	for target, l := range map[string]delivery.Ledger{"main-2": one, "main-3": two} {
		go func() {
			next := text
			next.Target = target
			<-start
			results <- l.Bind(ctx, next, delivery.Edit{Previous: 1, Actor: "planner", Reason: "pin target"})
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
	requireOK(t, two.Bind(ctx, text, delivery.Edit{Previous: 2, Actor: "planner", Reason: "pin target"}))
	d := delivery.Decision{Attempt: obs.Attempt, Reviewer: "reviewer", Verdict: delivery.Supported, Reason: "matched"}
	if err := one.Decide(ctx, text.Delivery, text.ID, 1, d); !errors.Is(err, delivery.ErrStale) {
		t.Fatalf("revived the original review: %v", err)
	}
	if a := read(t, two, text, 0); a.Revision != 3 || len(a.Decisions) != 0 {
		t.Fatalf("unexpected revision: %+v", a)
	}
}

func TestAuthorship(t *testing.T) {
	ctx := t.Context()
	_, db, obs, text, _ := fixture(t)
	l := ledger.New(db)
	requireOK(t, l.Bind(ctx, text, delivery.Edit{Previous: 0, Actor: "planner", Reason: "pin target"}))
	obs.Producer = "reviewer"
	requireOK(t, l.Start(ctx, text, 1, owner(obs)))
	requireOK(t, l.Record(ctx, obs))
	d := delivery.Decision{Attempt: obs.Attempt, Reviewer: "engineer", Verdict: delivery.Supported, Reason: "exit 0"}
	if err := l.Decide(ctx, text.Delivery, text.ID, 1, d); err == nil {
		t.Error("writer approved candidate using reviewer evidence")
	}
	d.Reviewer = "reviewer"
	requireOK(t, l.Decide(ctx, text.Delivery, text.ID, 1, d))
}

func TestRebind(t *testing.T) {
	ctx := t.Context()
	_, db, obs, text, _ := fixture(t)
	l := ledger.New(db)
	requireOK(t, l.Bind(ctx, text, delivery.Edit{Previous: 0, Actor: "planner", Reason: "pin target"}))
	requireOK(t, l.Start(ctx, text, 1, owner(obs)))
	requireOK(t, l.Record(ctx, obs))
	d := delivery.Decision{Attempt: obs.Attempt, Reviewer: "reviewer", Verdict: delivery.Refuted, Reason: "mismatch"}
	requireOK(t, l.Decide(ctx, text.Delivery, text.ID, 1, d))
	if err := l.Bind(ctx, text, delivery.Edit{Previous: 1, Actor: "planner", Reason: "pin target"}); err == nil {
		t.Error("identical rebind hid a refutation")
	}
	a := read(t, l, text, 0)
	if a.Revision != 1 || len(a.Decisions) == 0 || a.Decisions["reviewer"].Decision != d {
		t.Fatalf("lost verdict %+v", a)
	}
}

func TestConcurrentCapture(t *testing.T) {
	ctx := t.Context()
	path, db, obs, text, sibling := fixture(t)
	l := labelCapture{ledger.New(db)}
	peer := labelCapture{ledger.New(connect(t, path))}
	requireOK(t, l.Bind(ctx, text, pin(0)))
	requireOK(t, peer.Bind(ctx, sibling, pin(0)))
	other := obs
	other.Attempt = "competing"
	other.Artifact = delivery.Digest("failed")
	measure := func(ctx context.Context, _ delivery.Measurement) (delivery.Observation, error) {
		err := delivery.Collect(ctx, peer, sibling, owner(other),
			func(context.Context, delivery.Measurement) (delivery.Observation, error) {
				t.Fatal("competing command launched")
				return other, nil
			})
		if !errors.Is(err, delivery.ErrStarted) {
			t.Fatalf("competing collection: %v", err)
		}
		return obs, nil
	}
	requireOK(t, delivery.Collect(ctx, l, text, owner(obs), measure))
	if err := peer.Record(ctx, other); !errors.Is(err, delivery.ErrStale) {
		t.Fatalf("silent conflicting result: %v", err)
	}
	if got := read(t, l, text, 0); got.Observation == nil || *got.Observation != obs {
		t.Fatal("displaced first capture")
	}
}

func TestRevisionReplay(t *testing.T) {
	_, db, _, text, _ := fixture(t)
	l := ledger.New(db)
	ctx := t.Context()
	for range 2 {
		requireOK(t, l.Bind(ctx, text, delivery.Edit{Actor: "planner", Reason: "initial scope"}))
	}
	for range 2 {
		requireOK(
			t,
			l.Withdraw(
				ctx,
				text.Delivery,
				text.ID,
				delivery.Edit{Previous: 1, Actor: "owner", Reason: "scope narrowed"},
			),
		)
	}
	a := read(t, l, text, 0)
	if a.Revision != 2 || !a.Withdrawn || a.ChangedBy != "owner" || a.Reason != "scope narrowed" {
		t.Fatalf("wrong replay: %+v", a)
	}
}
