package delivery

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
)

const (
	retrievedTarget  = 32000
	generatedTarget  = 16000
	requestTarget    = 15
	finalStages      = 2
	changesRequested = "changes_requested"
	blockingClaim    = "blocking"
	claimGap         = "gap"
	planning         = "planning"
	discovery        = "discovery"
	materiality      = "materiality"
	verification     = "verification"
	decision         = "decision"
	closure          = "closure"
	waitingChecks    = "awaiting_checks"
	reviewWindow     = 60 * time.Minute
	taskWindow       = 5 * time.Minute
	primaryTokens    = 64000
	sharedPercent    = 20
	defaultStarts    = 64
	defaultCapacity  = 8
	laterStages      = 4
	maxPasses        = 2
)

// A Change carries its allowance through revision, reassembly, replacement
// and amendment. The tightest remaining bound governs a combination.
func (s *state) priorReview(id string) (*v1.Review, int) {
	var last *v1.Review
	// The old protocol had no passes. Its repeated attempts establish a
	// single prior investigation, never a grant for a second discovery.
	legacy := false
	passes := 0
	for _, r := range s.Reviews {
		if !slices.Contains(s.candidate(r.Candidate).Submission.Changes, id) {
			continue
		}
		if r.Stage == "" {
			legacy = true
		} else if slices.Contains(r.Discovered, id) {
			passes++
		}
		last = r
	}
	if legacy {
		passes++
	}
	return last, passes
}

// A sealed Review spends no more time while an Engineer works on
// corrections or the Director considers an explicit risk grant.
func remainingWindow(r *v1.Review, now int64) int64 {
	return max(0, r.Deadline-max(r.Started, cmp.Or(r.Sealed, now)))
}

func (s *state) beginReview(k *v1.Candidate, submitter, risk string, now time.Time) {
	l := s.agreement().ReviewLimits
	duration := cmp.Or(time.Duration(l.GetSeconds())*time.Second, reviewWindow)
	r := &v1.Review{
		Candidate:  k.Submission.Id,
		Generation: s.Generation,
		Stage:      planning,
		Submitter:  submitter,
		Started:    now.UnixMilli(),
		Deadline:   now.Add(duration).UnixMilli(),
		Capacity:   cmp.Or(l.GetCapacity(), defaultCapacity),
		Remaining:  cmp.Or(l.GetStarts(), defaultStarts),
		Risk:       risk,
	}
	for _, id := range k.Submission.Changes {
		last, passes := s.priorReview(id)
		if passes == 0 || risk != "" {
			r.Discovered = append(r.Discovered, id)
		}
		if last == nil {
			continue
		}
		if last.Stage != "" {
			r.Remaining = min(r.Remaining, last.Remaining)
			r.Deadline = min(r.Deadline, r.Started+remainingWindow(last, r.Started))
		}
		if !slices.Contains(r.Prior, last.Candidate) {
			r.Prior = append(r.Prior, last.Candidate)
			if last.Conclusion != v1.Conclusion_CONCLUSION_ACCEPTED {
				r.Blockers = append(r.Blockers, last.Blockers...)
			}
		}
		if risk == "" && last.Stage != waitingChecks && last.Conclusion != v1.Conclusion_CONCLUSION_ACCEPTED &&
			last.Conclusion != v1.Conclusion_CONCLUSION_CHANGES_REQUESTED {
			r.Gap = incompletePrior
		}
	}
	s.Reviews = append(s.Reviews, r)
}

func (s *state) authorizeDiscovery(g *v1.DiscoveryGrant, now time.Time) error {
	k := s.candidate(g.Candidate)
	if !s.current(k) || k.Generation != s.Generation || strings.TrimSpace(g.Risk) == "" || s.Execution != active ||
		s.release(g.Candidate) != nil {
		return stale("name an active, unpublished Candidate and a concrete remaining risk")
	}
	last := s.lastReview(k)
	if last.GetConclusion() != v1.Conclusion_CONCLUSION_INCONCLUSIVE {
		return stale("select an inconclusive Review")
	}
	submitter, err := s.discoverySubmitter(last, now)
	if err != nil {
		return err
	}
	for _, id := range k.Submission.Changes {
		if _, passes := s.priorReview(id); passes >= maxPasses {
			return stale("discovery allowance spent")
		}
	}
	s.beginReview(k, submitter, capture.Summary(g.Risk), now)
	if s.closingReview(last) || last.Stage == planning && len(last.Discovered) == 0 && len(last.Prior) > 0 {
		// Preserve the original delta for the final retest, not a diff
		// between two passes on the same commit.
		s.lastReview(k).Prior = slices.Clone(last.Prior)
	}
	return nil
}

