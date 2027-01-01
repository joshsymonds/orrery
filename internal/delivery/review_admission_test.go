package delivery

import (
	"strings"
	"testing"
	"time"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

func TestReviewNoAssignmentBudget(t *testing.T) {
	s, r := blockedCorrection()
	r.Sealed = 0
	r.Stage = materiality
	task := &v1.ReviewTask{}
	for n := range 100 {
		task.Verdicts = append(
			task.Verdicts,
			&v1.Verdict{Finding: time.Unix(int64(n), 0).String(), Result: "investigate"},
		)
	}
	s.adjudicate(r, task, time.Now())
	if len(r.Assignments) != 100 || r.Stage != verification || r.Sealed != 0 {
		t.Fatal("verification denied", len(r.Assignments), r.Gap)
	}
}
func TestUnlaunchedDiscoveryCostsNoPass(t *testing.T) {
	s, r := blockedCorrection()
	s.Reviews = []*v1.Review{r}
	r.Discovered = []string{"render"}
	if _, used := s.priorReview("render"); used != 0 {
		t.Fatal("unused plan charged", used)
	}
}

func TestRejectUnsupportedInvestigation(t *testing.T) {
	for _, q := range []string{
		`{"question":"","gap":"x","groups":[0,1],"focus":[0,0]}`,
		`{"question":"why","gap":"","groups":[0,1],"focus":[0,0]}`,
		`{"question":"why","gap":"x","groups":[0,0],"focus":[0,0]}`,
		`{"question":"why","gap":"x","groups":[0,2],"focus":[0,0]}`,
		`{"question":"why","gap":"x","groups":[0,1],"focus":[0,1]}`,
		`{"question":"why","gap":"x","groups":[0,1]}`,
	} {
		s, r := blockedCorrection()
		r.Sealed = 0
		r.Stage = mapping
		r.Gap = ""
		g := &v1.ReviewGroup{Primary: []*v1.SourceRange{{Path: "a"}}}
		r.Plan = &v1.ReviewPlan{Groups: []*v1.ReviewGroup{g, g}}
		s.mapped(r, &v1.Invocation{Summary: `{"summary":"coverage","investigations":[` + q + `]}`}, time.Now())
		if r.Sealed == 0 || r.Gap == "" || len(r.Assignments) != 0 {
			t.Error(q, r)
		}
	}
}

func TestDiscoveryOnProductionCode(t *testing.T) {
	s, r := blockedCorrection()
	r.Plan = &v1.ReviewPlan{Groups: []*v1.ReviewGroup{
		{Primary: []*v1.SourceRange{{Path: "render.go"}}},
		{Primary: []*v1.SourceRange{{Path: "client.ts"}}},
	}}
	s.discover(r, nil)
	for group := range r.Plan.Groups {
		var scopes []string
		for _, id := range r.Assignments {
			task := s.invocation(id).ReviewTask
			if len(task.Groups) == 1 && int(task.Groups[0]) == group {
				scopes = append(scopes, task.Scope)
			}
		}
		joined := strings.Join(scopes, " ")
		for _, want := range []string{"conformance", "rigidity", "protective controls", "performance", "test parsimony"} {
			if !strings.Contains(joined, want) {
				t.Errorf("group %d missing %s among %v", group, want, scopes)
			}
		}
		if len(scopes) != 5 {
			t.Errorf("group %d got %d specialists", group, len(scopes))
		}
	}
}

func TestStaticReview(t *testing.T) {
	s, r := blockedCorrection()
	r.Sealed = 0
	r.Stage = materiality
	s.adjudicate(r, &v1.ReviewTask{Verdicts: []*v1.Verdict{{Finding: "minor", Result: "advisory"}}}, time.Now())
	if r.Stage != decision {
		t.Errorf("advice triggered %s", r.Stage)
	}
	for _, stage := range []string{mapping, discovery, materiality, verification, assessment, decision, convergence, closure} {
		r.Stage = stage
		task := s.task(r, stage, nil, nil)
		i := s.invocation(r.Assignments[len(r.Assignments)-1])
		if projectRole(i) {
			t.Errorf("%s prepares project", stage)
		}
		err := new(
			Controller,
		).reviewAction(t.Context(), s, i, &v1.ActRequest{Action: &v1.ActRequest_Capture{Capture: &v1.Capture{}}}, &v1.ActResponse{})
		if err == nil || task.Captures != 0 {
			t.Errorf("%s reached executor", stage)
		}
	}
}

func TestHistoricalChecksDoNotGateReview(t *testing.T) {
	s, r := blockedCorrection()
	s.agreement().Checks = []string{"obsolete"}
	k := s.candidate(r.Candidate)
	r.Conclusion = v1.Conclusion_CONCLUSION_ACCEPTED
	if !s.reviewAccepted(k) {
		t.Fatal("historical command blocked acceptance")
	}
}

func TestMaterialityDirectAndSelective(t *testing.T) {
	s, r := blockedCorrection()
	r.Sealed, r.Gap, r.Stage, r.Blockers = 0, "", materiality, nil
	r.Findings = []string{"original", "same", "different", "unclear"}
	s.Findings = append(s.Findings, &v1.Finding{Id: "same"}, &v1.Finding{Id: "different"}, &v1.Finding{Id: "unclear"})
	m := s.task(r, "impact", nil, r.Findings)
	for _, v := range []*v1.Verdict{
		{Finding: "original", Result: correctClaim, Expected: "retain the queue", Evidence: "impact"},
		{Finding: "same", Result: correctClaim, Evidence: "same failure", SameAs: "original"},
		{Finding: "different", Result: "observe", Evidence: "measure latency with a cold cache"},
		{Finding: "unclear", Result: "investigate", Evidence: "is the queue reachable after restart?"},
	} {
		v.Rating = &v1.ReviewRating{Impact: 2, Frequency: 2, Reach: 1, Persistence: 1}
		if err := s.verdict(m, v); err != nil {
			t.Fatal(err)
		}
	}
	s.adjudicate(r, m, time.Now())
	if len(r.Assignments) != 2 || s.finding("same").DuplicateOf != "original" || len(r.Blockers) != 1 ||
		r.Blockers[0] != "original" {
		t.Fatal(r)
	}
	i := s.invocation(r.Assignments[1])
	if i.ReviewTask.Stage != verification || i.ReviewTask.Claims[0] != "unclear" {
		t.Fatal(i)
	}
	if err := s.verdict(
		i.ReviewTask,
		&v1.Verdict{Finding: "unclear", Result: "observe", Evidence: "restart and compare queue state"},
	); err != nil {
		t.Fatal(err)
	}
	i.State, i.Summary, i.Status, i.ReviewTask.Sealed = ended, "trace", "done", 1
	s.advance(r, time.Now())
	if r.Stage != experiment || len(r.Assignments) != 3 {
		t.Fatal("expected one batch", r)
	}
	exp := s.invocation(r.Assignments[2])
	if len(exp.ReviewTask.Claims) != 2 || !projectRole(exp) {
		t.Fatal(exp)
	}
	if err := s.verdict(
		exp.ReviewTask,
		&v1.Verdict{Finding: "original", Result: "observed", Evidence: "missing"},
	); err == nil {
		t.Fatal("unattributed evidence")
	}
}

func TestDirectBlockersNeedNoVerification(t *testing.T) {
	s, r := blockedCorrection()
	r.Sealed, r.Stage, r.Blockers = 0, materiality, nil
	s.adjudicate(
		r,
		&v1.ReviewTask{Verdicts: []*v1.Verdict{{Finding: "original", Result: blockingClaim, Evidence: "source proof"}}},
		time.Now(),
	)
	if r.Stage != decision || len(r.Assignments) != 1 || len(r.Blockers) != 1 {
		t.Fatal(r)
	}
}

func TestClosureObservation(t *testing.T) {
	for _, result := range []string{"gap", "observed"} {
		s, r := blockedCorrection()
		r.Sealed = 0
		s.finalTask(r, closure, time.Now())
		task := s.invocation(r.Execution)
		task.Status = inconclusive
		task.ReviewTask.Verdicts = []*v1.Verdict{{Finding: "original", Result: observeClaim}}
		s.conclude(r, task, time.Now())
		if r.Stage != experiment {
			t.Fatal("missing closure experiment")
		}
		batch := s.invocation(r.Assignments[1]).ReviewTask
		batch.Verdicts = []*v1.Verdict{{Finding: "original", Result: result}}
		s.measured(r, batch, time.Now())
		if result == claimGap {
			if r.Sealed == 0 {
				t.Fatal("essential measurement missing but still open")
			}
			continue
		}
		if r.Stage != closure || r.Execution == task.Id {
			t.Fatal("did not reassess closure")
		}
		next := s.invocation(r.Execution)
		next.ReviewTask.Verdicts = task.ReviewTask.Verdicts
		s.conclude(r, next, time.Now())
		if r.Sealed == 0 || len(r.Assignments) != 3 {
			t.Fatal("repeated measurement")
		}
	}
}

func TestExperimentOrdersProbes(t *testing.T) {
	s, r := blockedCorrection()
	r.Sealed = 0
	s.measure(r, []string{"original"})
	worker := s.invocation(r.Assignments[0])
	s.Attempts = append(s.Attempts, &v1.CommandAttempt{Actor: worker.Id, Origin: workspaceCapture})
	request := &v1.ActRequest{Action: &v1.ActRequest_Capture{Capture: &v1.Capture{}}}
	err := new(Controller).reviewAction(t.Context(), s, worker, request, &v1.ActResponse{})
	if err == nil || worker.ReviewTask.Captures != 0 {
		t.Fatal("accepted overlapping probe", err)
	}
}

func TestConvergenceCannotRestartDiscovery(t *testing.T) {
	s, r := blockedCorrection()
	r.Sealed = 0
	r.Gap = ""
	r.Delta = &v1.ReviewPlan{Groups: []*v1.ReviewGroup{{}, {}}}
	s.converge(r)
	if len(r.Assignments) != 2 {
		t.Fatal("expected parallel delta review", r)
	}
	for _, id := range r.Assignments {
		i := s.invocation(id)
		i.State, i.Status, i.Summary = ended, done, "covered"
		i.ReviewTask.Sealed = 123
	}
	s.advance(r, time.Now())
	i := s.invocation(r.Execution)
	g := &v1.DiscoveryGrant{Candidate: "new", Risk: "new retry policy changes cancellation", Groups: []uint32{1}}
	if new(Controller).reviewAction(t.Context(), s, i, &v1.ActRequest{
		Action: &v1.ActRequest_Discovery{Discovery: g},
	}, nil) == nil {
		t.Fatal("closure expanded the frozen ledger")
	}
	i.Status = inconclusive
	i.Summary = "contract owner must decide"
	i.ReviewTask.Verdicts = []*v1.Verdict{{Finding: "original", Result: claimGap, Evidence: "contract ambiguous"}}
	s.conclude(r, i, time.Now())
	if s.lastReview(s.candidate("new")) != r || r.Conclusion != v1.Conclusion_CONCLUSION_INCONCLUSIVE ||
		!strings.Contains(r.Gap, i.Summary) {
		t.Fatal("missing Director decision", r)
	}
}

func TestInterruptedClosureAfterTwoPasses(t *testing.T) {
	s, r := blockedCorrection()
	r.Discovered = []string{"render"}
	r.Stage = closure
	r.Execution = s.Reviews[0].Execution
	s.invocation(r.Execution).Stopped = true
	if err := s.authorizeDiscovery(&v1.DiscoveryGrant{Candidate: "new", Risk: "interrupted"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	next := s.lastReview(s.candidate("new"))
	if next == r || len(next.Discovered) > 0 || next.Prior[0] != "old" {
		t.Fatal(next)
	}
}

func TestIndependentCorrectionAssignments(t *testing.T) {
	s, r := blockedCorrection()
	k := s.candidate("new")
	k.Assembler = "render"
	ch := s.change("render")
	ch.Commission.Owned = []string{"src/"}
	s.assign(ch, "work")
	s.invocation(ch.Engineer).State = ended
	r.Stage = materiality
	r.Blockers = nil
	r.Sealed = 0
	task := s.task(r, "assess", nil, []string{"zero", "original"})
	for n, id := range task.Claims {
		v := &v1.Verdict{Finding: id, Result: correctClaim, Expected: "fix " + id, Owned: []string{"elsewhere"}}
		if s.validateRoute(k, task, v) == nil {
			t.Fatal("escaped Change")
		}
		v.Owned = []string{"src/" + id}
		task.Verdicts = append(task.Verdicts, v)
		if n == 0 &&
			s.validateRoute(
				k,
				task,
				&v1.Verdict{Finding: "original", Result: correctClaim, Owned: []string{"src/"}},
			) == nil {
			t.Fatal("overlapping writers")
		}
	}
	s.adjudicate(r, task, time.Now())
	if len(s.Assignments) != 0 || r.Stage != scopeStage {
		t.Fatal("premature correction", r)
	}
	for _, id := range r.Assignments {
		if peer := s.invocation(id); peer.ReviewTask.Stage == scopeStage {
			sealScopeReport(peer)
		}
	}
	s.advance(r, time.Now())
	if len(s.Assignments) != 2 || r.Conclusion != v1.Conclusion_CONCLUSION_CHANGES_REQUESTED {
		t.Fatal(r, s.Assignments)
	}
	for _, a := range s.Assignments {
		w := s.invocation(a.Execution)
		if w.Recipient != ch.Engineer || w.Base != "new" || !s.authorized(w) {
			t.Fatal(w)
		}
	}
}

func TestGrantAfterSupersededClosure(t *testing.T) {
	s, r := blockedCorrection()
	prior := s.Reviews[0]
	prior.Gap = "superseded"
	prior.Prior = []string{"base"}
	s.invocation(prior.Execution).Stopped = true
	s.Reviews = append([]*v1.Review{{Candidate: "old", Stage: discovery, Discovered: []string{"render"}}}, s.Reviews...)
	if err := s.authorizeDiscovery(
		&v1.DiscoveryGrant{Candidate: "new", Risk: "complete interrupted delta"},
		time.Now(),
	); err != nil {
		t.Fatal(err)
	}
	next := s.lastReview(s.candidate("new"))
	if next == r || len(next.Discovered) > 0 || next.Prior[0] != "base" || len(next.Blockers) != 2 {
		t.Fatal(next)
	}
}

func TestDiscoveryInterruptionReplacesOnlyMissingWork(t *testing.T) {
	s, r := blockedCorrection()
	r.Discovered = []string{"render"}
	r.Plan = &v1.ReviewPlan{Groups: []*v1.ReviewGroup{{}}}
	s.discover(r, nil)
	for _, id := range r.Assignments {
		i := s.invocation(id)
		i.State, i.Status, i.Summary, i.ReviewTask.Sealed = ended, done, "complete", 101
	}
	f := s.finding("original")
	f.Actor = r.Assignments[1]
	r.Findings = []string{f.Id}
	s.invocation(r.Assignments[0]).Stopped = true
	before := len(s.Invocations)
	if err := s.authorizeDiscovery(
		&v1.DiscoveryGrant{Candidate: "new", Risk: "lost one peer"},
		time.Now(),
	); err != nil {
		t.Fatal(err)
	}
	next, used := s.priorReview("render")
	if used != 2 || len(s.Invocations) != before+1 || len(next.Assignments) != 5 || len(next.Findings) != 1 ||
		next.Findings[0] != f.Id {
		t.Fatal(next)
	}
}

func TestFocusedRepairStopsOnUnchangedRevision(t *testing.T) {
	s, r := blockedCorrection()
	k := s.candidate("new")
	k.Assembler = "render"
	s.assign(s.change("render"), "work")
	s.invocation(s.change("render").Engineer).State = ended
	r.Stage = closure
	r.Sealed = 0
	task := s.task(r, "check", nil, r.Blockers)
	i := s.invocation(r.Execution)
	i.Status = changesRequested
	task.Verdicts = []*v1.Verdict{{Finding: "original", Result: "remaining"}}
	s.conclude(r, i, time.Now())
	if !r.TargetedRepair || r.Conclusion != v1.Conclusion_CONCLUSION_CHANGES_REQUESTED ||
		s.finding("original").CorrectionActor != i.Id {
		t.Fatal(r)
	}
	s.beginReview(k, "engineer", "", time.Now())
	next := s.lastReview(k)
	next.Stage = closure
	nextTask := s.task(next, "check", nil, next.Blockers)
	nextTask.Verdicts = task.Verdicts
	lead := s.invocation(next.Execution)
	lead.Status = changesRequested
	if s.resolveDelta(next, lead, time.Now()) {
		t.Fatal("unchanged revision sent back")
	}
}

func TestClosureContinuesWhileActionable(t *testing.T) {
	s, r := blockedCorrection()
	k := s.candidate("new")
	k.Assembler = "render"
	s.assign(s.change("render"), "work")
	s.invocation(s.change("render").Engineer).State = ended
	r.Stage, r.TargetedRepair, r.Sealed = closure, true, 0
	task := s.task(r, "check", nil, r.Blockers)
	i := s.invocation(r.Execution)
	i.Status = changesRequested
	task.Verdicts = []*v1.Verdict{
		{Finding: "original", Result: remainingClaim, Evidence: "null now works but zero still fails"},
	}
	route := &v1.Correction{Finding: "original", Change: "render"}
	task.Verdicts[0].Result = fixedClaim
	if s.stageRoute(i, route) == nil {
		t.Fatal("routed a fixed verdict")
	}
	task.Verdicts[0].Result = remainingClaim
	if err := s.stageRoute(i, route); err != nil {
		t.Fatal(err)
	}
	if s.stageRoute(i, route) == nil {
		t.Fatal("routed twice")
	}
	s.conclude(r, i, time.Now())
	if r.Conclusion != v1.Conclusion_CONCLUSION_CHANGES_REQUESTED || s.finding("original").CorrectionActor != i.Id ||
		s.invocation(s.change("render").Engineer).Cause != "correction" || len(s.Findings) != 2 {
		t.Fatal("lost actionable correction", r)
	}
}
