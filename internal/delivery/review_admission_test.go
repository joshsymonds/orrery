package delivery

import (
	"strings"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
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
		if len(scopes) != 4 {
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
	for _, stage := range []string{mapping, discovery, materiality, verification, assessment, decision, closure} {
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
	if !s.accepted(k) {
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
		{Finding: "original", Result: blockingClaim, Evidence: "impact"},
		{Finding: "same", Result: blockingClaim, Evidence: "same failure", SameAs: "original"},
		{Finding: "different", Result: "observe", Evidence: "measure latency with a cold cache"},
		{Finding: "unclear", Result: "investigate", Evidence: "is the queue reachable after restart?"},
	} {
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
