package delivery

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/vada/internal/delivery/brief"
	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/knowledge"
	"github.com/joshsymonds/vada/internal/delivery/workspace"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/protocol"
)

const (
	changesRequested = "changes_requested"
	blockingClaim    = "blocking"
	remainingClaim   = "remaining"
	fixedClaim       = "fixed"
	correctClaim     = "correct"
	convergence      = "convergence"
	claimGap         = "gap"
	dismissClaim     = "dismiss"
	planning         = "planning"
	mapping          = "mapping"
	discovery        = "discovery"
	materiality      = "materiality"
	verification     = "verification"
	experiment       = "experiment"
	assessment       = "assessment"
	observeClaim     = "observe"
	investigateClaim = "investigate"
	confirmedClaim   = "confirmed"
	observedResult   = "observed"
	decision         = "decision"
	closure          = "closure"
	waitingChecks    = "awaiting_checks"

	primaryTokens = 64000
	sharedPercent = 20

	maxPasses = 2
)

// Count commissioned discovery, never a plan that issued no investigations.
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
		} else if slices.Contains(r.Discovered, id) && r.Stage != planning && r.Stage != mapping {
			passes++
		}
		last = r
	}
	if legacy {
		passes++
	}
	return last, passes
}

func (s *state) beginReview(k *v1.Candidate, submitter, risk string, now time.Time) {
	r := &v1.Review{
		Candidate:  k.Submission.Id,
		Generation: s.Generation,
		Stage:      planning,
		Submitter:  submitter,
		Started:    now.UnixMilli(),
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
		r.TargetedRepair = r.TargetedRepair || last.TargetedRepair
		if !slices.Contains(r.Prior, last.Candidate) {
			r.Prior = append(r.Prior, last.Candidate)
			if last.Conclusion != v1.Conclusion_CONCLUSION_ACCEPTED {
				s.inheritClosure(r, last)
			}
		}
		if risk == "" && passes > 0 && last.Stage != waitingChecks &&
			last.Conclusion != v1.Conclusion_CONCLUSION_ACCEPTED &&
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
	submitter, err := s.discoverySubmitter(last)
	if err != nil {
		return err
	}
	if s.resumeReview(last, capture.Summary(g.Risk), now) {
		return nil
	}
	for _, id := range k.Submission.Changes {
		if _, passes := s.priorReview(id); passes >= maxPasses {
			return stale("discovery allowance spent")
		}
	}
	if s.resumeCoverage(last, capture.Summary(g.Risk), now) {
		return nil
	}
	s.beginReview(k, submitter, capture.Summary(g.Risk), now)
	if last.Stage == planning && len(last.Discovered) == 0 && len(last.Prior) > 0 {
		// Preserve the original delta for the final retest, not a diff
		// between two passes on the same commit.
		s.lastReview(k).Prior = slices.Clone(last.Prior)
	}
	return nil
}

func (s *state) discoverySubmitter(last *v1.Review) (string, error) {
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

func (s *state) task(r *v1.Review, scope string, groups []uint32, claims []string) *v1.ReviewTask {
	k := s.candidate(r.Candidate)
	i := s.enqueue(reviewer, r.Stage, k.Revision, subject(candidateKind, r.Candidate))
	i.Id = protocol.NewDeliverySession(r.Stage)
	if r.Stage == experiment {
		i.Profile = cmp.Or(s.agreement().Profiles[engineer], brief.DefaultProfile(engineer))
	}
	i.Recipient = r.Submitter
	i.ReviewTask = &v1.ReviewTask{
		Stage:           r.Stage,
		Scored:          true,
		RequireExpected: adjudicator(r.Stage),
		Scope:           scope,
		Groups:          groups,
		Claims:          claims,
	}
	r.Assignments = append(r.Assignments, i.Id)
	if r.Stage == decision || r.Stage == closure {
		r.Execution = i.Id
	}
	return i.ReviewTask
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

func (c *Controller) plan(ctx context.Context, s *state, r *v1.Review) {
	if scope := s.retestScope(r); len(scope) > 0 {
		r.Gap = ""
		extendBlockers(r, scope)
	} else if r.Gap != "" {
		s.incomplete(r, r.Gap, c.now())
		return
	}
	a := s.agreement()
	overlap := s.reviewOverlap()
	k := s.candidate(r.Candidate)
	if len(r.Discovered) == 0 || s.owesClosure(r) {
		if err := s.planDelta(ctx, r, overlap); err != nil {
			s.incomplete(r, "correction delta: "+capture.Summary(err.Error()), c.now())
			return
		}
		if len(r.Discovered) == 0 {
			s.converge(r)
			return
		}
	}
	var acceptedInputs []string
	if r.Risk == "" {
		for _, id := range r.Prior {
			prior := s.candidate(id)
			if s.lastReview(prior).GetConclusion() == v1.Conclusion_CONCLUSION_ACCEPTED {
				acceptedInputs = append(acceptedInputs, prior.Revision)
			}
		}
	}
	base, err := s.reviewBase(ctx, r)
	if err != nil {
		s.incomplete(r, capture.Summary(err.Error()), c.now())
		return
	}
	plan, err := workspace.PlanAssembly(
		ctx,
		a.Repository,
		k.Submission.Base,
		base,
		k.Revision,
		primaryTokens,
		overlap,
		acceptedInputs...)
	if err != nil {
		s.incomplete(r, "assembly: "+capture.Summary(err.Error()), c.now())
		return
	}
	markReviewBase(plan, k.Submission.Base, base)
	r.Plan = plan
	if len(plan.Groups) > 1 {
		r.Stage = mapping
		s.task(r, "map uncovered cross-group behavior", nil, nil)
		return
	}
	s.discover(r, nil)
}

const (
	conformanceScope = "conformance, omissions and reliability"
	rigidityScope    = "rigidity and unnecessary complexity"
	parsimonyScope   = "test parsimony"
)

func (s *state) discover(r *v1.Review, extra []brief.Investigation) {
	plan := r.Plan
	scopes := []string{
		conformanceScope, rigidityScope,
		"specified protective controls and their test evidence (defensive security requirements)",
		"performance under representative load, including resource limits",
		parsimonyScope,
	}
	r.Stage = discovery
	for n := range plan.Groups {
		if len(r.ReopenedGroups) > 0 && !slices.Contains(r.ReopenedGroups, uint32(n)) {
			continue
		}
		for _, scope := range scopes {
			s.task(r, scope, []uint32{uint32(n)}, nil)
		}
	}
	for _, q := range extra {
		s.task(r, "Investigate only "+q.Question+" Coverage gap: "+q.Gap, q.Groups, nil).Focus = q.Focus
	}
}

func (s *state) mapped(r *v1.Review, i *v1.Invocation, now time.Time) {
	plan, err := brief.ParseMap(i.Summary)
	if err != nil {
		s.incomplete(r, "invalid or incomplete mapping return", now)
		return
	}
	for _, q := range plan.Investigations {
		for j, n := range q.Groups {
			if int(n) >= len(r.Plan.Groups) || int(q.Focus[j]) >= len(r.Plan.Groups[n].Primary) {
				s.incomplete(r, "unknown group or primary range in mapping return", now)
				return
			}
		}
	}
	s.discover(r, plan.Investigations)
}

func (s *state) owesClosure(r *v1.Review) bool {
	if r.Risk != "" && !slices.Contains(r.Prior, r.Candidate) {
		for _, id := range r.Prior {
			// An admission failure before a correction was requested
			// leaves the first correction available, even after materiality.
			old := s.lastReview(s.candidate(id))
			if old == nil || old.Gap != legacyAdmission || len(old.Discovered) == 0 || len(old.Blockers) != 0 ||
				(old.Stage != planning && old.Stage != materiality) {
				return true
			}
		}
	}
	return len(r.Carried) > 0 ||
		slices.ContainsFunc(r.Blockers, func(id string) bool { return s.finding(id).CorrectionActor != "" })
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
		if !reportedOrMissing(i) {
			s.incomplete(r, "missing evidence or interrupted "+i.Id+" "+i.Fault, now)
			return true
		}
	}
	s.advanceStage(r, tasks, now)
	return true
}

func (s *state) advanceStage(r *v1.Review, tasks []*v1.Invocation, now time.Time) {
	switch r.Stage {
	case mapping:
		s.mapped(r, tasks[0], now)
	case discovery:
		if noDiscoveryEvidence(r, tasks) {
			s.incomplete(r, "Discovery returned no usable evidence", now)
			return
		}
		s.reconcileClaims(r)
	case materiality:
		s.adjudicate(r, tasks[len(tasks)-1].ReviewTask, now)
	case verification:
		s.resolveQuestions(r, now)
	case assessment:
		s.resolveAssessment(r, tasks[0].ReviewTask, now)
	case scopeStage:
		s.joinCandidateScope(r, tasks, now)
	case arbitrationStage:
		s.resolveArbitration(r, tasks[0].ReviewTask, now)
	case experiment:
		s.measured(r, tasks[0].ReviewTask, now)
	case convergence:
		s.finalTask(r, closure, now)
	case decision, closure:
		s.conclude(r, tasks[len(tasks)-1], now)
	}
}

func completeTask(i *v1.Invocation) bool {
	t := i.ReviewTask
	if t.Stage == scopeStage {
		return knowledge.CompleteScopeReport(i)
	}
	if i.Stopped || t.Sealed == 0 || i.Fault != "" || strings.TrimSpace(i.Summary) == "" {
		return false
	}
	if t.Stage == discovery {
		// A sealed partial report still carries evidence. Materiality
		// must resolve its coverage question before acceptance.
		return i.Status == done || i.Status == blocked
	}
	if t.Stage == decision || t.Stage == closure {
		return i.Status != ""
	}
	return i.Status == done && len(t.Verdicts) == len(t.Claims)
}

func (s *state) reconcileClaims(r *v1.Review) {
	var ids []string
	seen := map[[3]string]string{}
	for _, id := range r.Findings {
		f := s.finding(id)
		key := [3]string{f.Claim.Failure, f.Claim.Anchor, f.Claim.Reproduce}
		if first := seen[key]; first != "" {
			if f.DuplicateOf == first {
				continue
			}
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

	ids = append(ids, s.coverageQuestions(r)...)
	r.Stage = materiality
	s.task(r, "judge impact, likelihood, reach and reversibility", nil, ids)
}

// Materiality is sufficient to route a supported counterexample. Only an
// explicit question commissions additional investigation.
func (s *state) adjudicate(r *v1.Review, t *v1.ReviewTask, now time.Time) {
	for _, v := range t.Verdicts {
		if v.Result == claimGap && coverageQuestion(v.Finding) {
			s.incomplete(r, "unresolved "+v.Finding+": "+v.Evidence, now)
			return
		}
	}
	if !s.groupFindings(t) {
		s.incomplete(r, "invalid materiality group", now)
		return
	}
	var trace, measure []string
	for _, v := range t.Verdicts {
		if v.SameAs != "" {
			continue
		}
		switch v.Result {
		case blockingClaim, correctClaim:
			r.Blockers = append(r.Blockers, v.Finding)
		case investigateClaim:
			trace = append(trace, v.Finding)
		case observeClaim:
			measure = append(measure, v.Finding)
		case claimGap:
			s.incomplete(r, "unresolved scope "+v.Finding, now)
			return
		}
	}
	switch {
	case len(trace) > 0:
		r.Stage = verification
		for _, id := range trace {
			s.task(r, "trace the requested uncertainty in source", nil, []string{id})
		}
	case len(measure) > 0:
		s.measure(r, measure)
	default:
		s.finishMateriality(r, t, now)
	}
}

func (s *state) conclude(r *v1.Review, i *v1.Invocation, now time.Time) {
	k := s.candidate(r.Candidate)
	if r.Stage == closure && s.closureExperiment(r, i, now) {
		return
	}
	if r.Stage == closure && s.resolveDelta(r, i, now) {
		return
	}
	if i.Status == accepted && closureSatisfied(r, i.ReviewTask) {
		r.Sealed, r.Conclusion = now.UnixMilli(), v1.Conclusion_CONCLUSION_ACCEPTED
		for _, id := range r.Blockers {
			f := s.finding(id)
			f.Dispositions = append(
				f.Dispositions,
				&v1.Disposition{Finding: id, Explanation: "fixed on " + k.Revision + ", see closure verdict " + i.Id},
			)
		}
		for _, id := range slices.Sorted(maps.Keys(r.Carried)) {
			f := s.finding(id)
			f.Dispositions = append(
				f.Dispositions,
				&v1.Disposition{
					Finding:     id,
					Explanation: "fixed per closure verdict " + r.Carried[id] + ", carried to " + k.Revision,
				},
			)
		}
		s.offer(k)
		return
	}
	if i.Status == changesRequested && r.Stage == decision && len(r.Blockers) > 0 {
		r.Conclusion = v1.Conclusion_CONCLUSION_CHANGES_REQUESTED
		r.Sealed = now.UnixMilli()
		s.correctionBatch(i, k, r.Blockers)
		return
	}
	s.incomplete(r, "unresolved Review "+i.Id+": "+capture.Summary(i.Summary), now)
}

func closureSatisfied(r *v1.Review, t *v1.ReviewTask) bool {
	if r.Stage != closure {
		return len(r.Blockers) == 0
	}
	return len(t.Verdicts) == len(r.Blockers) &&
		!slices.ContainsFunc(t.Verdicts, func(v *v1.Verdict) bool { return v.Result != fixedClaim })
}

func priorApproval(lead *v1.Invocation) bool {
	if lead == nil || lead.State != ended || lead.Stopped || lead.Fault != "" {
		return false
	}
	if lead.ReviewTask == nil {
		return lead.Status == accepted
	}
	return completeTask(lead) && (lead.Status == accepted || adjudicator(lead.ReviewTask.Stage))
}

func (c *Controller) progress(ctx context.Context, s *state, r *v1.Review) bool {
	now := c.now()
	switch {
	case !s.reviewCurrent(r):
		s.incomplete(r, "superseded", now)
	case s.Execution != active:
		return false
	case r.Stage == planning:
		c.plan(ctx, s, r)
	case r.Stage == "awaiting_verification":
		// Older controllers parked an already approved Review here. Restore
		// the decision without repeating its dispositions or running commands.
		lead := s.invocation(r.Execution)
		if !priorApproval(lead) {
			s.incomplete(r, "missing prior Review approval", now)
			break
		}
		r.Stage, r.Gap = lead.ReviewTask.GetStage(), ""
		r.Sealed, r.Conclusion = now.UnixMilli(), v1.Conclusion_CONCLUSION_ACCEPTED
		s.offer(s.candidate(r.Candidate))
	case r.Stage == waitingChecks:
		// Pre-upgrade waits resume the accountable decision without assuming acceptance.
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
				controllerActor,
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
		if f.CorrectionChange == "" {
			f.CorrectionChange = k.Assembler
		}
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
		s.wakeCorrection(i, k, s.change(change))
	}
}

func (s *state) wakeCorrection(i *v1.Invocation, k *v1.Candidate, ch *v1.Change) {
	s.correctionBase(ch, k)
	ch.Candidate = ""
	s.inform(ch, i.Id, "correction")
}

func (s *state) reviewOverlap() int {
	a := s.agreement()
	overlap := sharedPercent
	if a.ReviewLimits != nil && a.ReviewLimits.OverlapPercent != nil {
		overlap = int(a.ReviewLimits.GetOverlapPercent())
	}
	return overlap
}
