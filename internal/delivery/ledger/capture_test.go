package ledger_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/delivery/ledger"
)

// The host owns the path. A reviewer only receives the verified bytes.
type retained struct {
	*ledger.Ledger
	path    string
	attempt string
}

func (r retained) ReadCapture(ctx context.Context, obs delivery.Observation) (string, error) {
	if obs.Attempt != r.attempt {
		return "", delivery.ErrMissing
	}
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("read capture: %w", err)
	}
	data, err := os.ReadFile(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return "", delivery.ErrMissing
	}
	if err != nil {
		return "", fmt.Errorf("capture: %w", err)
	}
	return string(data), nil
}

func TestRetainedCapture(t *testing.T) {
	ctx := t.Context()
	_, db, obs, claim, _ := fixture(t)
	r := retained{ledger.New(db), filepath.Join(t.TempDir(), "retained"), obs.Attempt}
	requireOK(t, r.Bind(ctx, claim, delivery.Edit{Actor: "planner", Reason: "record claim"}))
	const original = "exit 0\nhello\n"
	restore := func() { requireOK(t, os.WriteFile(r.path, []byte(original), 0600)) }
	obs.Artifact = delivery.Digest(original)
	restore()
	requireOK(t, r.Start(ctx, claim, 1, owner(obs)))
	requireOK(t, r.Record(ctx, obs))
	calls := 0
	var remove bool
	judge := func(_ context.Context, capture delivery.Capture, _ []delivery.Claim) (map[string]delivery.Decision, error) {
		calls++
		if capture.Observation != obs || capture.Content != original {
			return nil, delivery.ErrInvalid
		}
		if remove {
			requireOK(t, os.Remove(r.path))
		}
		return map[string]delivery.Decision{
			claim.ID: {
				Attempt:  obs.Attempt,
				Reviewer: "reviewer",
				Verdict:  delivery.Supported,
				Reason:   "printed hello",
			},
		}, nil
	}
	review := func() error { return delivery.Review(ctx, r, "reviewer", []delivery.Claim{claim}, judge) }
	requireOK(t, os.WriteFile(r.path, []byte("exit 0\nother\n"), 0600))
	if err := review(); !errors.Is(err, delivery.ErrCorrupt) || calls != 0 {
		t.Fatalf("reviewed changed output: %v, calls %d", err, calls)
	}
	restore()
	remove = true
	if err := review(); !errors.Is(err, delivery.ErrMissing) || calls != 1 || len(read(t, r, claim, 0).Decisions) != 0 {
		t.Fatalf("credited lost evidence: %v, calls %d", err, calls)
	}
	restore()
	remove = false
	requireOK(t, review())
	if calls != 2 {
		t.Fatalf("got %d starts, want interrupted and resumed review", calls)
	}
	requireOK(t, os.Remove(r.path))
	if _, _, err := delivery.Current(ctx, r, claim); !errors.Is(err, delivery.ErrMissing) {
		t.Fatalf("missing capture trusted after review: %v", err)
	}
	restore()
	a, content, err := delivery.Current(ctx, r, claim)
	requireOK(t, err)
	if content.Content != original || a.Decisions["reviewer"].Verdict != delivery.Supported {
		t.Fatalf("lost original proof: %+v", a)
	}
	requireOK(t, os.Remove(r.path))
	next := claim.Clone()
	next.Sample = "replacement"
	requireOK(t, r.Bind(ctx, next, delivery.Edit{Previous: 1, Actor: "planner", Reason: "capture lost"}))
	r.attempt = "new-run"
	r.path = filepath.Join(t.TempDir(), "replacement")
	fresh := obs
	fresh.Sample, fresh.Attempt = next.Sample, r.attempt
	requireOK(
		t,
		delivery.Collect(
			ctx,
			r,
			next,
			owner(fresh),
			func(context.Context, delivery.Measurement) (delivery.Observation, error) {
				restore()
				return fresh, nil
			},
		),
	)
	if got := read(t, r, next, 0); got.Observation == nil || *got.Observation != fresh || len(got.Decisions) != 0 {
		t.Fatalf("replacement sample: %+v", got)
	}
	if old := read(t, r, claim, 1); old.Observation == nil || *old.Observation != obs || len(old.Decisions) != 1 {
		t.Fatal("lost original sample history")
	}
}

