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
	interrupted.Stopped = true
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

func TestDiscoveryLostReturnNeedsAnExplicitCoverageVerdict(t *testing.T) {
	s, r, _ := partialDiscovery()
	lost := s.invocation(r.Assignments[5])
	lost.Fault, lost.Status, lost.Summary = "worker unavailable", "", ""
	s.advance(r, time.Now())
	if r.Stage != materiality || r.Sealed != 0 {
		t.Fatalf("missing return discarded the wave: %s", r.Gap)
	}
	judge := s.invocation(r.Assignments[len(r.Assignments)-1])
	key := coveragePrefix + lost.Id
	if !slices.Contains(judge.ReviewTask.Claims, key) || !slices.Contains(judge.ReviewTask.Claims, "original") {
		t.Fatalf("missing claim or coverage question: %v", judge.ReviewTask.Claims)
	}
	prompt, err := s.reviewPrompt(t.Context(), judge)
	if err != nil || !strings.Contains(prompt, key) || !strings.Contains(prompt, "no usable report") {
		t.Fatalf("missing coverage evidence: %v %s", err, prompt)
	}
	for _, id := range judge.ReviewTask.Claims {
		result := dismissClaim
		if id == key {
			result = claimGap
		}
		err = s.verdict(
			judge.ReviewTask,
			&v1.Verdict{Finding: id, Result: result, Evidence: "retry behavior unmeasured",
				Rating: &v1.ReviewRating{Impact: 2, Reach: 2, Frequency: 2, Persistence: 2}},
		)
		if err != nil {
			t.Fatal(err)
		}
	}
	judge.State, judge.Status, judge.Summary, judge.ReviewTask.Sealed = ended, done, "judged", 400
	s.advance(r, time.Now())
	if r.Conclusion != v1.Conclusion_CONCLUSION_INCONCLUSIVE || !strings.Contains(r.Gap, key) {
		t.Fatalf("essential gap silently passed: %v", r)
	}
}

func TestRecoveryJudgesSavedClaimWithoutReplayingLostReport(t *testing.T) {
	s, r, peer := partialDiscovery()
	peer.Status, peer.Summary, peer.Fault = "", "", "lost final report"
	peer.ReviewTask.Scope = "original investigation request"
	s.incomplete(r, "missing evidence or interrupted "+peer.Id, time.Now())
	before := proto.CloneOf(r)
	n := len(s.Invocations)
	if err := s.authorizeDiscovery(
		&v1.DiscoveryGrant{Candidate: r.Candidate, Risk: "assess saved evidence"},
		time.Now(),
	); err != nil {
		t.Fatal(err)
	}
	next := s.lastReview(s.candidate("new"))
	s.advance(next, time.Now())
	if next.Stage != materiality || len(s.Invocations) != n+1 || !proto.Equal(before, r) {
		t.Fatalf("repeated Discovery or changed the sealed wave: %s", next.Stage)
	}
	judge := s.invocation(next.Assignments[len(next.Assignments)-1])
	if !slices.Equal(judge.ReviewTask.Claims, []string{"original", coveragePrefix + peer.Id}) {
		t.Fatal(judge.ReviewTask.Claims)
	}
	prompt, err := s.reviewPrompt(t.Context(), judge)
	if err != nil || strings.Contains(prompt, peer.ReviewTask.Scope) {
		t.Fatal("forwarded the original task instead of the coverage record", err)
	}
}

func TestDiscoveryWithoutEvidenceStaysIncomplete(t *testing.T) {
	s, r, _ := partialDiscovery()
	r.Findings = nil
	for _, id := range r.Assignments {
		i := s.invocation(id)
		if i.ReviewTask.Stage == discovery {
			i.Status, i.Summary, i.Fault = "", "", "transport lost"
			i.ReviewTask.Claims = nil
		}
	}
	s.advance(r, time.Now())
	if r.Conclusion != v1.Conclusion_CONCLUSION_INCONCLUSIVE {
		t.Fatal(r.Stage)
	}
}
