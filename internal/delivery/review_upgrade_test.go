package delivery

import (
	"fmt"
	"strings"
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
		r.Risk != grant.Risk || len(k.Checks) != 1 || k.Checks[0] != "receipt" || s.reviewAccepted(k) {
		t.Fatal("wrong handoff", r)
	}
	if err := s.authorizeDiscovery(grant, now); err == nil {
		t.Fatal("duplicate handoff")
	}
}

func quotaHandoff() (*state, *v1.Review) {
	s, r := blockedCorrection()
	old := s.Reviews[0]
	old.Stage, old.Assignments, old.Blockers = planning, nil, nil
	old.Gap = "insufficient Review starts or time including later stages"
	r.Stage, r.Gap, r.Risk = materiality, old.Gap, "First real investigation"
	r.Discovered = []string{"render"}
	r.Blockers = nil
	r.Plan = &v1.ReviewPlan{Gaps: "inspect dynamic calls"}
	r.Findings = []string{"original"}
	r.Deadline = 2000
	s.Changes[0].Phase = blocked
	s.candidate("new").Checks = []string{"receipt"}
	for _, stage := range []string{discovery, materiality} {
		r.Stage = stage
		task := s.task(r, stage, nil, []string{"original"})
		task.Scored = false
		task.Sealed = 600
		if stage == materiality {
			task.Verdicts = []*v1.Verdict{{Finding: "original", Result: blockingClaim, Evidence: "data loss"}}
		}
		i := s.invocation(r.Assignments[len(r.Assignments)-1])
		i.State, i.Status, i.Summary = ended, done, "complete"
	}
	return s, r
}

func TestRecoverMaterialityOnce(t *testing.T) {
	s, r := quotaHandoff()
	before := proto.CloneOf(r)
	now := time.Unix(200, 0)
	next := s.recoverRetest(r, now)
	if next == nil || s.recoverRetest(r, now) != nil || !proto.Equal(before, r) {
		t.Fatal("lost or repeated completed materiality")
	}
	if !s.advance(next, now) || len(next.Assignments) != 3 || next.Deadline != 0 {
		t.Fatal(next)
	}
	if next.Stage != decision || len(next.Blockers) != 1 || len(s.candidate("new").Checks) != 1 {
		t.Fatal("first discovery needs ordinary decision", next)
	}
	if _, passes := s.priorReview("render"); passes != 1 {
		t.Fatal("recharged discovery", passes)
	}
}

func TestDoNotRestartPartialMateriality(t *testing.T) {
	for _, change := range []func(*state, *v1.Review){
		func(s *state, _ *v1.Review) { s.Execution = paused },
		func(s *state, _ *v1.Review) { s.Generation++ },
		func(s *state, _ *v1.Review) { s.Changes[0].Candidate = "replacement" },
		func(_ *state, r *v1.Review) { r.Gap = "unresolved scope" },
		func(s *state, r *v1.Review) { s.invocation(r.Assignments[0]).Stopped = true },
		func(s *state, r *v1.Review) { s.invocation(r.Assignments[1]).ReviewTask.Verdicts = nil },
	} {
		s, r := quotaHandoff()
		change(s, r)
		if s.recoverRetest(r, time.Now()) != nil {
			t.Fatal("resumed ineligible handoff")
		}
	}
}

func TestFullDecisionLedger(t *testing.T) {
	s, r := quotaHandoff()
	r.Stage = decision
	for j := range 150 {
		task := s.task(r, "verify", nil, []string{"original"})
		task.Stage = verification
		task.Verdicts = []*v1.Verdict{{Finding: "original", Result: "confirmed", Evidence: strings.Repeat("e", 2000)}}
		i := s.invocation(r.Assignments[len(r.Assignments)-1])
		i.State, i.Summary = ended, strings.Repeat("s", 2000)+fmt.Sprint(j)
	}
	s.task(r, "decide", nil, nil)
	prompt, err := s.reviewPrompt(t.Context(), s.invocation(r.Execution))
	if err != nil || !strings.Contains(prompt, "sss149") {
		t.Fatal("missing last verification", err)
	}
}