func (s *state) discoverySubmitter(last *v1.Review, now time.Time) (string, error) {
	if last.Stage == "" {
		// Pre-upgrade Reviews have no seal, clock or assignment ledger.
		// Only a finished lead can hand off to the bounded protocol.
		lead := s.invocation(last.Execution)
		if s.agreement().SingleReviewer || lead.GetState() != ended || lead.Stopped || !s.authorized(lead) {
			return "", stale("select a completed legacy Review on a bounded Design")
		}
		return lead.Recipient, nil
	}
	if last.Sealed == 0 {
		return "", stale("select a sealed Review")
	}
	if last.Remaining < laterStages+3 ||
		remainingWindow(last, now.UnixMilli()) < ((laterStages+1)*taskWindow).Milliseconds() {
		return "", stale("insufficient remaining Review time or starts")
	}
	return last.Submitter, nil
}

func (s *state) closingReview(r *v1.Review) bool {
	return r.Stage == closure || r.Stage == waitingChecks && s.invocation(r.Execution).ReviewTask.Stage == closure
}

func (s *state) reviewFor(i *v1.Invocation) *v1.Review {
	if i.GetReviewTask() == nil {
		return nil
	}
	for _, r := range slices.Backward(s.Reviews) {
		if slices.Contains(r.Assignments, i.Id) {
			return r
		}
	}
	return nil
}

func (s *state) reviewCurrent(r *v1.Review) bool {
	return r != nil && r.Sealed == 0 && !s.closed() && s.Generation == r.Generation &&
		s.current(s.candidate(r.Candidate))
}

func (s *state) task(r *v1.Review, scope string, groups []uint32, claims []string) {
	k := s.candidate(r.Candidate)
	i := s.enqueue(reviewer, r.Stage, k.Revision, subject(candidateKind, r.Candidate))
	i.Id = protocol.NewDeliverySession(r.Stage)
	i.Recipient = r.Submitter
	i.ReviewTask = &v1.ReviewTask{
		Stage:           r.Stage,
		Scope:           scope,
		Groups:          groups,
		Claims:          claims,
		RetrievedTarget: retrievedTarget,
		GeneratedTarget: generatedTarget,
		RequestTarget:   requestTarget,
	}
	r.Assignments = append(r.Assignments, i.Id)
	r.Remaining--
	if r.Stage == decision || r.Stage == closure {
		r.Execution = i.Id
	}
}

func (s *state) incomplete(r *v1.Review, reason string, now time.Time) {
	r.Sealed = now.UnixMilli()
	r.Gap = reason
	r.Conclusion = v1.Conclusion_CONCLUSION_INCONCLUSIVE
	k := s.candidate(r.Candidate)
	if !s.current(k) || s.closed() || r.Generation != s.Generation {
		return
	}
	for _, id := range k.Submission.Changes {
		s.change(id).Phase = blocked
	}
	s.direct(r.Candidate, "Review incomplete", k.Revision)
}

func (s *state) fits(r *v1.Review, count, reserve int, now time.Time) bool {
	waves := (count + int(r.Capacity) - 1) / int(r.Capacity)
	if count+reserve > int(r.Remaining) || r.Deadline < now.Add(time.Duration(waves+reserve)*taskWindow).UnixMilli() {
		s.incomplete(r, "insufficient Review starts or time including later stages", now)
		return false
	}
	return true
}

func (c *Controller) plan(ctx context.Context, s *state, r *v1.Review) {
	if scope := s.retestScope(r); len(scope) > 0 {
		r.Gap = ""
		r.Blockers = append(r.Blockers, scope...)
	} else if r.Gap != "" {
		s.incomplete(r, r.Gap, c.now())
		return
	}
	if len(r.Discovered) == 0 {
		s.finalTask(r, closure, c.now())
		return
	}
	a := s.agreement()
	overlap := sharedPercent
	if a.ReviewLimits != nil && a.ReviewLimits.OverlapPercent != nil {
		overlap = int(a.ReviewLimits.GetOverlapPercent())
	}
	k := s.candidate(r.Candidate)
	var acceptedInputs []string
	if r.Risk == "" {
		for _, id := range r.Prior {
			prior := s.candidate(id)
			if s.lastReview(prior).GetConclusion() == v1.Conclusion_CONCLUSION_ACCEPTED {
				acceptedInputs = append(acceptedInputs, prior.Revision)
			}
		}
	}
	plan, err := workspace.Plan(
		ctx,
		a.Repository,
		k.Submission.Base,
		k.Revision,
		primaryTokens,
		overlap,
		acceptedInputs...)
	if err != nil {
		s.incomplete(r, "assembly: "+capture.Summary(err.Error()), c.now())
		return
	}
	r.Plan = plan
	scopes := []string{
		"conformance, omissions, reliability and engineering quality",
		"specified protective controls and their test evidence (defensive security requirements)",
		"performance under representative load, including resource limits",
	}
	if !s.fits(r, len(scopes)*len(plan.Groups)+len(plan.Pairs), laterStages, c.now()) {
		return
	}
	r.Stage = discovery
	for n := range plan.Groups {
		for _, scope := range scopes {
			s.task(r, scope, []uint32{uint32(n)}, nil)
		}
	}
	for _, pair := range plan.Pairs {
		s.task(
			r,
			"integration across both groups, combined behavior and failure paths",
			[]uint32{pair.Left, pair.Right},
			nil,
		)
	}
}

