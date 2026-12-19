package delivery_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery"
)

var (
	errUnused = errors.New("review must only read and decide")
	errJudge  = errors.New("judge must not be called")
)

type (
	decisions = map[string]delivery.Decision
	judgeFunc = func(context.Context, delivery.Observation, []delivery.Claim) (decisions, error)
)

// fakeLedger holds current assessments only. Decide accepts the current,
// undecided revision, as the Ledger contract requires.
type fakeLedger struct {
	current map[string]delivery.Assessment
	decided []string
}

func (*fakeLedger) Bind(context.Context, delivery.Claim, delivery.Edit) error { return errUnused }

func (*fakeLedger) Withdraw(context.Context, string, string, delivery.Edit) error { return errUnused }

func (*fakeLedger) Record(context.Context, delivery.Observation) error { return errUnused }

func (f *fakeLedger) Read(_ context.Context, _, id string, revision int64) (delivery.Assessment, error) {
	a, ok := f.current[id]
	if !ok || revision != 0 {
		return delivery.Assessment{}, delivery.ErrMissing
	}
	return a, nil
}

func (f *fakeLedger) Decide(_ context.Context, _, id string, revision int64, d delivery.Decision) error {
	a := f.current[id]
	if a.Revision != revision || a.Decision != nil {
		return delivery.ErrStale
	}
	a.Decision = &d
	f.current[id] = a
	f.decided = append(f.decided, id)
	return nil
}

func (f *fakeLedger) edit(id string, change func(*delivery.Assessment)) {
	a := f.current[id]
	change(&a)
	f.current[id] = a
}

func setup() (*fakeLedger, delivery.Observation, delivery.Claim, delivery.Claim) {
	m := delivery.Measurement{
		Delivery: "greeting", Candidate: "commit-1", Recipe: "run-cli", Inputs: "manifest-1", Sample: "first",
	}
	obs := delivery.Observation{Measurement: m, Attempt: "run-1", Producer: "engineer", Artifact: "capture-1"}
	text := delivery.Claim{
		Author:      "engineer",
		Measurement: m, ID: "text", Agreement: "contract-1", Assertion: "says hello", Target: "main-1",
	}
	exit := text
	exit.ID, exit.Assertion = "exit", "exits successfully"
	f := &fakeLedger{current: map[string]delivery.Assessment{}}
	for _, c := range []delivery.Claim{text, exit} {
		o := obs
		f.current[c.ID] = delivery.Assessment{Claim: c, Revision: 1, Observation: &o}
	}
	return f, obs, text, exit
}

func verdicts(obs delivery.Observation, claims []delivery.Claim) decisions {
	out := make(decisions, len(claims))
	for _, c := range claims {
		out[c.ID] = delivery.Decision{
			Attempt: obs.Attempt, Reviewer: "reviewer", Verdict: delivery.Supported, Reason: "stdout says hello",
		}
	}
	return out
}

func never(t *testing.T) judgeFunc {
	t.Helper()
	return func(context.Context, delivery.Observation, []delivery.Claim) (decisions, error) {
		t.Error("judge called")
		return nil, errJudge
	}
}

func TestReviewJudgesSharedObservationOnce(t *testing.T) {
	f, obs, text, exit := setup()
	calls := 0
	judge := func(_ context.Context, got delivery.Observation, claims []delivery.Claim) (decisions, error) {
		calls++
		if got != obs || !slices.Equal(claims, []delivery.Claim{text, exit}) {
			t.Errorf("judge given %+v %+v", got, claims)
		}
		out := verdicts(obs, claims)
		claims[0].ID = "forged"
		return out, nil
	}
	for range 2 {
		if err := delivery.Review(t.Context(), f, "reviewer", []delivery.Claim{text, exit}, judge); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 || !slices.Equal(f.decided, []string{"text", "exit"}) {
		t.Fatalf("got %d judge calls and decisions %v", calls, f.decided)
	}
}

func TestReviewResumesPartialProgress(t *testing.T) {
	f, obs, text, exit := setup()
	f.edit(text.ID, func(a *delivery.Assessment) {
		a.Decision = &delivery.Decision{
			Attempt: obs.Attempt, Reviewer: "earlier", Verdict: delivery.Refuted, Reason: "stdout was empty",
		}
	})
	judge := func(_ context.Context, _ delivery.Observation, claims []delivery.Claim) (decisions, error) {
		if !slices.Equal(claims, []delivery.Claim{exit}) {
			t.Errorf("judge given decided claims: %+v", claims)
		}
		return verdicts(obs, claims), nil
	}
	if err := delivery.Review(t.Context(), f, "reviewer", []delivery.Claim{text, exit}, judge); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.decided, []string{"exit"}) || f.current[text.ID].Decision.Reviewer != "earlier" {
		t.Fatalf("restart rewrote progress: %v %+v", f.decided, f.current[text.ID].Decision)
	}
	if err := delivery.Review(t.Context(), f, "reviewer", []delivery.Claim{text, exit}, never(t)); err != nil {
		t.Fatalf("nothing pending: %v", err)
	}
}

