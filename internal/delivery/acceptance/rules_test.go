package acceptance_test

import (
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/acceptance"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// Equal commands are separate obligations. Only the one never run is missing.
func TestRequestStartsOnlyWhatIsMissing(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	d := p.design("alpha", p.emitter(), projectCheck, "test -f guide", projectCheck)
	p.check(d, 0)
	p.check(d, 1)
	p.checks = 0
	first := p.request(ref(d), "engineer")
	if len(first.Started) != 2 || first.Started[0].Obligation.Occurrence != 1 ||
		first.Started[0].Obligation.Owed[0].Index != 2 || first.Started[1].Kind != acceptance.KindReview {
		t.Fatalf("started %+v", first.Started)
	}
	if got := p.request(ref(d), "shipper"); len(got.Started) != 0 || len(got.Joined) != 2 {
		t.Fatalf("a second reader started %+v", got.Started)
	}
	if _, err := p.ledger.Settle(t.Context(), p.in, first.Started[0].ID, p.now); err == nil {
		t.Fatal("settled a check with no recorded result")
	}
	// The controller runs it under its own check identity and starts its own Review.
	p.check(d, 2)
	p.verdict(d, v1.Conclusion_CONCLUSION_ACCEPTED)
	for _, w := range first.Started {
		if got := p.settle(w); got.Work.Outcome != acceptance.Satisfied {
			t.Fatalf("settled %+v", got.Work)
		}
	}
	p.accept(p.inspect(ref(d)), true)
}

// A running attempt or an open Review is not missing.
func TestRequestJoinsControllerWork(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	d := p.design("alpha", p.emitter())
	d.Attempts = append(d.Attempts, &v1.CommandAttempt{
		Id: "check/alpha-candidate/0", Candidate: "alpha-candidate", Agreement: 1, Actor: "controller",
		Origin: "mandatory", Host: host,
		Manifest: &v1.InputManifest{Revision: d.Candidates[0].Revision, Environment: environment},
	})
	d.Reviews = append(d.Reviews, &v1.Review{Candidate: "alpha-candidate", Generation: 1, Stage: "discovery"})
	got := p.request(ref(d), "shipper")
	if len(got.Started) != 0 || item(got.Report, acceptance.KindCheck).Standing != acceptance.Pending ||
		item(got.Report, acceptance.KindReview).Standing != acceptance.Pending {
		t.Fatalf("started %+v beside %s", got.Started, describe(got.Report))
	}
}

func TestInspectFailsClosed(t *testing.T) {
	t.Parallel()
	shared := newProject(t)
	shared.accepted("alpha", shared.emitter())
	for name, tc := range map[string]struct {
		breaks func(*v1.Design)
		want   error
		kind   acceptance.Kind
		reason string
	}{
		"no environment":   {breaks: func(d *v1.Design) { d.Environment = nil }, want: acceptance.ErrInput},
		"no agreement":     {breaks: func(d *v1.Design) { d.Agreements = nil }, want: acceptance.ErrInput},
		"no base":          {breaks: func(d *v1.Design) { d.Candidates[0].Submission.Base = "main" }, want: acceptance.ErrInput},
		"another base":     {breaks: func(d *v1.Design) { d.Agreements[0].Base = strings.Repeat("0", 40) }, kind: acceptance.KindSubmission, reason: "base"},
		"no such revision": {breaks: func(d *v1.Design) { d.Candidates[0].Revision = strings.Repeat("0", 40) }, want: acceptance.ErrInput},
		"attempt lost":     {breaks: func(d *v1.Design) { d.Attempts = nil }, kind: acceptance.KindCheck, reason: "environment"},
		"other environment": {
			breaks: func(d *v1.Design) { d.Environment.Version = "environment-2" }, kind: acceptance.KindCheck,
			reason: "environment",
		},
		"other revision": {
			breaks: func(d *v1.Design) { d.Observations[0].Revision = strings.Repeat("1", 40) }, kind: acceptance.KindCheck,
		},
		"no exit status": {breaks: func(d *v1.Design) { d.Observations[0].ExitCode = nil }, kind: acceptance.KindCheck},
		"author's word":  {breaks: func(d *v1.Design) { d.Observations[0].Actor = "engineer" }, kind: acceptance.KindCheck},
		"cancelled":      {breaks: func(d *v1.Design) { d.Attempts[0].Cancel = "stopped" }, kind: acceptance.KindCheck},
		"no verdict":     {breaks: func(d *v1.Design) { d.Reviews = nil }, kind: acceptance.KindReview},
		"inconclusive": {
			breaks: func(d *v1.Design) { d.Reviews[0].Conclusion = v1.Conclusion_CONCLUSION_INCONCLUSIVE },
			kind:   acceptance.KindReview,
		},
		"another generation's Review": {breaks: func(d *v1.Design) { d.Reviews[0].Generation = 9 }, kind: acceptance.KindReview},
		"replaced submission": {
			breaks: func(d *v1.Design) { d.Changes[0].Candidate = "later" }, kind: acceptance.KindSubmission,
		},
		"amended agreement": {
			breaks: func(d *v1.Design) {
				d.Agreements = append(d.Agreements, proto.CloneOf(d.Agreements[0]))
				d.Generation = 2
			},
			kind: acceptance.KindSubmission,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := shared.fork(t)
			d := p.in.Designs[0].Design
			id := ref(d)
			tc.breaks(d)
			r, err := p.ledger.Inspect(t.Context(), p.in, id)
			if tc.want != nil {
				p.refused(err, tc.want)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			p.accept(r, false)
			got := item(r, tc.kind)
			if got.Standing == acceptance.Satisfied || !strings.Contains(got.Reason, tc.reason) {
				t.Fatalf("%s stands %q: %q", tc.kind, got.Standing, got.Reason)
			}
		})
	}
}

// The owner's recorded decision keeps checks across an environment repair, however many repairs follow.
func TestPreservedEnvironmentKeepsExactEvidence(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	d := p.accepted("alpha", p.emitter())
	d.Environment.Version = "environment-3"
	d.History = []*v1.HistoryEntry{
		{Cause: "environment", Actor: "owner", Detail: environment},
		{Cause: "environment", Actor: "owner", Detail: "environment-2"},
	}
	r := p.inspect(ref(d))
	p.accept(r, true)
	if got := item(r, acceptance.KindCheck); got.Proof.Environment != environment {
		t.Fatalf("evidence relabeled to %q", got.Proof.Environment)
	}
	d.History[1].Detail = ""
	p.accept(p.inspect(ref(d)), false)
}

// A second Design that arrives at the same commit reuses its checks, not its Review.
func TestExactRevisionReusesChecks(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	revision := p.emitter()
	p.accepted("alpha", revision)
	b := p.design("beta", revision)
	got := p.request(ref(b), "shipper")
	if len(got.Started) != 1 || got.Started[0].Kind != acceptance.KindReview {
		t.Fatalf("started %+v", got.Started)
	}
	check := item(got.Report, acceptance.KindCheck)
	if check.Applicability != acceptance.Exact || check.Proof.Subject.Design != "alpha" {
		t.Fatalf("reuse not explained: %+v", check)
	}
	// Contradictory results on the same inputs establish nothing.
	c := p.design("gamma", revision)
	p.check(c, 0).ExitCode = proto.Int32(1)
	if got := item(p.inspect(ref(b)), acceptance.KindCheck); got.Standing != acceptance.Missing {
		t.Fatalf("contradictory evidence stands %s", got.Standing)
	}
	// A subject's own failure outranks another Candidate's pass on the same inputs.
	if got := item(p.inspect(ref(c)), acceptance.KindCheck); got.Standing != acceptance.Failed ||
		got.Proof.Subject != ref(c) {
		t.Fatalf("a failed subject borrowed a pass: %+v", got)
	}
}

func TestEquivalenceCoversOneOccurrence(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	a := p.accepted("alpha", p.emitter(), projectCheck, projectCheck)
	b := p.accepted("beta", p.change(p.base, map[string]string{"guide": "new guide\n"}), "test -f guide")
	p.assemble(p.plan("batch-1", a, b))
	id := acceptance.Ref{Candidate: "batch-1"}
	r := p.inspect(id)
	if got := item(r, acceptance.KindCheck); got.Standing != acceptance.Missing {
		t.Fatalf("a changed subject inherited a check: %+v", got)
	}
	e := acceptance.Equivalence{
		Subject: id, Key: r.Key, Obligation: r.Subject.Obligations[0].ID, Observation: "check/alpha-candidate/0",
		Revision: a.Candidates[0].Revision, Author: "engineer", UnixMillis: p.now.UnixMilli(),
		Claims: []acceptance.Claim{
			{
				Assertion:   "the first emitted line is the name",
				Explanation: "the batch adds only the guide to this emitter",
			},
		},
	}
	for name, change := range map[string]func(*acceptance.Equivalence){
		"no claim":            func(e *acceptance.Equivalence) { e.Claims = nil },
		"no explanation":      func(e *acceptance.Equivalence) { e.Claims = []acceptance.Claim{{Assertion: "same"}} },
		"no author":           func(e *acceptance.Equivalence) { e.Author = "" },
		"relabeled revision":  func(e *acceptance.Equivalence) { e.Revision = r.Subject.Revision },
		"another check":       func(e *acceptance.Equivalence) { e.Observation = "check/beta-candidate/0" },
		"another occurrence":  func(e *acceptance.Equivalence) { e.Observation = "check/alpha-candidate/1" },
		"unknown observation": func(e *acceptance.Equivalence) { e.Observation = "check/none/0" },
		"new interface": func(e *acceptance.Equivalence) {
			e.Obligation = r.Subject.Obligations[len(r.Subject.Obligations)-1].ID
		},
	} {
		bad := e
		change(&bad)
		if err := p.ledger.Equate(t.Context(), p.in, bad); err == nil {
			t.Errorf("%s: equivalence recorded", name)
		}
	}
	old := e
	old.Key = "earlier"
	p.refused(p.ledger.Equate(t.Context(), p.in, old), acceptance.ErrStale)
	for range 2 {
		if err := p.ledger.Equate(t.Context(), p.in, e); err != nil {
			t.Fatal(err)
		}
		p.restart()
	}
	if len(p.ledger.Equivalences) != 1 {
		t.Fatalf("recorded %d equivalences", len(p.ledger.Equivalences))
	}
	r = p.inspect(id)
	var kinds []acceptance.Applicability
	for _, i := range r.Items {
		if i.Kind == acceptance.KindCheck {
			kinds = append(kinds, i.Applicability)
		}
	}
	if !slices.Equal(kinds, []acceptance.Applicability{acceptance.Equivalent, "", ""}) {
		t.Fatalf("one judgment covered %q", kinds)
	}
	if got := item(r, acceptance.KindCheck).Proof; got.Revision != a.Candidates[0].Revision {
		t.Fatalf("evidence relabeled: %+v", got)
	}
	if len(p.request(id, "shipper").Started) != 4 {
		t.Fatal("the equivalent occurrence ran again")
	}
	a.Observations[0].ExitCode = proto.Int32(1)
	if got := item(p.inspect(id), acceptance.KindCheck); got.Standing == acceptance.Satisfied {
		t.Fatalf("equivalence outlived its evidence: %+v", got)
	}
	a.Observations[0].ExitCode = proto.Int32(0)
	// Once the check has run on the actual subject, its failure outranks a judgment that still holds.
	judged := p.ledger.Equivalences
	p.ledger.Equivalences = nil
	rerun := p.request(id, "shipper").Started
	if len(rerun) != 1 {
		t.Fatalf("without the judgment, started %+v", rerun)
	}
	p.ledger.Equivalences = judged
	if got := item(p.inspect(id), acceptance.KindCheck); got.Applicability != acceptance.Equivalent {
		t.Fatalf("restored evidence does not support its judgment: %+v", got)
	}
	p.perform(rerun[0])
	p.in.Evidence.Observations[0].ExitCode = proto.Int32(1)
	if got := item(p.inspect(id), acceptance.KindCheck); got.Standing != acceptance.Failed ||
		got.Proof.Observation != rerun[0].ID {
		t.Fatalf("a judgment hid the subject's own failure: %+v", got)
	}
}

// A source that moves while the combination is being checked makes the late result history.
func TestCompletionRevalidatesSources(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	a, b := p.accepted("alpha", p.emitter()), p.accepted("beta", p.reader())
	p.assemble(p.plan("batch-1", a, b))
	id := acceptance.Ref{Candidate: "batch-1"}
	works := p.request(id, "shipper").Started
	for _, w := range works {
		p.perform(w)
	}
	a.Changes[0].Candidate = "alpha-later"
	for _, w := range works {
		if s := p.settle(w); s.Work.Stale == "" || s.Report.Accepted || s.Correction != "" {
			t.Fatalf("late result counted: %+v", s)
		}
	}
	if len(p.ledger.Corrections) != 0 {
		t.Fatal("superseded work woke an Engineer")
	}
	r := p.inspect(id)
	if item(r, acceptance.KindSource).Standing != acceptance.Superseded {
		t.Fatal(describe(r))
	}
	_, err := p.ledger.Request(t.Context(), p.in, id, "shipper", p.now)
	p.refused(err, acceptance.ErrStale)
	_, err = p.ledger.Authorize(t.Context(), p.in, id, r.Key, p.base)
	p.refused(err, acceptance.ErrStale)
}

func TestHeldDesignStartsNothing(t *testing.T) {
	t.Parallel()
	shared := newProject(t)
	shared.assemble(
		shared.plan("batch-1", shared.accepted("alpha", shared.emitter()), shared.accepted("beta", shared.reader())),
	)
	for name, hold := range map[string]func(*v1.Design){
		"paused":    func(d *v1.Design) { d.Execution = v1.ExecutionIntent_EXECUTION_INTENT_PAUSED },
		"withdrawn": func(d *v1.Design) { d.Execution = v1.ExecutionIntent_EXECUTION_INTENT_WITHDRAWN },
		"delivered": func(d *v1.Design) { d.Delivered = &v1.Fulfillment{Explanation: "done"} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := shared.fork(t)
			a, b := p.in.Designs[0].Design, p.in.Designs[1].Design
			r := p.inspect(ref(a))
			hold(a)
			_, err := p.ledger.Request(t.Context(), p.in, acceptance.Ref{Candidate: "batch-1"}, "shipper", p.now)
			p.refused(err, acceptance.ErrHeld)
			_, err = p.ledger.Authorize(t.Context(), p.in, ref(a), r.Key, p.base)
			p.refused(err, acceptance.ErrHeld)
			_, err = p.ledger.Assemble(t.Context(), p.in, p.plan("batch-2", a, b), p.now)
			p.refused(err, acceptance.ErrHeld)
			p.accept(p.inspect(ref(a)), true)
		})
	}
}