type labelCapture struct{ *ledger.Ledger }

func (labelCapture) ReadCapture(_ context.Context, obs delivery.Observation) (string, error) {
	if obs.Attempt != "run-1" {
		return "", delivery.ErrMissing
	}
	return "capture-1", nil
}

func TestCarryPreservesIndependentFindings(t *testing.T) {
	path, db, obs, c, _ := fixture(t)
	ctx := t.Context()
	l := ledger.New(db)
	peer := ledger.New(connect(t, path))
	c.Authors = []string{"engineer", "integrator"}
	c.Reviewers = []string{"conformance", "quality"}
	requireOK(t, l.Bind(ctx, c, delivery.Edit{Actor: "director", Reason: "initial"}))
	requireOK(t, l.Start(ctx, c, 1, owner(obs)))
	requireOK(t, l.Record(ctx, obs))
	next := c.Clone()
	next.Target = "main-2"
	unchanged := func(context.Context, string) (delivery.Measurement, error) { return c.Measurement, nil }
	move := delivery.Edit{Previous: 1, Actor: "director", Reason: "measurement independent of target"}
	d := delivery.Decision{
		Reviewer: "integration",
		Attempt:  obs.Attempt,
		Verdict:  delivery.Supported,
		Reason:   "matches",
	}
	for _, who := range []string{"integrator", "substitute", " quality"} {
		d.Reviewer = who
		if err := l.Decide(ctx, c.Delivery, c.ID, 1, d); err == nil {
			t.Fatalf("accepted %q", who)
		}
	}
	d.Reviewer = "conformance"
	requireOK(t, l.Decide(ctx, c.Delivery, c.ID, 1, d))
	if err := peer.Carry(ctx, next, move, unchanged); err == nil {
		t.Fatal("partial review became final")
	}
	d.Reviewer = "quality"
	d.Verdict = delivery.Refuted
	d.Reason = "incorrect output"
	requireOK(t, peer.Decide(ctx, c.Delivery, c.ID, 1, d))
	original := read(t, l, c, 1)
	changed := func(context.Context, string) (delivery.Measurement, error) {
		m := c.Measurement
		m.Inputs = "new comparison"
		return m, nil
	}
	if err := l.Carry(ctx, next, move, changed); !errors.Is(err, delivery.ErrStale) {
		t.Fatalf("carried without matching discovery: %v", err)
	}
	requireOK(t, l.Carry(ctx, next, move, unchanged))
	requireOK(t, peer.Carry(ctx, next, move, unchanged))
	if err := peer.Bind(ctx, next, move); err == nil {
		t.Fatal("new review and carry cannot share a replay")
	}
	after := read(t, peer, next, 0)
	if len(original.Decisions) != 2 || after.Revision != 2 || after.DecisionRevision != 1 ||
		!maps.Equal(after.Decisions, original.Decisions) || after.Decisions["quality"].Decision != d {
		t.Fatalf("lost findings: %+v", after)
	}
	move.Previous = 2
	third := next.Clone()
	third.Target = "main-3"
	for _, mutate := range []func(*delivery.Claim){
		func(c *delivery.Claim) { c.Inputs = "changed" },
		func(c *delivery.Claim) { c.Assertion = "changed" },
		func(c *delivery.Claim) { c.Reviewers = []string{"quality"} },
		func(c *delivery.Claim) { c.Authors = []string{"replacement"} },
		func(c *delivery.Claim) { c.Agreement = "changed" },
	} {
		altered := third.Clone()
		mutate(&altered)
		if err := l.Carry(ctx, altered, move, unchanged); err == nil {
			t.Fatalf("carried altered claim %+v", altered)
		}
	}
	requireOK(t, l.Carry(ctx, third, move, unchanged))
	if a := read(t, peer, third, 0); a.DecisionRevision != 1 || !maps.Equal(a.Decisions, original.Decisions) {
		t.Fatal("lost original decision across second move")
	}
}
