package delivery

import (
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func blockedCorrection() (*state, *v1.Review) {
	s := sampleState()
	s.Changes = []*v1.Change{{Generation: 1, Commission: &v1.Commission{Id: "render"}, Candidate: "new"}}
	for _, id := range []string{"old", "new"} {
		s.Candidates = append(
			s.Candidates,
			&v1.Candidate{Generation: 1, Revision: id, Submission: &v1.Submission{Id: id, Changes: []string{"render"}}},
		)
	}
	d := s.enqueue(director, "Review incomplete", "base", subject(designKind, "d"))
	d.State = ended
	i := s.enqueue(reviewer, closure, "old", subject(candidateKind, "old"))
	i.State, i.Status, i.Summary = ended, inconclusive, "The correction dropped zero"
	i.ReviewTask = &v1.ReviewTask{Stage: closure, Started: 100, Sealed: 200, Deadline: 300}
	s.Reviews = []*v1.Review{
		{
			Candidate:   "old",
			Execution:   i.Id,
			Generation:  1,
			Stage:       closure,
			Started:     100,
			Sealed:      201,
			Deadline:    time.Hour.Milliseconds(),
			Remaining:   42,
			Assignments: []string{i.Id},
			Discovered:  []string{"render"}, Blockers: []string{"original"},
			Conclusion: v1.Conclusion_CONCLUSION_INCONCLUSIVE,
		},
	}
	s.Findings = []*v1.Finding{
		{Id: "original", Claim: &v1.Claim{Failure: "omit null"}},
		{Id: "zero", Generation: 1, Revision: "old", UnixMillis: 250, CorrectionActor: d.Id, CorrectionChange: "render",
			Evidence: &v1.Evidence{Subject: subject(candidateKind, "old"), Text: "Include zero"}},
	}
	s.beginReview(s.candidate("new"), "engineer", "", time.UnixMilli(500))
	r := s.lastReview(s.candidate("new"))
	r.Sealed = 650
	r.Conclusion = v1.Conclusion_CONCLUSION_INCONCLUSIVE
	return s, r
}

func TestRecoverCorrectionOnce(t *testing.T) {
	s, r := blockedCorrection()
	before := proto.CloneOf(r)
	now := time.Unix(10000, 0)
	next := s.recoverRetest(r, now)
	if next == nil || s.recoverRetest(r, now) != nil || !proto.Equal(before, r) {
		t.Fatal("lost or repeated blocked Review")
	}
	c := &Controller{now: func() time.Time { return now }}
	next.Delta = &v1.ReviewPlan{}
	c.plan(t.Context(), s, next)
	if next.Stage != closure || len(next.Assignments) != 1 || next.Remaining != 0 ||
		next.Deadline != 0 ||
		len(next.Discovered) != 0 ||
		len(next.Blockers) != 2 ||
		next.Blockers[0] != "original" ||
		next.Blockers[1] != "zero" {
		t.Fatal(next)
	}
	task := s.invocation(next.Execution).ReviewTask
	task.Verdicts = []*v1.Verdict{{Finding: "original", Result: "fixed"}}
	if closureSatisfied(next, task) {
		t.Fatal("accepted without the routed retest")
	}
}

func TestRetestPreservesHolds(t *testing.T) {
	for name, change := range map[string]func(*state, *v1.Review){
		"paused":         func(s *state, _ *v1.Review) { s.Execution = paused },
		"delivered":      func(s *state, _ *v1.Review) { s.Delivered = &v1.Fulfillment{} },
		"superseded":     func(s *state, _ *v1.Review) { s.Changes[0].Candidate = "replacement" },
		"generation":     func(s *state, _ *v1.Review) { s.Generation++ },
		"unchanged":      func(s *state, _ *v1.Review) { s.Candidates[1].Revision = "old" },
		"interrupted":    func(s *state, _ *v1.Review) { s.Invocations[1].Fault = "timeout" },
		"no return":      func(s *state, _ *v1.Review) { s.Invocations[1].ReviewTask.Sealed = 0 },
		"other revision": func(s *state, _ *v1.Review) { s.Findings[1].Revision = "different" },
		"unrouted":       func(s *state, _ *v1.Review) { s.Findings[1].CorrectionActor = "" },
		"prior issue":    func(s *state, _ *v1.Review) { s.Findings[1].UnixMillis = 120 },
		"wrong change":   func(s *state, _ *v1.Review) { s.Findings[1].CorrectionChange = "elsewhere" },
		"other gap":      func(_ *state, r *v1.Review) { r.Gap = "missing evidence" },
		"discovery":      func(_ *state, r *v1.Review) { r.Discovered = []string{"render"} },
	} {
		t.Run(name, func(t *testing.T) {
			s, r := blockedCorrection()
			change(s, r)
			if s.recoverRetest(r, time.Unix(10000, 0)) != nil {
				t.Fatal("restarted ineligible Review")
			}
		})
	}
}

func TestRetestIgnoresLegacyBudget(t *testing.T) {
	for _, limit := range []string{"starts", "time"} {
		t.Run(limit, func(t *testing.T) {
			s, r := blockedCorrection()
			if limit == "starts" {
				r.Remaining = 0
			} else {
				r.Deadline = r.Sealed + time.Minute.Milliseconds() - 1
			}
			now := time.Unix(10000, 0)
			next := s.recoverRetest(r, now)
			if next == nil {
				t.Fatal("expected a pending recovery")
			}
			c := &Controller{now: func() time.Time { return now }}
			next.Delta = &v1.ReviewPlan{}
			c.plan(t.Context(), s, next)
			if next.Sealed != 0 || len(next.Assignments) != 1 || next.Gap != "" || s.recoverRetest(next, now) != nil {
				t.Fatal("legacy budget prevented retest")
			}
		})
	}
}
