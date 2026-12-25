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
		task.Verdicts = append(task.Verdicts, &v1.Verdict{Finding: time.Unix(int64(n), 0).String(), Result: "advisory"})
	}
	s.verify(r, task, time.Now())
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