// A setup failure is retried once on the same revision, and a pass clears that cause only.
func TestRetryReplacesOneFailure(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	a, b := p.accepted("alpha", p.emitter()), p.accepted("beta", p.reader())
	p.assemble(p.plan("batch-1", a, b))
	id := acceptance.Ref{Candidate: "batch-1"}
	works := p.request(id, "shipper").Started
	for _, w := range works {
		p.perform(w)
	}
	if len(works) != 3 {
		t.Fatalf("started %d of a check, an interface check and a Review", len(works))
	}
	broken := p.in.Evidence.Observations[0]
	broken.ExitCode = proto.Int32(127)
	for _, w := range works {
		p.settle(w)
	}
	if len(p.ledger.Corrections) != 1 || len(p.ledger.Corrections[0].Causes) != 2 {
		t.Fatalf("two failures reached %+v", p.ledger.Corrections)
	}
	var retry acceptance.Work
	for range 2 {
		got, err := p.ledger.Retry(t.Context(), p.in, id, broken.Id, "engineer", p.now)
		if err != nil || retry.ID != "" && got.ID != retry.ID {
			t.Fatalf("Retry = %+v, %v after %q", got, err, retry.ID)
		}
		retry = got
		p.restart()
	}
	if retry.Previous != broken.Id || retry.ID == works[0].ID {
		t.Fatalf("retry lost its history: %+v", retry)
	}
	if got := item(p.inspect(id), acceptance.KindCheck); got.Standing != acceptance.Pending {
		t.Fatalf("retried check stands %s", got.Standing)
	}
	p.perform(retry)
	p.settle(retry)
	r := p.inspect(id)
	if item(r, acceptance.KindCheck).Standing != acceptance.Satisfied || r.Accepted {
		t.Fatal(describe(r))
	}
	causes := p.ledger.Corrections[0].Causes
	if causes[0].Cleared != retry.ID || causes[1].Cleared != "" {
		t.Fatalf("causes %+v", causes)
	}
	_, err := p.ledger.Retry(t.Context(), p.in, id, broken.Id, "engineer", p.now)
	p.refused(err, acceptance.ErrStale)
}

