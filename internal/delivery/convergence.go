package delivery

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// Each input has its own old tree. Keep the mapper’s source ranges and
// rebase its edge indices when combining independently reviewed Changes.
func (s *state) planDelta(ctx context.Context, r *v1.Review, overlap int) error {
	if r.Delta != nil {
		return nil
	}
	delta := new(v1.ReviewPlan)
	var offset uint32
	k := s.candidate(r.Candidate)
	base, baseErr := s.reviewBase(ctx, r)
	if baseErr != nil {
		return baseErr
	}
	var imported []string
	if base != k.Submission.Base {
		imported = append(imported, base)
	}
	for _, id := range r.Prior {
		prior := s.candidate(id)
		if prior.Revision == k.Revision {
			continue
		}
		plan, err := workspace.PlanAssembly(
			ctx,
			s.agreement().Repository,
			k.Submission.Base,
			prior.Revision,
			k.Revision,
			primaryTokens,
			overlap,
			imported...)
		if err != nil {
			return fmt.Errorf("map %s: %w", id, err)
		}
		if len(delta.Groups)+len(plan.Groups) > 1<<32-1 {
			return invalid("group indices exceed wire format")
		}
		for _, pair := range plan.Pairs {
			pair.Left += offset
			pair.Right += offset
		}
		for range plan.Groups {
			offset++
		}
		delta.Groups = append(delta.Groups, plan.Groups...)
		delta.Pairs = append(delta.Pairs, plan.Pairs...)
		delta.Markers += plan.Markers
		delta.Gaps += plan.Gaps
	}
	markReviewBase(delta, k.Submission.Base, base)
	r.Delta = delta
	return nil
}

func (s *state) converge(r *v1.Review) {
	if len(r.Delta.Groups) <= 1 {
		r.Stage = closure
		s.task(r, "accountable correction review", nil, slices.Clone(r.Blockers))
		return
	}
	r.Stage = convergence
	for n := range r.Delta.Groups {
		s.task(r, "correction and affected interactions", []uint32{uint32(n)}, nil)
	}
}

func (s *state) reopen(r *v1.Review, t *v1.ReviewTask, g *v1.DiscoveryGrant) error {
	if t.Stage != closure || t.Reopen != nil || r.Candidate != g.Candidate || !boundedText(g.Risk) ||
		len(g.Groups) == 0 {
		return invalid("name the corrected Candidate, invalidated coverage and affected delta groups once")
	}
	if !s.passAvailable(r) {
		return stale("Discovery already repeated, report the risk to the Director")
	}
	for _, n := range g.Groups {
		if int(n) >= len(r.Delta.GetGroups()) {
			return invalid("unknown delta group")
		}
	}
	g.Risk = capture.Summary(g.Risk)
	t.Reopen = g
	return nil
}

// An explicit request takes effect only with a complete closure ledger.
// One failed repair can return directly to its owner without more Discovery.
func (s *state) resolveDelta(r *v1.Review, i *v1.Invocation, now time.Time) bool {
	t := i.ReviewTask
	if t.Reopen != nil {
		if i.Status != inconclusive || !closureSatisfied(r, t) {
			s.incomplete(r, "unresolved fixes before scoped Discovery", now)
			return true
		}
		r.Sealed = now.UnixMilli()
		r.Conclusion = v1.Conclusion_CONCLUSION_INCONCLUSIVE
		r.Gap = t.Reopen.Risk
		next := s.successor(r, now)
		for _, id := range r.Assignments {
			if s.invocation(id).ReviewTask.Stage == convergence {
				next.Assignments = append(next.Assignments, id)
			}
		}
		next.Plan = r.Delta
		next.Delta = r.Delta
		next.Risk = t.Reopen.Risk
		next.ReopenedGroups = slices.Clone(t.Reopen.Groups)
		next.Discovered = slices.Clone(s.candidate(r.Candidate).Submission.Changes)
		s.discover(next, nil)
		return true
	}
	if i.Status != changesRequested || r.TargetedRepair || len(t.Verdicts) != len(r.Blockers) {
		return false
	}
	var remaining []string
	for _, v := range t.Verdicts {
		switch v.Result {
		case remainingClaim:
			remaining = append(remaining, v.Finding)
		case fixedClaim:
		default:
			return false
		}
	}
	if len(remaining) == 0 {
		return false
	}
	r.TargetedRepair = true
	r.Sealed = now.UnixMilli()
	r.Conclusion = v1.Conclusion_CONCLUSION_CHANGES_REQUESTED
	s.correctionBatch(i, s.candidate(r.Candidate), remaining)
	return true
}

func (s *state) successor(last *v1.Review, now time.Time) *v1.Review {
	next := &v1.Review{Candidate: last.Candidate, Generation: s.Generation, Submitter: last.Submitter,
		Prior: slices.Clone(last.Prior), Started: now.UnixMilli(),
		Risk: last.Risk, Delta: last.Delta, TargetedRepair: last.TargetedRepair}
	s.inheritClosure(next, last)
	for _, id := range s.candidate(last.Candidate).Submission.Changes {
		s.change(id).Phase = reviewing
	}
	s.Reviews = append(s.Reviews, next)
	return next
}

