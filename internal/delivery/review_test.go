package delivery_test

import (
	"context"
	"errors"
	"maps"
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
	judgeFunc = func(context.Context, delivery.Capture, []delivery.Claim) (decisions, error)
)

// fakeLedger holds current assessments only and returns copies from Read, as
// a store would. Decide accepts one decision per reviewer on the current,
// active revision, as the Ledger contract requires. It leaves authorization to
// Review, so a missing check in Review shows up as a recorded decision.
type fakeLedger struct {
	current map[string]delivery.Assessment
	decided []string
}

func (*fakeLedger) Bind(context.Context, delivery.Claim, delivery.Edit) error { return errUnused }

func (*fakeLedger) Withdraw(context.Context, string, string, delivery.Edit) error { return errUnused }

func (*fakeLedger) ReadCapture(context.Context, delivery.Observation) (string, error) {
	return "capture-1", nil
}

func (*fakeLedger) Record(context.Context, delivery.Observation) error { return errUnused }

func (f *fakeLedger) Read(_ context.Context, _, id string, revision int64) (delivery.Assessment, error) {
	a, ok := f.current[id]
	if !ok || revision != 0 {
		return delivery.Assessment{}, delivery.ErrMissing
	}
	a.Claim = a.Claim.Clone()
	a.Decisions = maps.Clone(a.Decisions)
	if a.Observation != nil {
		o := *a.Observation
		a.Observation = &o
	}
	return a, nil
}

func (f *fakeLedger) Decide(_ context.Context, _, id string, revision int64, d delivery.Decision) error {
	a, ok := f.current[id]
	if !ok || a.Withdrawn || a.Revision != revision {
		return delivery.ErrStale
	}
	if _, ok = a.Decisions[d.Reviewer]; ok {
		return delivery.ErrStale
	}
	if a.Decisions == nil {
		a.Decisions = map[string]delivery.Finding{}
	}
	a.Decisions[d.Reviewer] = delivery.Finding{Decision: d}
	a.DecisionRevision = revision
	f.current[id] = a
	f.decided = append(f.decided, id)
	return nil
}

func (f *fakeLedger) edit(id string, change func(*delivery.Assessment)) {
	a := f.current[id]
	change(&a)
	f.current[id] = a
}

// finding returns reviewer's recorded decision on claim id.
func (f *fakeLedger) finding(id, reviewer string) (delivery.Decision, bool) {
	x, ok := f.current[id].Decisions[reviewer]
	return x.Decision, ok
}

// setup binds two claims on one observation. Each candidate has two authors
// and two independently assigned reviewers, "reviewer" and "second".
func setup() (*fakeLedger, delivery.Observation, delivery.Claim, delivery.Claim) {
	m := delivery.Measurement{
		Delivery: "greeting", Candidate: "commit-1", Recipe: "run-cli", Inputs: "manifest-1", Sample: "first",
	}
	obs := delivery.Observation{
		Measurement: m,
		Attempt:     "run-1",
		Producer:    "engineer",
		Artifact:    delivery.Digest("capture-1"),
	}
	text := delivery.Claim{
		Authors:     []string{"engineer", "pair"},
		Reviewers:   []string{"reviewer", "second"},
		Measurement: m, ID: "text", Agreement: "contract-1", Assertion: "says hello", Target: "main-1",
	}
	exit := text.Clone()
	exit.ID, exit.Assertion = "exit", "exits successfully"
	f := &fakeLedger{current: map[string]delivery.Assessment{}}
	for _, c := range []delivery.Claim{text, exit} {
		o := obs
		f.current[c.ID] = delivery.Assessment{Claim: c.Clone(), Revision: 1, Observation: &o}
	}
	return f, obs, text, exit
}

// judged returns one decision by reviewer for every claim.
func judged(
	reviewer string, verdict delivery.Verdict, reason string, obs delivery.Observation, claims []delivery.Claim,
) decisions {
	out := make(decisions, len(claims))
	for _, c := range claims {
		out[c.ID] = delivery.Decision{Attempt: obs.Attempt, Reviewer: reviewer, Verdict: verdict, Reason: reason}
	}
	return out
}

