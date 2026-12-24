package delivery

import (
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
		i.Status == inconclusive && completeTask(i)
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
		sub := f.Evidence.GetSubject()
		if sub.GetKind() != candidateKind || sub.Id != prior.Candidate || f.Revision != old.Revision ||
			f.Generation != s.Generation || f.UnixMillis < prior.Sealed || !slices.Contains(k.Submission.Changes, f.CorrectionChange) {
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

// Older controllers sealed planning before assigning a Reviewer. Keep that
// receipt intact. Append one successor only while it is still the latest
// Review on a current Candidate, carrying the unused time and starts forward.
func (s *state) recoverRetest(r *v1.Review, now time.Time) *v1.Review {
	if r.Stage != planning || r.Sealed == 0 || r.Conclusion != v1.Conclusion_CONCLUSION_INCONCLUSIVE ||
		s.Execution != active || s.closed() || r.Generation != s.Generation {
		return nil
	}
	k := s.candidate(r.Candidate)
	if !s.current(k) || s.lastReview(k) != r || s.release(r.Candidate) != nil {
		return nil
	}
	scope := s.retestScope(r)
	if len(scope) == 0 {
		return nil
	}
	next := &v1.Review{
		Candidate: r.Candidate, Generation: r.Generation, Submitter: r.Submitter,
		Prior: slices.Clone(r.Prior), Blockers: append(slices.Clone(r.Blockers), scope...),
		Stage: planning, Capacity: r.Capacity, Remaining: r.Remaining, Started: now.UnixMilli(),
		Deadline: now.UnixMilli() + remainingWindow(r, now.UnixMilli()),
	}
	s.Reviews = append(s.Reviews, next)
	return next
}