func TestCombinationNeedsAnIndependentBoundedVerdict(t *testing.T) {
	t.Parallel()
	shared := newProject(t)
	a := shared.accepted("alpha", shared.emitter())
	b := shared.accepted("beta", shared.change(shared.base, map[string]string{"guide": "new guide\n"}))
	b.Reviews[0].Remaining, b.Agreements[0].ReviewLimits.Capacity = 11, 2
	shared.assemble(shared.plan("batch-1", a, b))
	id := acceptance.Ref{Candidate: "batch-1"}
	for _, w := range shared.request(id, "shipper").Started {
		if w.Kind == acceptance.KindReview && (w.Bounds.Starts != 11 || w.Bounds.Capacity != 2 ||
			w.Bounds.WindowMillis != (29*60*1000)) {
			t.Fatalf("Review not bounded by its sources: %+v", w.Bounds)
		}
		shared.perform(w)
	}
	shared.accept(shared.inspect(id), true)
	for name, change := range map[string]func(*v1.Review, *v1.Invocation){
		"its own Engineer":  func(r *v1.Review, i *v1.Invocation) { r.Execution, i.Id = "beta-engineer", "beta-engineer" },
		"another role":      func(_ *v1.Review, i *v1.Invocation) { i.Role = "Engineer" },
		"another revision":  func(_ *v1.Review, i *v1.Invocation) { i.Base = strings.Repeat("1", 40) },
		"another subject":   func(_ *v1.Review, i *v1.Invocation) { i.Subject.Id = "beta-candidate" },
		"unbounded":         func(r *v1.Review, _ *v1.Invocation) { r.Stage = "" },
		"unsealed":          func(r *v1.Review, _ *v1.Invocation) { r.Sealed = 0 },
		"unknown execution": func(r *v1.Review, _ *v1.Invocation) { r.Execution = "nobody" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := shared.fork(t)
			change(p.in.Evidence.Reviews[0], p.in.Evidence.Invocations[0])
			p.accept(p.inspect(id), false)
		})
	}
}