func verdicts(obs delivery.Observation, claims []delivery.Claim) decisions {
	return judged("reviewer", delivery.Supported, "stdout says hello", obs, claims)
}

func approve(_ context.Context, obs delivery.Capture, claims []delivery.Claim) (decisions, error) {
	return verdicts(obs.Observation, claims), nil
}

func sameClaims(got, want []delivery.Claim) bool {
	return slices.EqualFunc(got, want, delivery.Claim.Equal)
}

func never(t *testing.T) judgeFunc {
	t.Helper()
	return func(context.Context, delivery.Capture, []delivery.Claim) (decisions, error) {
		t.Error("judge called")
		return nil, errJudge
	}
}

func TestReviewJudgesSharedObservationOnce(t *testing.T) {
	f, obs, text, exit := setup()
	calls := 0
	judge := func(_ context.Context, got delivery.Capture, claims []delivery.Claim) (decisions, error) {
		calls++
		if got.Observation != obs || !sameClaims(claims, []delivery.Claim{text, exit}) {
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
	earlier := delivery.Decision{
		Attempt: obs.Attempt, Reviewer: "reviewer", Verdict: delivery.Refuted, Reason: "stdout was empty",
	}
	if err := f.Decide(t.Context(), text.Delivery, text.ID, 1, earlier); err != nil {
		t.Fatal(err)
	}
	f.decided = nil
	judge := func(_ context.Context, _ delivery.Capture, claims []delivery.Claim) (decisions, error) {
		if !sameClaims(claims, []delivery.Claim{exit}) {
			t.Errorf("judge given decided claims: %+v", claims)
		}
		return verdicts(obs, claims), nil
	}
	if err := delivery.Review(t.Context(), f, "reviewer", []delivery.Claim{text, exit}, judge); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.finding(text.ID, "reviewer"); !slices.Equal(f.decided, []string{"exit"}) || got != earlier {
		t.Fatalf("restart rewrote progress: %v %+v", f.decided, got)
	}
	if err := delivery.Review(t.Context(), f, "reviewer", []delivery.Claim{text, exit}, never(t)); err != nil {
		t.Fatalf("nothing pending: %v", err)
	}
}

// TestReviewRecordsDisagreementWithoutScoring has two assigned reviewers reach
// different verdicts on one claim. The first decision neither satisfies nor
// reaches the second reviewer, both stay exactly as recorded, and replaying
// either review asks nothing and writes nothing.
func TestReviewRecordsDisagreementWithoutScoring(t *testing.T) {
	f, _, text, exit := setup()
	group := []delivery.Claim{text, exit}
	if err := delivery.Review(t.Context(), f, "reviewer", group, approve); err != nil {
		t.Fatal(err)
	}
	var asked []delivery.Claim
	second := func(_ context.Context, o delivery.Capture, claims []delivery.Claim) (decisions, error) {
		asked = claims
		out := judged("second", delivery.Supported, "exit status was 0", o.Observation, claims)
		out[text.ID] = delivery.Decision{
			Attempt: o.Attempt, Reviewer: "second", Verdict: delivery.Refuted, Reason: "stdout greets nobody",
		}
		return out, nil
	}
	if err := delivery.Review(t.Context(), f, "second", group, second); err != nil {
		t.Fatalf("disagreement refused: %v", err)
	}
	if !sameClaims(asked, group) {
		t.Fatalf("second reviewer skipped claims another reviewer decided: %+v", asked)
	}
	for _, r := range []string{"reviewer", "second"} {
		if err := delivery.Review(t.Context(), f, r, group, never(t)); err != nil {
			t.Fatalf("replay by %s: %v", r, err)
		}
	}
	want := map[string]map[string]delivery.Verdict{
		text.ID: {"reviewer": delivery.Supported, "second": delivery.Refuted},
		exit.ID: {"reviewer": delivery.Supported, "second": delivery.Supported},
	}
	for id, byReviewer := range want {
		got := f.current[id].Decisions
		if len(got) != len(byReviewer) {
			t.Fatalf("claim %s holds %+v, want one decision per reviewer", id, got)
		}
		for r, v := range byReviewer {
			if x := got[r]; x.Reviewer != r || x.Verdict != v {
				t.Fatalf("claim %s decision by %s: %+v, want %s", id, r, x, v)
			}
		}
	}
	if !slices.Equal(f.decided, []string{"text", "exit", "text", "exit"}) {
		t.Fatalf("decisions %v, want one per reviewer and claim", f.decided)
	}
}

func TestReviewDuringAnotherDecision(t *testing.T) {
	t.Run("another reviewer", func(t *testing.T) {
		f, _, text, exit := setup()
		judge := func(ctx context.Context, o delivery.Capture, claims []delivery.Claim) (decisions, error) {
			other := delivery.Decision{
				Attempt: o.Attempt, Reviewer: "second", Verdict: delivery.Refuted, Reason: "stdout greets nobody",
			}
			if err := f.Decide(ctx, text.Delivery, text.ID, 1, other); err != nil {
				t.Error(err)
			}
			return verdicts(o.Observation, claims), nil
		}
		if err := delivery.Review(t.Context(), f, "reviewer", []delivery.Claim{text, exit}, judge); err != nil {
			t.Fatalf("independent decision blocked: %v", err)
		}
		mine, _ := f.finding(text.ID, "reviewer")
		theirs, _ := f.finding(text.ID, "second")
		if mine.Verdict != delivery.Supported || theirs.Verdict != delivery.Refuted ||
			!slices.Equal(f.decided, []string{"text", "text", "exit"}) {
			t.Fatalf("decisions %v: mine %+v, theirs %+v", f.decided, mine, theirs)
		}
	})
	t.Run("same reviewer", func(t *testing.T) {
		f, _, text, exit := setup()
		var first delivery.Decision
		judge := func(ctx context.Context, o delivery.Capture, claims []delivery.Claim) (decisions, error) {
			first = delivery.Decision{
				Attempt: o.Attempt, Reviewer: "reviewer", Verdict: delivery.Refuted, Reason: "stdout greets nobody",
			}
			if err := f.Decide(ctx, text.Delivery, text.ID, 1, first); err != nil {
				t.Error(err)
			}
			return verdicts(o.Observation, claims), nil
		}
		err := delivery.Review(t.Context(), f, "reviewer", []delivery.Claim{text, exit}, judge)
		var blocked *delivery.ClaimError
		if !errors.As(err, &blocked) || blocked.ID != text.ID || !errors.Is(err, delivery.ErrStale) {
			t.Fatalf("second judgment by one reviewer: %v", err)
		}
		if got, _ := f.finding(text.ID, "reviewer"); got != first ||
			!slices.Equal(f.decided, []string{"text", "exit"}) {
			t.Fatalf("decisions %v, text %+v, want the first judgment kept", f.decided, got)
		}
	})
}

func TestReviewRefusesUnassignedReviewer(t *testing.T) {
	cases := []struct {
		name     string
		reviewer string
		// assign changes only exit, which is then the refused claim; nil
		// keeps the valid assignment, so text is refused first.
		assign func(*delivery.Claim)
	}{
		{"sole author", "engineer", nil},
		{"coauthor", "pair", nil},
		{"unassigned principal", "substitute", nil},
		{"assigned to one claim only", "reviewer", func(c *delivery.Claim) { c.Reviewers = []string{"second"} }},
		{"no reviewers", "reviewer", func(c *delivery.Claim) { c.Reviewers = nil }},
		{"no authors", "reviewer", func(c *delivery.Claim) { c.Authors = nil }},
		{"author listed as reviewer", "reviewer", func(c *delivery.Claim) {
			c.Reviewers = []string{"reviewer", "second", "engineer"}
		}},
		{"reviewer listed as author", "reviewer", func(c *delivery.Claim) {
			c.Authors = []string{"engineer", "reviewer"}
		}},
		{"blank reviewer listed", "reviewer", func(c *delivery.Claim) { c.Reviewers = []string{"reviewer", " "} }},
		{"padded author", "reviewer", func(c *delivery.Claim) { c.Authors = []string{"engineer "} }},
		{"padded reviewer", "reviewer", func(c *delivery.Claim) { c.Reviewers = []string{" reviewer"} }},
		{"repeated reviewer", "reviewer", func(c *delivery.Claim) { c.Reviewers = []string{"reviewer", "reviewer"} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, _, text, exit := setup()
			want := text.ID
			if tc.assign != nil {
				tc.assign(&exit)
				f.edit(exit.ID, func(a *delivery.Assessment) { a.Claim = exit.Clone() })
				want = exit.ID
			}
			err := delivery.Review(t.Context(), f, tc.reviewer, []delivery.Claim{text, exit}, never(t))
			var blocked *delivery.ClaimError
			if !errors.Is(err, delivery.ErrInvalid) || !errors.As(err, &blocked) || blocked.ID != want ||
				len(f.decided) != 0 {
				t.Fatalf("got %v with decisions %v, want ErrInvalid naming %s and none", err, f.decided, want)
			}
		})
	}
	t.Run("padded reviewer identity", func(t *testing.T) {
		f, _, text, exit := setup()
		err := delivery.Review(t.Context(), f, "reviewer ", []delivery.Claim{text, exit}, never(t))
		if !errors.Is(err, delivery.ErrInvalid) || len(f.decided) != 0 {
			t.Fatalf("got %v with decisions %v", err, f.decided)
		}
	})
}

func TestReviewMatchesAssignmentAsSets(t *testing.T) {
	f, _, text, exit := setup()
	reordered := []delivery.Claim{text.Clone(), exit.Clone()}
	for i := range reordered {
		slices.Reverse(reordered[i].Authors)
		slices.Reverse(reordered[i].Reviewers)
	}
	judge := func(_ context.Context, o delivery.Capture, claims []delivery.Claim) (decisions, error) {
		return judged("second", delivery.Supported, "exit status was 0", o.Observation, claims), nil
	}
	if err := delivery.Review(t.Context(), f, "second", reordered, judge); err != nil {
		t.Fatalf("reordered assignment treated as a change: %v", err)
	}
	if !slices.Equal(f.decided, []string{"text", "exit"}) {
		t.Fatalf("decisions %v", f.decided)
	}
}

// TestReviewJudgeCannotChangeAssignment changes assignments through the
// judge's copies and through the caller's own claims while judging.
func TestReviewJudgeCannotChangeAssignment(t *testing.T) {
	t.Run("through its copies", func(t *testing.T) {
		f, _, text, exit := setup()
		group := []delivery.Claim{text, exit}
		pristine := []delivery.Claim{text.Clone(), exit.Clone()}
		judge := func(_ context.Context, o delivery.Capture, claims []delivery.Claim) (decisions, error) {
			out := verdicts(o.Observation, claims)
			claims[0].Reviewers[0] = "forged"
			claims[0].Authors[0] = "reviewer"
			claims[1].Reviewers = append(claims[1].Reviewers[:0], "substitute")
			return out, nil
		}
		if err := delivery.Review(t.Context(), f, "reviewer", group, judge); err != nil {
			t.Fatal(err)
		}
		if !sameClaims(group, pristine) {
			t.Fatalf("judge changed the caller's claims: %+v", group)
		}
		for _, c := range pristine {
			if !f.current[c.ID].Claim.Equal(c) {
				t.Fatalf("judge changed the ledger's claim: %+v", f.current[c.ID].Claim)
			}
		}
		if err := delivery.Review(t.Context(), f, "reviewer", group, never(t)); err != nil {
			t.Fatalf("replay after judging: %v", err)
		}
		if !slices.Equal(f.decided, []string{"text", "exit"}) {
			t.Fatalf("decisions %v", f.decided)
		}
	})
	t.Run("through the caller's claims", func(t *testing.T) {
		f, _, text, exit := setup()
		pristine := []delivery.Claim{text.Clone(), exit.Clone()}
		group := []delivery.Claim{text, exit}
		judge := func(_ context.Context, o delivery.Capture, claims []delivery.Claim) (decisions, error) {
			group[0].Reviewers[0] = "substitute"
			group[1].Authors = []string{"reviewer"}
			group[1].ID = "forged"
			return verdicts(o.Observation, claims), nil
		}
		if err := delivery.Review(t.Context(), f, "reviewer", group, judge); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(f.decided, []string{"text", "exit"}) {
			t.Fatalf("decisions %v, want the claims as judged", f.decided)
		}
		for _, c := range pristine {
			if got, ok := f.finding(c.ID, "reviewer"); !ok || got.Reviewer != "reviewer" ||
				!f.current[c.ID].Claim.Equal(c) {
				t.Fatalf("claim %s: %+v by %+v", c.ID, f.current[c.ID].Claim, got)
			}
		}
	})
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
		{"reassigned reviewers", func(f *fakeLedger, text, exit delivery.Claim) []delivery.Claim {
			f.edit(exit.ID, func(a *delivery.Assessment) { a.Revision, a.Claim.Reviewers = 2, []string{"reviewer"} })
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
		{"decision filed under another reviewer", func(f *fakeLedger, text, exit delivery.Claim) []delivery.Claim {
			f.edit(exit.ID, func(a *delivery.Assessment) {
				a.Decisions = map[string]delivery.Finding{"reviewer": {Decision: delivery.Decision{
					Attempt: "run-1", Reviewer: "second", Verdict: delivery.Supported, Reason: "exit status was 0",
				}}}
				a.DecisionRevision = a.Revision
			})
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
		{"coauthor", spoil(func(x *delivery.Decision) { x.Reviewer = "pair" })},
		{"other assigned reviewer", spoil(func(x *delivery.Decision) { x.Reviewer = "second" })},
		{"different principal", spoil(func(x *delivery.Decision) { x.Reviewer = "substitute" })},
		{"no reviewer", spoil(func(x *delivery.Decision) { x.Reviewer = "" })},
		{"other attempt", spoil(func(x *delivery.Decision) { x.Attempt = "run-0" })},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, obs, text, exit := setup()
			judge := func(_ context.Context, _ delivery.Capture, claims []delivery.Claim) (decisions, error) {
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
		judge := func(context.Context, delivery.Capture, []delivery.Claim) (decisions, error) {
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
	moved := exit.Clone()
	moved.Target = "main-2"
	judge := func(_ context.Context, _ delivery.Capture, claims []delivery.Claim) (decisions, error) {
		f.edit(exit.ID, func(a *delivery.Assessment) { a.Revision, a.Claim = 2, moved.Clone() })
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
	judge = func(_ context.Context, _ delivery.Capture, claims []delivery.Claim) (decisions, error) {
		if !sameClaims(claims, []delivery.Claim{moved}) {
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

// TestReviewOwnCapture lets an assigned reviewer judge a capture it collected
// itself, while an author of the candidate stays refused.
func TestReviewOwnCapture(t *testing.T) {
	f, _, text, _ := setup()
	f.edit(text.ID, func(a *delivery.Assessment) { a.Observation.Producer = "reviewer" })
	err := delivery.Review(t.Context(), f, text.Authors[0], []delivery.Claim{text}, never(t))
	if !errors.Is(err, delivery.ErrInvalid) {
		t.Fatalf("author allowed: %v", err)
	}
	if err = delivery.Review(t.Context(), f, "reviewer", []delivery.Claim{text}, approve); err != nil ||
		len(f.decided) != 1 {
		t.Fatalf("reviewer prevented from checking own capture: %v", err)
	}
}