func (s *state) owesClosure(r *v1.Review) bool {
	if r.Risk != "" && !slices.Contains(r.Prior, r.Candidate) {
		return true
	}
	return slices.ContainsFunc(r.Blockers, func(id string) bool { return s.finding(id).CorrectionActor != "" })
}

func (s *state) finalTask(r *v1.Review, stage string, now time.Time) {
	// Discovery after an interrupted closure still owes a retest.
	// A fresh blocker at this point cannot authorize another correction.
	if stage == decision && s.owesClosure(r) {
		stage = closure
		if slices.ContainsFunc(r.Blockers, func(id string) bool { return s.finding(id).CorrectionActor == "" }) {
			s.incomplete(r, "new blocker after correction", now)
			return
		}
	}
	reserve := 0
	if stage == decision {
		reserve = 1
	}
	if !s.fits(r, 1, reserve, now) {
		return
	}
	r.Stage = stage
	s.task(r, "accountable decision", nil, slices.Clone(r.Blockers))
}

// Advance only when every required ledger is sealed. A failure never
// becomes the empty, successful set of Findings.
func (s *state) advance(r *v1.Review, now time.Time) bool {
	var tasks []*v1.Invocation
	for _, id := range r.Assignments {
		i := s.invocation(id)
		if i.ReviewTask.Stage != r.Stage {
			continue
		}
		if i.State != ended {
			return false
		}
		tasks = append(tasks, i)
	}
	for _, i := range tasks {
		if !completeTask(i) {
			s.incomplete(r, "missing evidence or interrupted "+i.Id+" "+i.Fault, now)
			return true
		}
	}
	switch r.Stage {
	case discovery:
		s.reconcileClaims(r, now)
	case materiality:
		s.verify(r, tasks[0].ReviewTask, now)
	case verification:
		s.confirm(r, tasks, now)
	case decision, closure:
		s.conclude(r, tasks[len(tasks)-1], now)
	}
	return true
}

func completeTask(i *v1.Invocation) bool {
	t := i.ReviewTask
	if t.Sealed == 0 || t.Sealed >= t.Deadline || i.Fault != "" || strings.TrimSpace(i.Summary) == "" {
		return false
	}
	if t.Stage == decision || t.Stage == closure {
		return i.Status != ""
	}
	return i.Status == done && (t.Stage == discovery || len(t.Verdicts) == len(t.Claims))
}

func (s *state) reconcileClaims(r *v1.Review, now time.Time) {
	var ids []string
	seen := map[[3]string]string{}
	for _, id := range r.Findings {
		f := s.finding(id)
		key := [3]string{f.Claim.Failure, f.Claim.Anchor, f.Claim.Reproduce}
		if first := seen[key]; first != "" {
			f.DuplicateOf = first
			f.Dispositions = append(
				f.Dispositions,
				&v1.Disposition{Finding: id, Explanation: "exact duplicate of " + first},
			)
			continue
		}
		seen[key] = id
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		s.finalTask(r, decision, now)
		return
	}
	if s.fits(r, 1, laterStages-1, now) {
		r.Stage = materiality
		s.task(r, "judge impact, likelihood, reach and reversibility", nil, ids)
	}
}

func (s *state) verify(r *v1.Review, t *v1.ReviewTask, now time.Time) {
	var ids []string
	for _, v := range t.Verdicts {
		switch v.Result {
		case blockingClaim, "advisory":
			ids = append(ids, v.Finding)
		case claimGap:
			s.incomplete(r, "unresolved scope "+v.Finding, now)
			return
		}
	}
	if len(ids) == 0 {
		s.finalTask(r, decision, now)
		return
	}
	if !s.fits(r, len(ids), finalStages, now) {
		return
	}
	r.Stage = verification
	for _, id := range ids {
		s.task(r, "independently try to disprove this claim", nil, []string{id})
	}
}

func (s *state) confirm(r *v1.Review, tasks []*v1.Invocation, now time.Time) {
	for _, i := range tasks {
		v := i.ReviewTask.Verdicts[0]
		if v.Result == claimGap {
			s.incomplete(r, "unverified "+v.Finding, now)
			return
		}
		if v.Result == "confirmed" && s.blocking(r, v.Finding) {
			r.Blockers = append(r.Blockers, v.Finding)
		}
	}
	s.finalTask(r, decision, now)
}

