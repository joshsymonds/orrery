package delivery

import (
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/brief"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/portable"
)

func partialClosure() (*state, *v1.Review) {
	s, _ := blockedCorrection()
	s.Reviews = s.Reviews[:1]
	r := s.Reviews[0]
	r.TargetedRepair = true
	r.Blockers = append(r.Blockers, "lane")
	s.Findings = append(s.Findings, &v1.Finding{Id: "lane", CorrectionChange: "render"})
	i := s.invocation(r.Execution)
	i.Status = changesRequested
	i.ReviewTask.Claims = slices.Clone(r.Blockers)
	i.ReviewTask.Verdicts = []*v1.Verdict{
		{Finding: "original", Result: fixedClaim, Evidence: "correct rounding"},
		{Finding: "lane", Result: "remaining", Evidence: "missing release"},
	}
	return s, r
}

func TestCarryClosure(t *testing.T) {
	s, r := partialClosure()
	before := proto.CloneOf(r)
	now := time.UnixMilli(500)
	s.beginReview(s.candidate("new"), "engineer", "", now)
	next := s.Reviews[1]
	next.Delta = &v1.ReviewPlan{}
	c := &Controller{now: func() time.Time { return now }}
	c.plan(t.Context(), s, next)
	if next.Stage != closure || !slices.Equal(next.Blockers, []string{"lane", "zero"}) || !proto.Equal(before, r) {
		t.Fatal(next)
	}
	i := s.invocation(next.Execution)
	v := &v1.Verdict{Finding: "original", Result: "remaining"}
	submit := func() error {
		return c.reviewAction(t.Context(), s, i, &v1.ActRequest{Action: &v1.ActRequest_Verdict{Verdict: v}}, nil)
	}
	if submit() == nil {
		t.Fatal("reopened without evidence")
	}
	v.Evidence = "new branch in render.go:13 skips rounding"
	if err := submit(); err != nil || !slices.Contains(next.Blockers, "original") || submit() == nil {
		t.Fatal(err, next)
	}
}

func TestCarrySameRevision(t *testing.T) {
	s, r := partialClosure()
	s.Changes[0].Candidate = "old"
	if !s.resumeReview(r, "check lane", time.Now()) {
		t.Fatal("no retry")
	}
	next := s.Reviews[1]
	next.Delta = &v1.ReviewPlan{}
	s.converge(next)
	i := s.invocation(next.Execution)
	if !slices.Equal(i.ReviewTask.Claims, []string{"lane"}) {
		t.Fatal(i)
	}
	v := &v1.Verdict{Finding: "original", Result: remainingClaim, Evidence: "second opinion"}
	m := &v1.ActRequest{Action: &v1.ActRequest_Verdict{Verdict: v}}
	err := new(Controller).reviewAction(t.Context(), s, i, m, nil)
	if err == nil {
		t.Fatal("reopened on unchanged code")
	}
}

func TestCarrySibling(t *testing.T) {
	s, r := partialClosure()
	s.candidate("old").Assembler = "render"
	r.Conclusion = v1.Conclusion_CONCLUSION_CHANGES_REQUESTED
	s.finding("original").CorrectionChange = "input"
	if !s.pendingCorrections("render", []string{"render"}) {
		t.Fatal("fixed contribution omitted")
	}
	s.Changes = append(s.Changes, &v1.Change{Commission: &v1.Commission{Id: "input"}, Phase: reviewing})
	if s.pendingCorrections("render", []string{"render", "input"}) {
		t.Fatal("waiting for fixed input")
	}
	s.invocation(r.Execution).ReviewTask.Verdicts = s.invocation(r.Execution).ReviewTask.Verdicts[:1]
	if !s.pendingCorrections("render", []string{"render", "input"}) {
		t.Fatal("trusted partial ledger")
	}
}

func TestGuideReplacement(t *testing.T) {
	s := sampleState()
	ch := &v1.Change{Commission: &v1.Commission{Id: "render"}, Generation: 1}
	s.Changes = []*v1.Change{ch}
	s.assign(ch, "start")
	e := s.invocation(ch.Engineer)
	e.State = running
	d := s.enqueue(director, "start", "base", subject(designKind, "d"))
	c := &Controller{now: time.Now}
	const text = "Integration owns full checks on merge"
	m := &v1.ActRequest{
		OperationId: "checks",
		Action:      &v1.ActRequest_Guide{Guide: &v1.Guidance{Change: "render", Detail: text}},
	}
	if c.act(t.Context(), s, e, m, nil) == nil {
		t.Fatal("Engineer issued guidance")
	}
	if err := c.act(t.Context(), s, d, m, nil); err != nil {
		t.Fatal(err)
	}
	c.decisionHistory(s, d, m)
	if len(s.Notices) != 1 || !strings.Contains(brief.Notice(s.Design, s.Notices[0]), text) {
		t.Fatal(s.Notices)
	}
	s.Notices[0].Acknowledged = true
	e.State = ended
	s.assign(ch, "replacement")
	if !strings.Contains(brief.Prompt(s.Design, s.invocation(ch.Engineer)), text) || len(s.Findings) != 0 {
		t.Fatal("lost guidance")
	}
}