// A rejecting Review joins the same correction as a failed check.
func TestReviewDefectJoinsTheCorrection(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	a, b := p.accepted("alpha", p.emitter()), p.accepted("beta", p.reader())
	p.assemble(p.plan("batch-1", a, b))
	for _, w := range p.request(acceptance.Ref{Candidate: "batch-1"}, "shipper").Started {
		if w.Kind == acceptance.KindReview {
			p.judge(w, v1.Conclusion_CONCLUSION_CHANGES_REQUESTED)
			p.in.Evidence.Reviews[0].Blockers = []string{"defect-1"}
			p.in.Evidence.Findings = []*v1.Finding{{
				Id: "defect-1", Claim: &v1.Claim{Failure: "absent note", Anchor: "show", Reproduce: "./show"},
			}}
		} else {
			p.perform(w)
		}
		p.settle(w)
	}
	if len(p.ledger.Corrections) != 1 {
		t.Fatalf("one combination reached %d Engineers", len(p.ledger.Corrections))
	}
	causes := p.ledger.Corrections[0].Causes
	if len(causes) != 2 || !slices.Equal(causes[1].Findings, []string{"defect-1"}) ||
		!strings.Contains(causes[1].Detail, "./show") {
		t.Fatalf("causes %+v", causes)
	}
}