// A transport interruption is not a new inquiry. Carry forward the sealed
// tasks and replace only the interrupted work on the same frozen Candidate.
// Older controllers also stopped on sealed Discovery reports with
// coverage gaps. Reuse that evidence on explicit recovery.
func needsRecovery(i *v1.Invocation) bool {
	return i.Stopped || i.Fault != "" || interruptedReturn(i) ||
		i.ReviewTask.Stage == discovery && i.Status == blocked && completeTask(i)
}

func (s *state) resumeInterrupted(last *v1.Review, now time.Time) bool {
	if last.Stage == closure && last.Delta == nil {
		return false
	}
	if !slices.Contains(
		[]string{discovery, convergence, materiality, assessment, closure, experiment, mapping, verification},
		last.Stage,
	) {
		return false
	}
	if !slices.ContainsFunc(last.Assignments, func(id string) bool {
		i := s.invocation(id)
		return i.ReviewTask.Stage == last.Stage && needsRecovery(i)
	}) {
		return false
	}
	next := s.successor(last, now)
	next.Stage = last.Stage
	if last.Stage == mapping {
		next.Discovered = slices.Clone(last.Discovered)
	}
	next.Plan = last.Plan
	next.Execution = last.Execution
	next.ReopenedGroups = slices.Clone(last.ReopenedGroups)
	for _, id := range last.Assignments {
		i := s.invocation(id)
		t := i.ReviewTask
		if t.Stage == last.Stage && !completeTask(i) {
			claims := t.Claims
			if t.Stage == discovery {
				claims = nil
			}
			s.task(next, t.Scope, t.Groups, claims).Focus = t.Focus
			continue
		}
		next.Assignments = append(next.Assignments, id)
	}
	// Claims individually committed before an interruption remain evidence.
	next.Findings = slices.Clone(last.Findings)
	return true
}

func (s *state) resumeReview(last *v1.Review, risk string, now time.Time) bool {
	if !s.legacyHandoff(last) && s.resumeInterrupted(last, now) {
		return true
	}
	if s.resumeVerification(last, risk, now) {
		return true
	}
	if s.closingReview(last) || last.Stage == convergence {
		if s.failedClosure(last) && len(s.invocation(last.Execution).ReviewTask.Verdicts) == len(last.Blockers) &&
			!s.passAvailable(last) {
			return false
		}
		next := s.successor(last, now)
		next.Risk = risk
		next.Stage = planning
		return true
	}
	return s.resumeSuperseded(last, risk, now)
}

func (s *state) resumeSuperseded(last *v1.Review, risk string, now time.Time) bool {
	if last.Stage != planning || last.Gap != incompletePrior || len(last.Discovered) > 0 || len(last.Prior) != 1 {
		return false
	}
	// A replacement Candidate can arrive before the previous retest reports.
	// Compare against the last reviewed revision to include both corrections.
	prior := s.lastReview(s.candidate(last.Prior[0]))
	if prior == nil || prior.Generation != s.Generation || !s.closingReview(prior) || prior.Gap != "superseded" ||
		len(prior.Prior) == 0 {
		return false
	}
	next := s.successor(last, now)
	next.Stage = planning
	next.Risk = risk
	next.Prior = slices.Clone(prior.Prior)
	s.carryRouted(next, prior)
	return true
}

func (s *state) carryRouted(next, prior *v1.Review) {
	for _, f := range s.Findings {
		if f.Evidence.GetSubject().GetKind() == candidateKind && f.Evidence.GetSubject().GetId() == prior.Candidate &&
			slices.Contains(s.candidate(next.Candidate).Submission.Changes, f.CorrectionChange) &&
			f.Revision == s.candidate(prior.Candidate).Revision &&
			f.Generation == s.Generation &&
			s.invocation(f.CorrectionActor).GetRole() == director &&
			!slices.Contains(next.Blockers, f.Id) {
			next.Blockers = append(next.Blockers, f.Id)
		}
	}
}

func (s *state) passAvailable(r *v1.Review) bool {
	for _, id := range s.candidate(r.Candidate).Submission.Changes {
		if _, passes := s.priorReview(id); passes >= maxPasses {
			return false
		}
	}
	return true
}

func interruptedReturn(i *v1.Invocation) bool { return i.State == ended && i.ReviewTask.Sealed == 0 }

// A lead queued before upgrade can have no saved correction map. Also
// cover mixed assemblies that reached Closure through Materiality.
func (c *Controller) prepareClosure(ctx context.Context, s *state, i *v1.Invocation) (bool, error) {
	r := s.reviewFor(i)
	if err := s.planDelta(ctx, r, s.reviewOverlap()); err != nil {
		i.State = retired
		s.incomplete(r, "correction delta: "+capture.Summary(err.Error()), c.now())
	} else {
		if len(r.Delta.Groups) <= 1 ||
			slices.ContainsFunc(
				r.Assignments,
				func(id string) bool { return s.invocation(id).ReviewTask.Stage == convergence },
			) {
			return true, nil
		}
		// Replace only an unstarted lead. Reserve a new one after all packets return.
		i.State = retired
		r.Assignments = slices.DeleteFunc(r.Assignments, func(id string) bool { return id == i.Id })
		r.Execution = ""
		s.converge(r)
	}
	if err := c.save(ctx, s); err != nil {
		return false, err
	}
	c.schedule(ctx, s.id)
	return false, nil
}
