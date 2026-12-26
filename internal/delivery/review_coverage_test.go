package delivery

import (
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func partialDiscovery() (*state, *v1.Review, *v1.Invocation) {
	s, r := blockedCorrection()
	s.Reviews = []*v1.Review{r}
	s.assign(s.change("render"), "work")
	s.invocation(s.change("render").Engineer).State = ended
	r.Gap, r.Conclusion, r.Sealed, r.Blockers = "", v1.Conclusion_CONCLUSION_UNSPECIFIED, 0, nil
	r.Discovered = []string{"render"}
	r.Plan = &v1.ReviewPlan{Groups: []*v1.ReviewGroup{{}, {}}}
	s.discover(r, nil)
	for _, id := range r.Assignments {
		i := s.invocation(id)
		i.State, i.Status, i.Summary, i.ReviewTask.Sealed = ended, done, "private assessment", 100
	}
	peer := s.invocation(r.Assignments[4])
	peer.Status, peer.Summary = blocked, "Cannot tell whether the removed test covered retries"
	f := s.finding("original")
	f.Actor = peer.Id
	f.Claim.Anchor = "retry.go"
	peer.ReviewTask.Claims = []string{f.Id}
	r.Findings = []string{f.Id}
	return s, r, peer
}

func TestDiscoveryReportsCoverageForMaterialJudgment(t *testing.T) {
	s, r, partial := partialDiscovery()
	s.advance(r, time.Now())
	if r.Stage != materiality || r.Sealed != 0 {
		t.Fatal("discarded evidence", r.Gap)
	}
	i := s.invocation(r.Assignments[len(r.Assignments)-1])
	key := "coverage/" + partial.Id
	if !slices.Equal(i.ReviewTask.Claims, []string{"original", key}) {
		t.Fatal(i.ReviewTask.Claims)
	}
	prompt, err := s.reviewPrompt(t.Context(), i)
	if err != nil || !strings.Contains(prompt, partial.Summary) || !strings.Contains(prompt, key) ||
		strings.Contains(prompt, "private assessment") {
		t.Fatalf("unexpected evidence: %v %s", err, prompt)
	}
	vote := &v1.Verdict{
		Finding:  "original",
		Result:   "dismiss",
		Evidence: "retry already handled",
		Rating:   &v1.ReviewRating{Impact: 1, Reach: 1, Frequency: 1, Persistence: 1},
	}
	if err := s.verdict(i.ReviewTask, vote); err != nil {
		t.Fatal(err)
	}
	i.State, i.Status, i.Summary, i.ReviewTask.Sealed = ended, done, "resolved", 300
	if completeTask(i) {
		t.Fatal("unassessed coverage passed")
	}
	for _, v := range []*v1.Verdict{
		{Finding: key, Result: "correct", Evidence: "fix", Rating: vote.Rating},
		{Finding: key, Result: "dismiss", SameAs: "original", Evidence: "duplicate", Rating: vote.Rating},
	} {
		if s.verdict(i.ReviewTask, v) == nil {
			t.Fatal("coverage routed as finding", v)
		}
	}
	if err := s.verdict(
		i.ReviewTask,
		&v1.Verdict{Finding: key, Result: "dismiss", Evidence: "covered by retry case", Rating: vote.Rating},
	); err != nil {
		t.Fatal(err)
	}
	s.advance(r, time.Now())
	if r.Conclusion != v1.Conclusion_CONCLUSION_ACCEPTED {
		t.Fatal(r.Gap, r.Stage)
	}
}

func TestRecoveryKeepsPartialDiscoveryWithInterruptedPeer(t *testing.T) {
	s, r, peer := partialDiscovery()
	interrupted := s.invocation(r.Assignments[5])
	interrupted.Fault = "gateway unavailable"
	s.advance(r, time.Now())
	if r.Conclusion != v1.Conclusion_CONCLUSION_INCONCLUSIVE {
		t.Fatal("failure treated as coverage")
	}
	before := proto.CloneOf(r)
	n := len(s.Invocations)
	if err := s.authorizeDiscovery(
		&v1.DiscoveryGrant{Candidate: r.Candidate, Risk: "gateway recovered"},
		time.Now(),
	); err != nil {
		t.Fatal(err)
	}
	next := s.lastReview(s.candidate("new"))
	if len(s.Invocations) != n+1 || !slices.Contains(next.Assignments, peer.Id) ||
		!slices.Contains(next.Findings, "original") ||
		slices.Contains(next.Assignments, interrupted.Id) ||
		!proto.Equal(before, r) {
		t.Fatal("unexpected retry", next)
	}
}

func TestUpgradeSealedDiscoveryCoverage(t *testing.T) {
	s, r, _ := partialDiscovery()
	s.incomplete(r, "missing evidence or interrupted "+r.Assignments[4]+" ", time.Now())
	before := proto.CloneOf(r)
	if err := s.authorizeDiscovery(
		&v1.DiscoveryGrant{Candidate: r.Candidate, Risk: "review existing coverage"},
		time.Now(),
	); err != nil {
		t.Fatal(err)
	}
	next := s.lastReview(s.candidate("new"))
	if next.Stage == discovery {
		s.advance(next, time.Now())
	}
	if next.Stage != materiality || !proto.Equal(before, r) || !slices.Equal(r.Findings, next.Findings) {
		t.Fatal("unexpected re-investigation", next.Stage)
	}
}