func TestReviewRefusesBeforeJudging(t *testing.T) {
	both := func(text, exit delivery.Claim) []delivery.Claim { return []delivery.Claim{text, exit} }
	cases := []struct {
		name  string
		group func(f *fakeLedger, text, exit delivery.Claim) []delivery.Claim
		want  error
	}{
		{"empty", func(*fakeLedger, delivery.Claim, delivery.Claim) []delivery.Claim {
			return nil
		}, delivery.ErrInvalid},
		{"duplicate", func(_ *fakeLedger, text, _ delivery.Claim) []delivery.Claim {
			return []delivery.Claim{text, text}
		}, delivery.ErrInvalid},
		{"mixed measurements", func(_ *fakeLedger, text, exit delivery.Claim) []delivery.Claim {
			exit.Sample = "second"
			return both(text, exit)
		}, delivery.ErrInvalid},
		{"unknown input identity", func(_ *fakeLedger, text, _ delivery.Claim) []delivery.Claim {
			text.Inputs = " "
			return []delivery.Claim{text}
		}, delivery.ErrInvalid},
		{"unbound claim", func(f *fakeLedger, text, exit delivery.Claim) []delivery.Claim {
			delete(f.current, exit.ID)
			return both(text, exit)
		}, delivery.ErrMissing},
		{"empty assessment", func(f *fakeLedger, text, exit delivery.Claim) []delivery.Claim {
			f.current[exit.ID] = delivery.Assessment{}
			return both(text, exit)
		}, delivery.ErrMissing},
		{"stale caller claim", func(f *fakeLedger, text, exit delivery.Claim) []delivery.Claim {
			f.edit(exit.ID, func(a *delivery.Assessment) { a.Revision, a.Claim.Target = 2, "main-2" })
			return both(text, exit)
		}, delivery.ErrStale},
		{"withdrawn", func(f *fakeLedger, text, exit delivery.Claim) []delivery.Claim {
			f.edit(exit.ID, func(a *delivery.Assessment) { a.Revision, a.Withdrawn = 2, true })
			return both(text, exit)
		}, delivery.ErrStale},
		{"missing observation", func(f *fakeLedger, text, exit delivery.Claim) []delivery.Claim {
			f.edit(exit.ID, func(a *delivery.Assessment) { a.Observation = nil })
			return both(text, exit)
		}, delivery.ErrMissing},
		{"observation of other inputs", func(f *fakeLedger, text, exit delivery.Claim) []delivery.Claim {
			f.edit(exit.ID, func(a *delivery.Assessment) { a.Observation.Inputs = "manifest-2" })
			return both(text, exit)
		}, delivery.ErrInvalid},
		{"different attempts", func(f *fakeLedger, text, exit delivery.Claim) []delivery.Claim {
			f.edit(exit.ID, func(a *delivery.Assessment) { a.Observation.Attempt = "run-2" })
			return both(text, exit)
		}, delivery.ErrStale},
		{"no producer", func(f *fakeLedger, text, exit delivery.Claim) []delivery.Claim {
			f.edit(text.ID, func(a *delivery.Assessment) { a.Observation.Producer = "" })
			return both(text, exit)
		}, delivery.ErrInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, _, text, exit := setup()
			err := delivery.Review(t.Context(), f, "reviewer", tc.group(f, text, exit), never(t))
			if !errors.Is(err, tc.want) || len(f.decided) != 0 {
				t.Fatalf("got %v with decisions %v, want %v and none", err, f.decided, tc.want)
			}
		})
	}
}

// spoil changes only the exit decision, so the text decision is valid alone
// and must still not be written.
func spoil(change func(*delivery.Decision)) func(decisions) {
	return func(d decisions) {
		x := d["exit"]
		change(&x)
		d["exit"] = x
	}
}

