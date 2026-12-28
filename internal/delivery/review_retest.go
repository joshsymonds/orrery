package delivery

import (
	"maps"
	"slices"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const incompletePrior = "prior investigation incomplete, explicit discovery authorization required"

// A complete, unfavorable closure can be followed by a routed correction.
// Missing evidence from an interrupted investigation still needs a discovery grant.
func (s *state) failedClosure(r *v1.Review) bool {
	if r.Stage != closure || r.Sealed == 0 || r.Conclusion != v1.Conclusion_CONCLUSION_INCONCLUSIVE ||
		r.Generation != s.Generation {
		return false
	}
	i := s.invocation(r.Execution)
	return i.GetReviewTask().GetStage() == closure && i.State == ended && !i.Stopped &&
		(i.Status == inconclusive || i.Status == changesRequested && s.fixedVerdicts(r) != nil) && completeTask(i)
}

// A Director who resolves a stall routes the original ID. The action
// history records that decision. Keep the sealed lead as the evidence source.
func (s *state) resumeCorrection(ch *v1.Change, k *v1.Candidate, r *v1.Review, f *v1.Finding) error {
	lead := s.invocation(r.Execution)
	if f.CorrectionActor == lead.Id || s.fixedVerdicts(r) == nil ||
		!slices.ContainsFunc(lead.ReviewTask.Verdicts, func(v *v1.Verdict) bool {
			return v.Finding == f.Id && v.Result == remainingClaim
		}) {
		return denied("select an unrouted remaining verdict on the incomplete closure")
	}
	f.CorrectionChange = ch.Commission.Id
	// A Director's explicit owner supersedes a staged reviewer route.
	f.CorrectionActor = lead.Id
	f.DispositionsBeforeCorrection = int64(len(f.Dispositions))
	s.wakeCorrection(lead, k, ch)
	return nil
}

// Bind the retest to Director-routed Findings on that exact failed revision.
// An Engineer's disposition explains a fix but cannot verify it independently.
func (s *state) routedFindings(k *v1.Candidate, prior *v1.Review) []string {
	old := s.candidate(prior.Candidate)
	if old.Revision == k.Revision || !s.failedClosure(prior) {
		return nil
	}
	var ids []string
	for _, f := range s.Findings {
		if !slices.Contains(k.Submission.Changes, f.CorrectionChange) {
			continue
		}
		if f.CorrectionActor == prior.Execution && slices.Contains(prior.Blockers, f.Id) {
			ids = append(ids, f.Id)
			continue
		}
		sub := f.Evidence.GetSubject()
		if sub.GetKind() != candidateKind || sub.Id != prior.Candidate || f.Revision != old.Revision ||
			f.Generation != s.Generation || f.UnixMillis < prior.Sealed {
			continue
		}
		actor := s.invocation(f.CorrectionActor)
		if actor.GetRole() == director && actor.Generation == s.Generation &&
			slices.Contains(old.Submission.Changes, f.CorrectionChange) {
			ids = append(ids, f.Id)
		}
	}
	return ids
}

func (s *state) retestScope(r *v1.Review) []string {
	if r.Gap != incompletePrior || len(r.Discovered) > 0 || len(r.Assignments) > 0 {
		return nil
	}
	k := s.candidate(r.Candidate)
	var ids []string
	for _, id := range r.Prior {
		prior := s.lastReview(s.candidate(id))
		switch prior.GetConclusion() {
		case v1.Conclusion_CONCLUSION_ACCEPTED, v1.Conclusion_CONCLUSION_CHANGES_REQUESTED:
			continue
		case v1.Conclusion_CONCLUSION_INCONCLUSIVE:
			routed := s.routedFindings(k, prior)
			if len(routed) == 0 {
				return nil
			}
			ids = append(ids, routed...)
		default:
			return nil
		}
	}
	return ids
}

// Older controllers could seal Review before commissioning work. Keep that
// receipt intact. Append one successor only while it is still the latest
// Review on a current Candidate, preserving the original evidence.
func (s *state) recoverRetest(r *v1.Review, now time.Time) *v1.Review {
	if r.Sealed == 0 || r.Conclusion != v1.Conclusion_CONCLUSION_INCONCLUSIVE ||
		s.Execution != active || s.closed() || r.Generation != s.Generation {
		return nil
	}
	k := s.candidate(r.Candidate)
	if !s.current(k) || s.lastReview(k) != r || s.release(r.Candidate) != nil {
		return nil
	}
	next := &v1.Review{
		Candidate:      r.Candidate,
		Generation:     r.Generation,
		Submitter:      r.Submitter,
		Prior:          slices.Clone(r.Prior),
		Blockers:       slices.Clone(r.Blockers),
		Carried:        maps.Clone(r.Carried),
		TargetedRepair: r.TargetedRepair,
		Stage:          r.Stage,
		Started:        now.UnixMilli(),
	}
	if !s.restoreStage(r, next) {
		return nil
	}
	for _, id := range k.Submission.Changes {
		s.change(id).Phase = reviewing
	}
	s.Reviews = append(s.Reviews, next)
	return next
}

const legacyAdmission = "insufficient Review starts or time including later stages"

func (s *state) completeMateriality(r *v1.Review) bool {
	if r.Plan == nil || len(r.Findings) == 0 || len(r.Assignments) < 2 {
		return false
	}
	var assessments int
	for _, id := range r.Assignments {
		i := s.invocation(id)
		if i.GetReviewTask() == nil || i.State != ended || i.Stopped || !completeTask(i) {
			return false
		}
		switch i.ReviewTask.Stage {
		case materiality:
			assessments++
			if len(i.ReviewTask.Claims) == 0 {
				return false
			}
		case discovery:
		default:
			return false
		}
	}
	return assessments == 1
}

func (s *state) restoreStage(r, next *v1.Review) bool {
	switch {
	case r.Gap == legacyAdmission && r.Stage == materiality && s.completeMateriality(r):
		// Keep the original discovery charge, IDs and independent verdicts.
		// Resume the decision without repeating discovery.
		next.Assignments = slices.Clone(r.Assignments)
		next.Findings = slices.Clone(r.Findings)
		next.Risk = r.Risk
		next.Plan = &v1.ReviewPlan{Gaps: r.Plan.Gaps}
	case r.Gap == legacyAdmission && r.Stage == planning && len(r.Assignments) == 0 && len(r.Discovered) > 0:
		next.Discovered = slices.Clone(r.Discovered)
		next.Risk = r.Risk
	case r.Stage == planning:
		scope := s.retestScope(r)
		if len(scope) == 0 {
			return false
		}
		// An older planner may have copied the whole prior ledger.
		next.Blockers = nil
		for _, id := range r.Prior {
			prior := s.lastReview(s.candidate(id))
			if prior.Conclusion != v1.Conclusion_CONCLUSION_ACCEPTED {
				s.inheritClosure(next, prior)
			}
			next.TargetedRepair = next.TargetedRepair || prior.TargetedRepair
		}
		extendBlockers(next, scope)
	default:
		return false
	}

	return true
}

// An explicit grant on an interrupted wave reopens only the unresolved
// material questions. Never reissue an old per-Finding verification fanout.
func (s *state) resumeVerification(last *v1.Review, risk string, now time.Time) bool {
	if last.Stage != verification {
		return false
	}
	next := &v1.Review{
		Candidate: last.Candidate, Generation: last.Generation, Submitter: last.Submitter,
		Stage: materiality, Prior: slices.Clone(last.Prior), Blockers: slices.Clone(last.Blockers),
		Plan: last.Plan, Findings: slices.Clone(last.Findings), Risk: last.Risk, Started: now.UnixMilli(),
	}
	for _, id := range last.Assignments {
		i := s.invocation(id)
		if i.ReviewTask.Stage != verification || completeTask(i) && !i.Stopped {
			next.Assignments = append(next.Assignments, id)
		}
	}
	for _, id := range s.candidate(last.Candidate).Submission.Changes {
		s.change(id).Phase = reviewing
	}
	s.Reviews = append(s.Reviews, next)
	s.reconcilePrior(next, risk, now)
	return true
}

func (s *state) reconcilePrior(r *v1.Review, risk string, now time.Time) {
	var m *v1.ReviewTask
	outcomes := make(map[string]string)
	for _, id := range slices.Backward(r.Assignments) {
		t := s.invocation(id).ReviewTask
		if t.Stage == materiality {
			m = t
			break
		}
		if t.Stage == verification {
			for _, v := range t.Verdicts {
				outcomes[v.Finding] = v.Result
			}
		}
	}
	var missing []string
	for _, v := range m.GetVerdicts() {
		if v.SameAs != "" {
			continue
		}
		switch v.Result {
		case blockingClaim:
			if slices.Contains(r.Blockers, v.Finding) {
				continue
			}
		case investigateClaim, observeClaim:
		default:
			continue
		}
		switch outcomes[v.Finding] {
		case confirmedClaim:
			r.Blockers = append(r.Blockers, v.Finding)
		case "refuted":
		default:
			missing = append(missing, v.Finding)
		}
	}
	if m == nil {
		s.incomplete(r, "missing materiality ledger", now)
		return
	}
	if len(missing) == 0 {
		s.finalTask(r, decision, now)
		return
	}
	r.Stage = materiality
	s.task(r, "resolve remaining questions: "+risk, nil, missing)
}

// A resumed verdict is already inherited. Pre-upgrade Director routes can
// also name a distinct Finding recorded on the failed Candidate.
func extendBlockers(r *v1.Review, ids []string) {
	for _, id := range ids {
		if !slices.Contains(r.Blockers, id) {
			r.Blockers = append(r.Blockers, id)
		}
	}
}