func (s *state) blocking(r *v1.Review, id string) bool {
	for _, execution := range r.Assignments {
		t := s.invocation(execution).ReviewTask
		if t.Stage == materiality &&
			slices.ContainsFunc(
				t.Verdicts,
				func(v *v1.Verdict) bool { return v.Finding == id && v.Result == blockingClaim },
			) {
			return true
		}
	}
	return false
}

func (s *state) conclude(r *v1.Review, i *v1.Invocation, now time.Time) {
	k := s.candidate(r.Candidate)
	if i.Status == waitingChecks && s.canAwaitChecks(r, i) {
		r.Stage = waitingChecks
		s.checkHandoff(k)
		return
	}
	if i.Status == accepted && closureSatisfied(r, i.ReviewTask) {
		r.Conclusion = v1.Conclusion_CONCLUSION_ACCEPTED
		r.Sealed = now.UnixMilli()
		for _, id := range r.Blockers {
			f := s.finding(id)
			f.Dispositions = append(
				f.Dispositions,
				&v1.Disposition{Finding: id, Explanation: "fixed on " + k.Revision + ", see closure verdict " + i.Id},
			)
		}
		s.checkHandoff(k)
		s.offer(k)
		return
	}
	if i.Status == changesRequested && r.Stage == decision && len(r.Blockers) > 0 {
		r.Conclusion = v1.Conclusion_CONCLUSION_CHANGES_REQUESTED
		r.Sealed = now.UnixMilli()
		s.correctionBatch(i, k, r.Blockers)
		return
	}
	s.incomplete(r, "unresolved decision or remaining defect: "+i.Id, now)
}

func closureSatisfied(r *v1.Review, t *v1.ReviewTask) bool {
	if r.Stage != closure {
		return len(r.Blockers) == 0
	}
	return len(t.Verdicts) == len(r.Blockers) &&
		!slices.ContainsFunc(t.Verdicts, func(v *v1.Verdict) bool { return v.Result != "fixed" })
}

func (c *Controller) progress(ctx context.Context, s *state, r *v1.Review) bool {
	now := c.now()
	switch {
	case !s.reviewCurrent(r):
		s.incomplete(r, "superseded", now)
	case now.UnixMilli() >= r.Deadline:
		s.incomplete(r, "Review deadline", now)
	case s.Execution != active:
		return false
	case r.Stage == planning:
		c.plan(ctx, s, r)
	case r.Stage == waitingChecks:
		if !s.checksPassed(s.candidate(r.Candidate)) {
			return false
		}
		s.finalTask(r, s.invocation(r.Execution).ReviewTask.Stage, now)
	default:
		return s.advance(r, now)
	}
	return true
}

func (c *Controller) reviews(ctx context.Context, s *state) error {
	for _, r := range s.Reviews {
		if next := s.recoverRetest(r, c.now()); next != nil {
			r = next
		}
		if r.Stage != "" && r.Sealed == 0 && c.progress(ctx, s, r) {
			c.history(
				s,
				"controller",
				"",
				"Review "+r.Stage,
				fmt.Sprintf("%s %s", r.Conclusion, r.Gap),
				subject(candidateKind, r.Candidate),
			)
			if err := c.save(ctx, s); err != nil {
				return err
			}
		}
	}
	return nil
}

// Send a single notice per responsible Change. Its source is the decision,
// whose ledger lists every blocker, including those routed to contributors.
func (s *state) correctionBatch(i *v1.Invocation, k *v1.Candidate, ids []string) {
	sent := map[string]bool{}
	for _, id := range ids {
		f := s.finding(id)
		f.CorrectionActor = i.Id
		f.CorrectionChange = k.Assembler
		for _, route := range i.ReviewTask.Routes {
			if id == route.Finding {
				f.CorrectionChange = route.Change
			}
		}
		f.DispositionsBeforeCorrection = int64(len(f.Dispositions))
		change := f.CorrectionChange
		if sent[change] {
			continue
		}
		sent[change] = true
		ch := s.change(change)
		ch.Revision = k.Revision
		ch.Candidate = ""
		s.inform(ch, i.Id, "correction")
	}
}

// A receipt can arrive between the prompt and the return. Resume once
// even then, without letting repeated waits request unlimited decisions.
func (s *state) canAwaitChecks(r *v1.Review, current *v1.Invocation) bool {
	if len(s.agreement().Checks) == 0 {
		return false
	}
	for _, id := range r.Assignments {
		if id != current.Id && s.invocation(id).Status == waitingChecks {
			return false
		}
	}
	return true
}