// A mandate that ended while checks ran leaves the result as history.
func TestClosedDesignGetsNoCorrection(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	a, b := p.accepted("alpha", p.emitter()), p.accepted("beta", p.reader())
	p.assemble(p.plan("batch-1", a, b))
	id := acceptance.Ref{Candidate: "batch-1"}
	works := p.request(id, "shipper").Started
	for _, w := range works {
		p.perform(w)
	}
	a.Delivered = &v1.Fulfillment{Explanation: "accepted another way"}
	for _, w := range works {
		if s := p.settle(w); s.Work.Stale == "" || s.Correction != "" {
			t.Fatalf("a closed Design was given work: %+v", s)
		}
	}
	a.Observations = append(a.Observations, &v1.Observation{
		Id: "hosted/1", Origin: "hosted", Revision: a.Candidates[0].Revision, ExitCode: proto.Int32(1),
		Evidence: &v1.Evidence{Subject: &v1.Subject{Id: "alpha-candidate"}},
	})
	if got, err := p.ledger.Advise(t.Context(), p.in, ref(a), "hosted/1", p.now); err != nil || got != "" {
		t.Fatalf("Advise = %q, %v", got, err)
	}
	if len(p.ledger.Corrections) != 0 || len(p.inspect(ref(a)).Advisories) != 1 {
		t.Fatalf("late facts gave %+v", p.ledger.Corrections)
	}
}

