package delivery

import (
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// The model chooses equivalence. Validate the complete set before linking
// anything, so ordering is immaterial and chains cannot erase a distinct risk.
func (s *state) groupFindings(t *v1.ReviewTask) bool {
	byID := make(map[string]*v1.Verdict)
	for _, v := range t.Verdicts {
		byID[v.Finding] = v
	}
	for _, v := range t.Verdicts {
		if v.SameAs == "" {
			continue
		}
		root := byID[v.SameAs]
		if root == nil || root.SameAs != "" || root.Result != v.Result || s.finding(v.Finding) == nil {
			return false
		}
	}
	for _, v := range t.Verdicts {
		if v.SameAs != "" {
			s.finding(v.Finding).DuplicateOf = v.SameAs
		}
	}
	return true
}

// Read only the current materiality wave. Earlier sealed investigations
// remain available as evidence after a scoped recovery.
func (s *state) questionsFor(r *v1.Review) (all, runtime []string) {
	for _, id := range slices.Backward(r.Assignments) {
		t := s.invocation(id).ReviewTask
		if t.Stage != materiality && t.Stage != verification {
			continue
		}
		for _, v := range t.Verdicts {
			if v.SameAs != "" {
				continue
			}
			if t.Stage == materiality && (v.Result == observeClaim || v.Result == investigateClaim) {
				all = append(all, v.Finding)
			}
			if v.Result == observeClaim {
				runtime = append(runtime, v.Finding)
			}
		}
		if t.Stage == materiality {
			break
		}
	}
	return all, runtime
}

func (s *state) resolveQuestions(r *v1.Review, now time.Time) {
	all, runtime := s.questionsFor(r)
	switch {
	case len(runtime) > 0:
		s.measure(r, runtime)
	case len(all) > 0:
		s.assessClaims(r, all)
	default:
		// An older controller commissioned automatic verification. Preserve
		// independent outcomes and return unresolved questions to materiality.
		s.reconcilePrior(r, "unresolved prior evidence", now)
	}
}

func (s *state) resolveAssessment(r *v1.Review, t *v1.ReviewTask, now time.Time) {
	for _, v := range t.Verdicts {
		switch v.Result {
		case blockingClaim, correctClaim:
			r.Blockers = append(r.Blockers, v.Finding)
		case claimGap:
			s.incomplete(r, "unresolved material question "+v.Finding, now)
			return
		}
	}
	s.finishMateriality(r, t, now)
}

func (s *state) measure(r *v1.Review, ids []string) {
	r.Stage = experiment
	s.task(r, "independent experimental Engineer", nil, ids)
}

func (s *state) assessClaims(r *v1.Review, ids []string) {
	r.Stage = assessment
	s.task(r, "resolve outstanding material questions", nil, ids)
}

// Closure can commission a batch, then must decide on the resulting evidence.
// A second request leaves a visible gap rather than starting a conversation.
func (s *state) closureExperiment(r *v1.Review, i *v1.Invocation, now time.Time) bool {
	var ids []string
	for _, v := range i.ReviewTask.Verdicts {
		if v.Result == observeClaim {
			ids = append(ids, v.Finding)
		}
	}
	if len(ids) == 0 {
		return false
	}
	for _, id := range r.Assignments {
		if s.invocation(id).ReviewTask.Stage == experiment {
			s.incomplete(r, "closure still needs evidence", now)
			return true
		}
	}
	s.measure(r, ids)
	return true
}

func (s *state) measured(r *v1.Review, t *v1.ReviewTask, now time.Time) {
	for _, v := range t.Verdicts {
		if v.Result == claimGap {
			s.incomplete(r, "missing experimental evidence for "+v.Finding, now)
			return
		}
	}
	if lead := s.invocation(r.Execution); lead.GetReviewTask().GetStage() == closure {
		if completeTask(lead) {
			carryMeasured(r, lead)
		}
		s.finalTask(r, closure, now)
		return
	}
	ids, _ := s.questionsFor(r)
	s.assessClaims(r, ids)
}

func (s *state) experimentReceipt(t *v1.ReviewTask, id string) bool {
	a := s.attempt(id)
	if a == nil || a.Ended == 0 || a.Origin != workspaceCapture || a.Observation != id ||
		s.invocation(a.Actor).GetReviewTask() != t {
		return false
	}
	for _, o := range s.Observations {
		if o.Id == id && o.Actor == a.Actor && o.ExitCode != nil && o.GetExitCode() != capture.NoExit &&
			o.Revision == s.invocation(a.Actor).Base {
			return true
		}
	}
	return false
}

func (s *state) reviewObservation(i *v1.Invocation, o *v1.Observation) bool {
	switch i.ReviewTask.Stage {
	case materiality, assessment:
		return true
	case experiment:
		return o.Actor == i.Id
	case closure, decision:
		r := s.reviewFor(i)
		actor := s.invocation(o.Actor)
		if actor.GetReviewTask().GetStage() != experiment || !slices.Contains(r.Assignments, o.Actor) {
			return false
		}
		for _, v := range actor.ReviewTask.Verdicts {
			if v.Result == observedResult && v.Evidence == o.Id {
				return true
			}
		}
	}
	return false
}
