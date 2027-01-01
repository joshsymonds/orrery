package delivery

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/protocol"
)

func (s *state) validateRoute(k *v1.Candidate, t *v1.ReviewTask, v *v1.Verdict) error {
	change := cmp.Or(v.Change, k.Assembler)
	if !adjudicator(t.Stage) || v.Result != correctClaim || v.SameAs != "" ||
		!slices.Contains(k.Submission.Changes, change) {
		return denied("route a canonical correction to a constituent Change")
	}
	if len(v.Owned) == 0 {
		return nil
	}
	if !paths(v.Owned, s.change(change).Commission.Owned) {
		return denied("delegate only paths owned by this Change")
	}
	for _, id := range s.lastReview(k).Assignments {
		for _, other := range s.invocation(id).ReviewTask.Verdicts {
			for _, a := range other.Owned {
				for _, b := range v.Owned {
					if overlappingPaths(a, b) {
						return invalid("overlapping work must stay with one owner")
					}
				}
			}
		}
	}
	return nil
}

// Materiality owns the decision. Follow-up evidence only reopens the
// questions it asked, preserving earlier routes and independent fixes.
func (s *state) finishMateriality(r *v1.Review, t *v1.ReviewTask, now time.Time) {
	if !t.Scored || s.legacyHandoff(r) {
		s.finalTask(r, decision, now)
		return
	}
	r.Execution = r.Assignments[len(r.Assignments)-1]
	proposals, legacy := s.proposedCorrections(r)
	// Assessment can be new while its Materiality handoff predates expected.
	// Preserve that handoff instead of comparing a partial set of obligations.
	if len(proposals) > 0 && !legacy {
		ids := make([]string, 0, len(proposals))
		for _, v := range proposals {
			ids = append(ids, v.Finding)
		}
		r.Stage = scopeStage
		s.task(r, scopeRigidity, nil, ids)
		s.task(r, scopeConformance, nil, slices.Clone(ids))
		return
	}
	s.dispatchCorrections(r, proposals, now)
}

// Keep the original verdicts in ledger order, including the routes chosen
// before any follow-up investigation. Only canonical corrections are proposed.
func (s *state) proposedCorrections(r *v1.Review) (proposals []*v1.Verdict, legacy bool) {
	for _, id := range r.Assignments {
		a := s.invocation(id).ReviewTask
		if !adjudicator(a.Stage) {
			continue
		}
		for _, v := range a.Verdicts {
			if v.SameAs == "" && (v.Result == correctClaim || v.Result == blockingClaim) {
				proposals = append(proposals, v)
				legacy = legacy || !a.RequireExpected
			}
		}
	}
	return proposals, legacy
}

func (s *state) dispatchCorrections(r *v1.Review, proposals []*v1.Verdict, now time.Time) {
	k := s.candidate(r.Candidate)
	if len(proposals) == 0 {
		if len(r.ReopenedGroups) > 0 || s.owesClosure(r) || len(r.Blockers) > 0 {
			s.finalTask(r, closure, now)
			return
		}
		r.Sealed, r.Conclusion = now.UnixMilli(), v1.Conclusion_CONCLUSION_ACCEPTED
		s.offer(k)
		return
	}
	i := s.invocation(r.Execution)
	var fixes []string
	for _, v := range proposals {
		fixes = append(fixes, v.Finding)
		if v.Change != "" {
			i.ReviewTask.Routes = append(i.ReviewTask.Routes, &v1.Correction{Finding: v.Finding, Change: v.Change})
		}
	}
	r.Sealed = now.UnixMilli()
	r.Conclusion = v1.Conclusion_CONCLUSION_CHANGES_REQUESTED
	s.correctionBatch(i, k, fixes)
	for _, v := range proposals {
		if len(v.Owned) == 0 {
			continue
		}
		f := s.finding(v.Finding)
		text := "Correct " + f.Id + " at " + f.Claim.GetAnchor() + ". " + f.Claim.GetFailure()
		if v.Expected != "" {
			text += " Expected: " + v.Expected
		}
		brief, _ := capture.Prose(text + " Reproduce: " + f.Claim.GetReproduce() + " Evidence: " + v.Evidence)
		s.startAssignment(s.change(f.CorrectionChange), &v1.Delegate{
			Id:    protocol.NewDeliverySession(implementer),
			Title: "Correction " + f.Id,
			Base:  k.Revision,
			Brief: brief,
			Owned: slices.Clone(v.Owned),
		})
	}
}

func (s *state) legacyHandoff(r *v1.Review) bool {
	for _, id := range r.Assignments {
		a := s.invocation(id).ReviewTask
		if a.Stage == materiality && !a.Scored {
			return true
		}
	}
	return false
}

func overlappingPaths(a, b string) bool {
	return strings.TrimSuffix(a, "/") == strings.TrimSuffix(b, "/") || paths([]string{a}, []string{b}) ||
		paths([]string{b}, []string{a})
}