// Designs in different environments each keep their own obligation, and the tighter limits govern.
func TestEnvironmentsAndLimitsStayDistinct(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	a, b := p.accepted("alpha", p.emitter()), p.accepted("beta", p.reader())
	b.Environment.Version = "environment-2"
	b.Attempts[0].Manifest.Environment = "environment-2"
	b.Agreements[0].CheckTimeoutSeconds = 30
	p.assemble(p.plan("batch-1", a, b))
	id := acceptance.Ref{Candidate: "batch-1"}
	before := p.inspect(id)
	seen := map[string]int{}
	for _, w := range p.request(id, "shipper").Started {
		if w.Kind == acceptance.KindReview {
			continue
		}
		seen[string(w.Kind)+" "+w.Obligation.Environment]++
		if want := w.Obligation.Environment == "environment-2" && w.Kind == acceptance.KindCheck; want !=
			(w.Obligation.TimeoutSeconds == 30) {
			t.Fatalf("limit %d in %s", w.Obligation.TimeoutSeconds, w.Obligation.Environment)
		}
	}
	if len(seen) != 4 {
		t.Fatalf("started %v", seen)
	}
	// Tuning a limit leaves the subject and its evidence alone.
	b.Agreements[0].CheckTimeoutSeconds = 60
	if after := p.inspect(id); after.Key != before.Key {
		t.Fatal("a check timeout changed the subject")
	}
}

// A retained amendment keeps a Candidate accepted and still makes it a different subject. Nothing approved, judged or
// combined under the earlier agreement carries over by itself.
func TestRetainedAmendmentIsAnotherSubject(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	a, b := p.accepted("alpha", p.emitter()), p.accepted("beta", p.reader())
	c := p.design("gamma", p.change(p.base, map[string]string{"guide": "new guide\n"}))
	p.assemble(p.plan("batch-1", a, b))
	approved, open := p.inspect(ref(a)), p.inspect(ref(c))
	if err := p.ledger.Equate(t.Context(), p.in, acceptance.Equivalence{
		Subject: ref(c), Key: open.Key, Obligation: open.Subject.Obligations[0].ID,
		Observation: "check/beta-candidate/0", Revision: b.Candidates[0].Revision, Author: "engineer",
		Claims: []acceptance.Claim{{Assertion: "the emitter names the record", Explanation: "same emitter"}},
	}); err != nil {
		t.Fatal(err)
	}
	if got := item(p.inspect(ref(c)), acceptance.KindCheck); got.Applicability != acceptance.Equivalent {
		t.Fatalf("judgment ignored: %+v", got)
	}

	// An unrelated write advances only the store version.
	p.in.Designs[0].Version++
	if r := p.inspect(ref(a)); r.Key != approved.Key || r.Subject.Sources[0].Version != 8 {
		t.Fatalf("store version changed the subject: %+v", r.Subject.Sources[0])
	}
	p.accept(p.inspect(acceptance.Ref{Candidate: "batch-1"}), false)

	for _, d := range []*v1.Design{a, c} {
		d.Agreements = append(d.Agreements, proto.CloneOf(d.Agreements[0]))
		d.Generation, d.Candidates[0].RetainedGeneration = 2, 2
	}
	retained := p.inspect(ref(a))
	p.accept(retained, true)
	if retained.Key == approved.Key {
		t.Fatal("the agreement's generation is not pinned")
	}
	_, err := p.ledger.Authorize(t.Context(), p.in, ref(a), approved.Key, p.base)
	p.refused(err, acceptance.ErrStale)
	if got := item(p.inspect(acceptance.Ref{Candidate: "batch-1"}), acceptance.KindSource); got.Standing !=
		acceptance.Superseded {
		t.Fatalf("a combination of the earlier agreement stands: %+v", got)
	}
	if got := item(p.inspect(ref(c)), acceptance.KindCheck); got.Standing != acceptance.Missing {
		t.Fatalf("a judgment outlived its subject: %+v", got)
	}
}

// A failure needs a decision first, so nothing else is spent on that subject.
func TestFailureStopsFurtherWork(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	d := p.design("alpha", p.emitter(), "false")
	p.check(d, 0)
	got := p.request(ref(d), "shipper")
	if len(got.Started) != 0 || item(got.Report, acceptance.KindReview).Standing != acceptance.Missing {
		t.Fatalf("a failed Candidate started %+v", got.Started)
	}
}

// The check still establishes what it ran. The request it answered belonged to the earlier agreement.
func TestResultForEarlierAgreementIsLate(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	d := p.design("alpha", p.emitter())
	w := p.request(ref(d), "engineer").Started[0]
	d.Agreements = append(d.Agreements, proto.CloneOf(d.Agreements[0]))
	d.Generation, d.Candidates[0].RetainedGeneration = 2, 2
	p.check(d, 0)
	if s := p.settle(w); s.Work.Stale == "" || item(s.Report, acceptance.KindCheck).Standing != acceptance.Satisfied {
		t.Fatalf("settled %+v", s)
	}
}