func TestReviewRejectsIncompleteJudgment(t *testing.T) {
	cases := []struct {
		name   string
		change func(decisions)
	}{
		{"nothing", func(d decisions) { clear(d) }},
		{"omits a claim", func(d decisions) { delete(d, "exit") }},
		{"adds a claim", func(d decisions) { d["other"] = d["text"] }},
		{"blank reason", spoil(func(x *delivery.Decision) { x.Reason = " " })},
		{"unknown verdict", spoil(func(x *delivery.Decision) { x.Verdict = "approved" })},
		{"self review", spoil(func(x *delivery.Decision) { x.Reviewer = "engineer " })},
		{"different principal", spoil(func(x *delivery.Decision) { x.Reviewer = "substitute" })},
		{"no reviewer", spoil(func(x *delivery.Decision) { x.Reviewer = "" })},
		{"other attempt", spoil(func(x *delivery.Decision) { x.Attempt = "run-0" })},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, obs, text, exit := setup()
			judge := func(_ context.Context, _ delivery.Observation, claims []delivery.Claim) (decisions, error) {
				d := verdicts(obs, claims)
				tc.change(d)
				return d, nil
			}
			err := delivery.Review(t.Context(), f, "reviewer", []delivery.Claim{text, exit}, judge)
			if !errors.Is(err, delivery.ErrInvalid) || len(f.decided) != 0 {
				t.Fatalf("got %v with decisions %v, want ErrInvalid and none", err, f.decided)
			}
		})
	}
	t.Run("judge fails", func(t *testing.T) {
		f, _, text, exit := setup()
		failed := errors.New("provider unavailable")
		judge := func(context.Context, delivery.Observation, []delivery.Claim) (decisions, error) {
			return nil, failed
		}
		err := delivery.Review(t.Context(), f, "reviewer", []delivery.Claim{text, exit}, judge)
		if !errors.Is(err, failed) || len(f.decided) != 0 {
			t.Fatalf("got %v with decisions %v", err, f.decided)
		}
	})
}

func TestReviewKeepsSiblingWhenClaimMovesDuringJudgment(t *testing.T) {
	f, obs, text, exit := setup()
	moved := exit
	moved.Target = "main-2"
	judge := func(_ context.Context, _ delivery.Observation, claims []delivery.Claim) (decisions, error) {
		f.edit(exit.ID, func(a *delivery.Assessment) { a.Revision, a.Claim = 2, moved })
		return verdicts(obs, claims), nil
	}
	err := delivery.Review(t.Context(), f, "reviewer", []delivery.Claim{text, exit}, judge)
	if !errors.Is(err, delivery.ErrStale) || !slices.Equal(f.decided, []string{"text"}) {
		t.Fatalf("got %v with decisions %v, want ErrStale and text kept", err, f.decided)
	}
	err = delivery.Review(t.Context(), f, "reviewer", []delivery.Claim{text, exit}, never(t))
	if !errors.Is(err, delivery.ErrStale) {
		t.Fatalf("old claim reviewed after move: %v", err)
	}
	judge = func(_ context.Context, _ delivery.Observation, claims []delivery.Claim) (decisions, error) {
		if !slices.Equal(claims, []delivery.Claim{moved}) {
			t.Errorf("judge given %+v, want only the moved claim", claims)
		}
		return verdicts(obs, claims), nil
	}
	if err = delivery.Review(t.Context(), f, "reviewer", []delivery.Claim{text, moved}, judge); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.decided, []string{"text", "exit"}) {
		t.Fatalf("decisions %v", f.decided)
	}
}

func TestReviewNamesBlockedClaim(t *testing.T) {
	f, _, text, exit := setup()
	f.edit(exit.ID, func(a *delivery.Assessment) { a.Withdrawn = true; a.Reason = "no longer required" })
	err := delivery.Review(t.Context(), f, "reviewer", []delivery.Claim{text, exit}, never(t))
	var blocked *delivery.ClaimError
	if !errors.As(err, &blocked) || blocked.ID != exit.ID || !errors.Is(err, delivery.ErrStale) {
		t.Fatalf("missing affected claim: %v", err)
	}
}

func TestReviewOwnCapture(t *testing.T) {
	f, _, text, _ := setup()
	f.edit(text.ID, func(a *delivery.Assessment) { a.Observation.Producer = "reviewer" })
	if err := delivery.Review(
		t.Context(),
		f,
		text.Author,
		[]delivery.Claim{text},
		never(t),
	); !errors.Is(
		err,
		delivery.ErrInvalid,
	) {
		t.Fatalf("author allowed: %v", err)
	}
	err := delivery.Review(t.Context(), f, "reviewer", []delivery.Claim{text},
		func(_ context.Context, o delivery.Observation, claims []delivery.Claim) (map[string]delivery.Decision, error) {
			return verdicts(o, claims), nil
		})
	if err != nil || len(f.decided) != 1 {
		t.Fatalf("reviewer prevented from checking own capture: %v", err)
	}
}
