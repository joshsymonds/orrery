package acceptance_test

import (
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
	if err := p.ledger.Settle(t.Context(), p.in, first.Started[0].ID, p.now); err == nil {
		t.Fatal("settled a check with no recorded result")
	}
	// The controller runs it under its own check identity and starts its own Review.
	p.check(d, 2)
	p.verdict(d, v1.Conclusion_CONCLUSION_ACCEPTED)
	for _, w := range first.Started {
		p.settle(w)
	}
	p.accept(p.inspect(ref(d)), true)
}

// A running attempt or an open Review is not missing.
func TestRequestJoinsControllerWork(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	d := p.design("alpha", p.emitter())
	d.Attempts = append(d.Attempts, &v1.CommandAttempt{
		Id:        "shipping/alpha-candidate/0",
		Subject:   &v1.Subject{Kind: v1.SubjectKind_SUBJECT_KIND_CANDIDATE, Id: "alpha-candidate"},
		Agreement: 1,
		Actor:     "controller",
		Origin:    "shipping",
		Host:      host,
		Manifest:  &v1.InputManifest{Revision: d.Candidates[0].Revision, Environment: environment},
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

// A check that ran before attempts were recorded still decides for its own Candidate, as it does for the controller. It
// proves nothing about another one, because nobody can say where it ran.
func TestCheckFromBeforeAttemptsWereRecorded(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	revision := p.emitter()
	d := p.accepted("alpha", revision)
	d.Attempts, d.Observations[0].Attempt = nil, ""
	p.accept(p.inspect(ref(d)), true)
	p.assemble(p.plan("batch-1", d, p.accepted("beta", p.reader())))
	other := p.design("gamma", revision)
	if got := item(p.inspect(ref(other)), acceptance.KindCheck); got.Standing != acceptance.Missing {
		t.Fatalf("a check without an environment counts for another Candidate: %+v", got)
	}
	d.Observations[0].ExitCode = proto.Int32(1)
	if got := item(p.inspect(ref(d)), acceptance.KindCheck); got.Standing != acceptance.Failed {
		t.Fatalf("the failure stands %s", got.Standing)
	}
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
		p.settle(w)
	}
	r := p.inspect(id)
	p.accept(r, false)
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
			_, err = p.ledger.Integrate(t.Context(), p.in, p.plan("batch-2", a, b), p.now)
			p.refused(err, acceptance.ErrHeld)
			p.accept(p.inspect(ref(a)), true)
		})
	}
}

func TestLegacyReviewStillRequiresAnIndependentBoundedVerdict(t *testing.T) {
	t.Parallel()
	shared := newProject(t)
	a := shared.accepted("alpha", shared.emitter())
	b := shared.accepted("beta", shared.change(shared.base, map[string]string{"guide": "new guide\n"}))
	plan := shared.plan("batch-1", a, b)
	plan.ContinueReview = true
	shared.assemble(plan)
	id := acceptance.Ref{Candidate: "batch-1"}
	for _, w := range shared.request(id, "shipper").Started {
		shared.perform(w)
	}
	shared.accept(shared.inspect(id), true)
	shared.counts(2, 1)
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

// A retained amendment keeps a Candidate accepted and still makes it a different subject. Nothing approved or
// combined under the earlier agreement carries over by itself.
func TestRetainedAmendmentIsAnotherSubject(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	a, b := p.accepted("alpha", p.emitter()), p.accepted("beta", p.reader())
	p.assemble(p.plan("batch-1", a, b))
	approved := p.inspect(ref(a))
	// An unrelated write advances only the store version.
	p.in.Designs[0].Version++
	if r := p.inspect(ref(a)); r.Key != approved.Key || r.Subject.Sources[0].Version != 8 {
		t.Fatalf("store version changed the subject: %+v", r.Subject.Sources[0])
	}
	p.accept(p.inspect(acceptance.Ref{Candidate: "batch-1"}), false)

	a.Agreements = append(a.Agreements, proto.CloneOf(a.Agreements[0]))
	a.Generation, a.Candidates[0].RetainedGeneration = 2, 2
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
