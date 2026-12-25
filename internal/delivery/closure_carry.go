package delivery

import (
	"maps"
	"slices"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// Trust only the independent lead's complete ledger for this frozen revision.
// The original Review and every verdict remain available by execution ID.
func (s *state) fixedVerdicts(r *v1.Review) map[string]string {
	if r.Generation != s.Generation || r.Stage != closure || r.Sealed == 0 {
		return nil
	}
	i := s.invocation(r.Execution)
	if i.GetReviewTask().GetStage() != closure || i.State != ended || !completeTask(i) ||
		i.Generation != s.Generation || i.Subject.GetId() != r.Candidate || i.Base != s.candidate(r.Candidate).Revision {
		return nil
	}
	return fixedLedger(i, r.Blockers)
}

func fixedLedger(i *v1.Invocation, blockers []string) map[string]string {
	if len(i.ReviewTask.Verdicts) != len(blockers) {
		return nil
	}
	pending := make(map[string]bool, len(blockers))
	for _, id := range blockers {
		pending[id] = true
	}
	fixed := make(map[string]string)
	for _, v := range i.ReviewTask.Verdicts {
		if !pending[v.Finding] || !boundedText(v.Evidence) {
			return nil
		}
		delete(pending, v.Finding)
		if v.Result == fixedClaim {
			fixed[v.Finding] = i.Id
		}
	}
	return fixed
}

func (s *state) inheritClosure(next, prior *v1.Review) {
	fixed := s.settledBlockers(prior)
	if next.Carried == nil {
		next.Carried = make(map[string]string)
	}
	if prior.Generation == s.Generation {
		maps.Copy(next.Carried, prior.Carried)
	}
	maps.Copy(next.Carried, fixed)
	for _, id := range prior.Blockers {
		if fixed[id] == "" && !slices.Contains(next.Blockers, id) {
			next.Blockers = append(next.Blockers, id)
		}
	}
	// In mixed assemblies any unresolved input keeps its obligation.
	for _, id := range next.Blockers {
		delete(next.Carried, id)
	}
}

// A different reading of the same tree cannot undo a settled verdict.
func (s *state) regression(r *v1.Review, v *v1.Verdict) bool {
	source := s.invocation(r.Carried[v.Finding])
	if source == nil || v.Result != remainingClaim || source.Base == s.candidate(r.Candidate).Revision {
		return false
	}
	for _, prior := range slices.Backward(s.Reviews) {
		if prior == r || prior.Generation != r.Generation || prior.Candidate != r.Candidate {
			continue
		}
		if s.fixedVerdicts(prior) != nil {
			return false
		}
	}
	return true
}

// After measurement reassess only questions left open by the sealed lead.
func carryMeasured(r *v1.Review, lead *v1.Invocation) {
	fixed := fixedLedger(lead, r.Blockers)
	if len(fixed) == 0 {
		return
	}
	if r.Carried == nil {
		r.Carried = make(map[string]string)
	}
	maps.Copy(r.Carried, fixed)
	r.Blockers = slices.DeleteFunc(r.Blockers, func(id string) bool { return fixed[id] != "" })
}

// Before carry-forward, a second Discovery copied the previous blockers
// into its Materiality decision alongside newly routed work. Read the
// original sealed evidence without rewriting either historical Review.
func (s *state) settledBlockers(r *v1.Review) map[string]string {
	if r.Stage != materiality || r.Sealed == 0 || r.Generation != s.Generation {
		return s.fixedVerdicts(r)
	}
	fixed := make(map[string]string)
	for _, id := range r.Prior {
		prior := s.lastReview(s.candidate(id))
		if prior == nil || prior == r || prior.Sealed > r.Started {
			continue
		}
		for finding, source := range s.fixedVerdicts(prior) {
			if slices.Contains(r.Blockers, finding) && s.finding(finding).GetCorrectionActor() != r.Execution {
				fixed[finding] = source
			}
		}
	}
	return fixed
}
