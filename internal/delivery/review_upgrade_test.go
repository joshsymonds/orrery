package delivery

import (
	"fmt"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// A long single-Reviewer history followed by an inconclusive closure and a
// corrected Candidate. Planning stopped before a single assignment could run.
func TestUpgradeReviewAllowance(t *testing.T) {
	s := sampleState()
	ch := &v1.Change{Commission: &v1.Commission{Id: "render"}, Generation: 1}
	s.Changes = append(s.Changes, ch)
	add := func(n int) *v1.Candidate {
		ch.Candidate = fmt.Sprintf("render-%d", n)
		k := &v1.Candidate{Submission: &v1.Submission{Id: ch.Candidate, Changes: []string{"render"}}, Generation: 1}
		s.Candidates = append(s.Candidates, k)
		return k
	}
	for n := 1; n <= 9; n++ {
		k := add(n)
		s.Reviews = append(
			s.Reviews,
			&v1.Review{
				Candidate:  k.Submission.Id,
				Generation: 1,
				Conclusion: v1.Conclusion_CONCLUSION_CHANGES_REQUESTED,
			},
		)
	}
	now := time.Unix(100, 0)
	first := add(10)
	s.beginReview(first, "engineer", "", now)
	r := s.lastReview(first)
	s.finalTask(r, closure, now)
	r.Sealed = now.Add(3 * time.Minute).UnixMilli()
	r.Conclusion = v1.Conclusion_CONCLUSION_INCONCLUSIVE
	fixed := add(11)
	s.beginReview(fixed, "engineer", "", now.Add(time.Hour))
	stopped := s.lastReview(fixed)
	if stopped.Gap == "" {
		t.Fatal("expected explicit grant prerequisite")
	}
	stopped.Sealed = stopped.Started + 1000
	stopped.Conclusion = v1.Conclusion_CONCLUSION_INCONCLUSIVE
	before := proto.CloneOf(s.Design)
	grant := &v1.DiscoveryGrant{Candidate: fixed.Submission.Id, Risk: "regression in who owns an input"}
	if err := s.authorizeDiscovery(grant, now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	latest := s.lastReview(fixed)
	if latest.Remaining != 0 || latest.Deadline != 0 ||
		len(latest.Prior) != 1 || latest.Prior[0] != first.Submission.Id || !s.owesClosure(latest) {
		t.Fatalf("inherited limits or lost original delta: %v", latest)
	}
	for j, old := range before.Reviews {
		if !proto.Equal(old, s.Reviews[j]) {
			t.Fatalf("rewrote Review %d", j)
		}
	}
	latest.Stage = discovery
	s.task(latest, "conformance", nil, nil)
	latest.Sealed = latest.Started + 1
	latest.Conclusion = v1.Conclusion_CONCLUSION_INCONCLUSIVE
	if err := s.authorizeDiscovery(grant, now.Add(3*time.Hour)); err == nil {
		t.Fatal("allowed third pass")
	}
}

func TestUpgradeReviewGrant(t *testing.T) {
	s := sampleState()
	ch := &v1.Change{Commission: &v1.Commission{Id: "render"}, Candidate: "fixed", Generation: 1}
	s.Changes = append(s.Changes, ch)
	k := &v1.Candidate{
		Submission: &v1.Submission{Id: ch.Candidate, Changes: []string{"render"}},
		Generation: 1,
		Checks:     []string{"receipt"},
	}
	s.Candidates = append(s.Candidates, k)
	lead := s.enqueue(reviewer, "candidate", "rev", subject(candidateKind, "fixed"))
	lead.State, lead.Status, lead.Recipient = ended, inconclusive, "engineer"
	last := &v1.Review{
		Candidate:  "fixed",
		Generation: 1,
		Execution:  lead.Id,
		Conclusion: v1.Conclusion_CONCLUSION_INCONCLUSIVE,
	}
	s.Reviews = append(s.Reviews, last)
	now := time.Unix(100, 0)
	grant := &v1.DiscoveryGrant{Candidate: "fixed", Risk: "concurrent comparison has no evidence"}
	refuse := func() {
		t.Helper()
		if s.authorizeDiscovery(grant, now) == nil || len(s.Reviews) != 1 {
			t.Fatal("invalid handoff")
		}
	}
	s.agreement().SingleReviewer = true
	refuse()
	s.agreement().SingleReviewer = false
	lead.State = running
	refuse()
	lead.State = ended
	lead.Stopped = true
	refuse()
	lead.Stopped = false
	s.Execution = paused
	refuse()
	s.Execution = active
	if err := s.retry(lead.Id); err == nil {
		t.Fatal("relaunched old protocol")
	}
	if err := s.authorizeDiscovery(grant, now); err != nil {
		t.Fatal(err)
	}
	r := s.lastReview(k)
	if r.Stage != planning || r.Submitter != "engineer" || len(r.Discovered) != 1 || r.Remaining != 0 ||
		r.Risk != grant.Risk || len(k.Checks) != 1 || k.Checks[0] != "receipt" || s.accepted(k) {
		t.Fatal("wrong handoff", r)
	}
	if err := s.authorizeDiscovery(grant, now); err == nil {
		t.Fatal("duplicate handoff")
	}
}