func TestCarryPortableReturn(t *testing.T) {
	f := newCheckFixture(t, "true")
	s := f.state(t)
	ctx := t.Context()
	repo := s.agreement().Repository
	k := s.Candidates[0]
	roleGit(
		t,
		repo,
		"-c",
		"user.name=Example",
		"-c",
		"user.email=test@example.test",
		"commit",
		"--allow-empty",
		"-m",
		"late",
	)
	e := s.Invocations[0]
	e.Generation, e.State, e.Status, e.Revision = 1, ended, ready, strings.TrimSpace(
		roleGit(t, repo, "rev-parse", "HEAD"),
	)
	k.Constituents = map[string]string{"render": k.Revision}
	s.Findings = []*v1.Finding{{Id: "wrong"}}
	s.correctionBatch(&v1.Invocation{Id: "review", ReviewTask: &v1.ReviewTask{}}, k, []string{"wrong"})
	next := s.invocation(s.Changes[0].Engineer)
	to := localSource(t.TempDir() + "/fresh")
	if err := portable.Copy(ctx, localSource(repo), to, next.Base); err != nil {
		t.Fatal(err)
	}
	if err := f.sendInputs(ctx, s, next, to); err != nil {
		t.Fatal(err)
	}
	if next.Base != k.Revision || !strings.Contains(brief.Prompt(s.Design, next), e.Revision) {
		t.Fatal("missing pending return or replaced reviewed base")
	}
	if got, err := roleCommand(
		ctx,
		to,
		"rev-parse",
		"--verify",
		e.Revision+"^{commit}",
	); err != nil ||
		got != e.Revision {
		t.Fatal(got, err)
	}
}

func TestCarryUpgrade(t *testing.T) {
	s, prior := partialClosure()
	s.beginReview(s.candidate("new"), "engineer", "", time.UnixMilli(500))
	old := s.Reviews[1]
	old.Blockers = slices.Clone(prior.Blockers)
	old.Carried = nil
	old.Sealed = 600
	old.Conclusion = v1.Conclusion_CONCLUSION_INCONCLUSIVE
	next := s.recoverRetest(old, time.UnixMilli(700))
	if next == nil || !next.TargetedRepair || next.Carried["original"] != prior.Execution ||
		!slices.Equal(next.Blockers, []string{"lane", "zero"}) {
		t.Fatal(next)
	}
}

func TestCarryMeasurement(t *testing.T) {
	s, r := partialClosure()
	s.Changes[0].Candidate = r.Candidate
	r.Sealed = 0
	lead := s.invocation(r.Execution)
	lead.Status = inconclusive
	lead.ReviewTask.Verdicts[1].Result = observeClaim
	s.conclude(r, lead, time.Now())
	if r.Stage != experiment {
		t.Fatal(r.Stage)
	}
	s.measured(r, &v1.ReviewTask{Verdicts: []*v1.Verdict{{Finding: "lane", Result: observedResult}}}, time.Now())
	if !slices.Equal(s.invocation(r.Execution).ReviewTask.Claims, []string{"lane"}) ||
		r.Carried["original"] != lead.Id {
		t.Fatal("measurement reopened settled items")
	}
}

func TestCarryPastMateriality(t *testing.T) {
	s, prior := partialClosure()
	s.finding("original").CorrectionChange = "input"
	s.Changes = append(s.Changes, &v1.Change{Commission: &v1.Commission{Id: "input"}, Phase: blocked})
	s.candidate("new").Assembler = "render"
	s.Findings = append(s.Findings, &v1.Finding{Id: "other", CorrectionChange: "render", CorrectionActor: "lead"})
	r := &v1.Review{Candidate: "new", Prior: []string{"old"}, Generation: 1, Stage: materiality, Execution: "lead",
		Started: 500, Sealed: 600, Conclusion: v1.Conclusion_CONCLUSION_CHANGES_REQUESTED,
		Blockers: []string{"original", "lane", "other"}}
	s.Reviews = append(s.Reviews, r)
	before := proto.CloneOf(r)
	if s.pendingCorrections("render", []string{"render", "input"}) {
		t.Fatal("waiting on the previous wave")
	}
	next := new(v1.Review)
	s.inheritClosure(next, r)
	if !slices.Equal(next.Blockers, []string{"lane", "other"}) || next.Carried["original"] != prior.Execution ||
		!proto.Equal(before, r) {
		t.Fatal(next)
	}
	s.finding("other").CorrectionChange = "input"
	if !s.pendingCorrections("render", []string{"render", "input"}) {
		t.Fatal("skipped new correction")
	}
}

func TestDirectorResumesRemainingClosure(t *testing.T) {
	s, r := partialClosure()
	s.Findings = s.Findings[:1]
	s.Findings = append(
		s.Findings,
		&v1.Finding{Id: "lane", Claim: &v1.Claim{Failure: "unread missing"}, CorrectionChange: "render"},
	)
	ch := s.change("render")
	ch.Candidate = "old"
	s.assign(ch, "work")
	s.invocation(ch.Engineer).State = ended
	route := func(id string) error {
		return s.correct(s.Invocations[0], &v1.Correction{Finding: id, Change: "render"})
	}
	if route("original") == nil {
		t.Fatal("fixed verdict reopened")
	}
	if err := route("lane"); err != nil {
		t.Fatal(err)
	}
	if route("lane") == nil || s.invocation(ch.Engineer).Base != "old" {
		t.Fatal("duplicate or wrong base")
	}
	ch.Candidate = "new"
	s.beginReview(s.candidate("new"), ch.Engineer, "", time.Now())
	next := s.Reviews[1]
	next.Delta = &v1.ReviewPlan{}
	c := &Controller{now: time.Now}
	c.plan(t.Context(), s, next)
	if next.Stage != closure || !slices.Equal(next.Blockers, []string{"lane"}) ||
		next.Carried["original"] != r.Execution ||
		len(s.Findings) != 2 {
		t.Fatal(next)
	}
}