func TestInterruptedVerificationReusesDiscovery(t *testing.T) {
	s, r := quotaHandoff()
	r.Stage = verification
	r.Gap = "missing evidence or interrupted verifier"
	tsk := s.task(r, "interrupted", nil, []string{"original"})
	tsk.Sealed = 601
	i := s.invocation(r.Assignments[2])
	i.State, i.Stopped = ended, true
	before := proto.CloneOf(r)
	if err := s.authorizeDiscovery(
		&v1.DiscoveryGrant{Candidate: "new", Risk: "unverified loss"},
		time.Now(),
	); err != nil {
		t.Fatal(err)
	}
	next := s.lastReview(s.candidate("new"))
	if next.Stage != materiality || len(next.Assignments) != 3 || next.Assignments[2] == i.Id ||
		!proto.Equal(r, before) ||
		next.Assignments[1] != r.Assignments[1] ||
		len(next.Discovered) > 0 {
		t.Fatal("expected scoped adjudication", next)
	}
}

func TestBadMaterialityLinks(t *testing.T) {
	for _, same := range []string{"a", "missing", "b"} {
		s, r := blockedCorrection()
		r.Stage, r.Sealed = materiality, 0
		s.Findings = append(s.Findings, &v1.Finding{Id: "a"}, &v1.Finding{Id: "b"})
		s.adjudicate(
			r,
			&v1.ReviewTask{
				Verdicts: []*v1.Verdict{
					{Finding: "a", Result: blockingClaim, SameAs: same},
					{Finding: "b", Result: "advisory"},
				},
			},
			time.Now(),
		)
		if r.Sealed == 0 || len(r.Assignments) > 0 || s.finding("a").DuplicateOf != "" {
			t.Fatal("invalid grouping accepted", r)
		}
	}
}

// An interrupted final pass has already paid for all discovery. Its prior
// Candidate got as far as materiality but never requested a correction.
func TestFinalPassVerificationRecovery(t *testing.T) {
	s, r := quotaHandoff()
	old := s.Reviews[0]
	old.Stage = materiality
	old.Gap = legacyAdmission
	r.Stage, r.Gap = verification, "interrupted"
	m := s.invocation(r.Assignments[1]).ReviewTask
	for _, id := range []string{"minor", "verified", "original"} {
		if id != "original" {
			disposition := blockingClaim
			if id == "minor" {
				disposition = "advisory"
			}
			m.Claims = append(m.Claims, id)
			m.Verdicts = append(m.Verdicts, &v1.Verdict{Finding: id, Result: disposition})
			s.Findings = append(s.Findings, &v1.Finding{Id: id})
			r.Findings = append(r.Findings, id)
		}
		v := s.task(r, "investigate", nil, []string{id})
		v.Sealed = 601
		i := s.invocation(r.Assignments[len(r.Assignments)-1])
		i.State, i.Fault = ended, "interrupted"
		if id == "verified" {
			i.Fault, i.Status, i.Summary = "", done, "confirmed"
			v.Verdicts = []*v1.Verdict{{Finding: id, Result: confirmedClaim}}
		}
	}
	before := len(s.Invocations)
	grant := &v1.DiscoveryGrant{Candidate: "new", Risk: "remaining material risk"}
	if err := s.authorizeDiscovery(grant, time.Now()); err != nil {
		t.Fatal(err)
	}
	next := s.lastReview(s.candidate("new"))
	if len(s.Invocations) != before+1 || next.Stage != materiality || len(next.Discovered) != 0 {
		t.Fatal(next)
	}
	i := s.Invocations[before]
	if i.ReviewTask.Claims[0] != "original" || projectRole(i) {
		t.Fatal(i)
	}
	i.State, i.Status, i.Summary = ended, done, "refuted"
	i.ReviewTask.Sealed = 602
	i.ReviewTask.Verdicts = []*v1.Verdict{{Finding: "original", Result: "excluded"}}
	if !s.advance(next, time.Now()) || next.Stage != decision || len(next.Blockers) != 1 ||
		next.Blockers[0] != "verified" {
		t.Fatal(next)
	}
	if _, passes := s.priorReview("render"); passes != 2 {
		t.Fatal(passes)
	}
}
