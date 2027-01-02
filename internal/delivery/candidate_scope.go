package delivery

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// Both reports use the same frozen ordering. Resolve their aliases here,
// keeping the original IDs out of the independent comparisons.
func (s *state) joinCandidateScope(r *v1.Review, tasks []*v1.Invocation, now time.Time) {
	proposals, _ := s.proposedCorrections(r)
	if len(tasks) != 2 || tasks[0].ReviewTask.Scope != scopeRigidity || tasks[1].ReviewTask.Scope != scopeConformance {
		s.incomplete(r, "missing Candidate scope comparison", now)
		return
	}
	disputed := make(map[string]bool)
	for _, i := range tasks {
		t := i.ReviewTask
		if !slices.EqualFunc(t.Claims, proposals, func(id string, v *v1.Verdict) bool { return id == v.Finding }) {
			s.incomplete(r, "changed Candidate scope", now)
			return
		}
		for _, concern := range t.ScopeReport.Concerns {
			if len(concern.GetSubjects()) == 0 {
				s.incomplete(r, "missing Candidate scope subject", now)
				return
			}
			for _, alias := range concern.Subjects {
				disputed[alias] = true
			}
		}
	}
	var claims []string
	for n, v := range proposals {
		if disputed[strconv.Itoa(n+1)] {
			claims = append(claims, v.Finding)
		}
	}
	switch {
	case len(claims) != len(disputed):
		s.incomplete(r, "unknown Candidate scope subject", now)
	case len(claims) > 0:
		r.Stage = arbitrationStage
		s.task(r, "resolve disputed obligations", nil, claims)
	default:
		s.dispatchCorrections(r, proposals, now)
	}
}

func (s *state) resolveArbitration(r *v1.Review, task *v1.ReviewTask, now time.Time) {
	dismissed := make(map[string]bool)
	for _, v := range task.Verdicts {
		switch v.Result {
		case dismissClaim:
			dismissed[v.Finding] = true
		case correctClaim:
			// Retain the original obligation and route.
		default:
			// A completed gap sends no corrections. Fresh Discovery owes
			// Closure only for work dispatched before this arbitration.
			r.Blockers = slices.DeleteFunc(r.Blockers, func(id string) bool {
				return s.finding(id).CorrectionActor == ""
			})
			s.incomplete(r, "unresolved obligation "+v.Finding+": "+v.Evidence, now)
			return
		}
	}
	// Blockers can also contain earlier corrections still owed Closure.
	r.Blockers = slices.DeleteFunc(r.Blockers, func(id string) bool { return dismissed[id] })
	proposals, _ := s.proposedCorrections(r)
	proposals = slices.DeleteFunc(proposals, func(v *v1.Verdict) bool { return dismissed[v.Finding] })
	s.dispatchCorrections(r, proposals, now)
}

const arbitrationGuide = `Resolve only the disputed obligations against the agreement. Consider the combined effect of each concern. Preserve valid engineering choices and necessary safeguards. For each assigned Finding ID give "verdict":{"finding":"id","result":"correct","evidence":"why the obligation is necessary"}. Use correct to retain the original obligation, dismiss to drop it, or gap with the precise unresolved question for the Director. No rating, routing, replacement obligation or further investigation. Return done after all verdicts, otherwise blocked.`

func (s *state) arbitrationEvidence(p *strings.Builder, r *v1.Review, task *v1.ReviewTask) {
	disputed := make(map[string]bool, len(task.Claims))
	for _, id := range task.Claims {
		disputed[id] = true
	}
	proposals, _ := s.proposedCorrections(r)
	for n, v := range proposals {
		if disputed[v.Finding] {
			fmt.Fprintf(p, "Subject %d ID %s expected %q evidence %q\n", n+1, v.Finding, v.Expected, v.Evidence)
		}
	}
	for _, id := range r.Assignments {
		t := s.invocation(id).ReviewTask
		for _, v := range t.Verdicts {
			if disputed[v.Finding] && (t.Stage == verification || t.Stage == experiment ||
				v.Result == investigateClaim || v.Result == observeClaim) {
				fmt.Fprintf(p, "ID %s %s %q\n", v.Finding, v.Result, v.Evidence)
			}
		}
		for _, concern := range t.ScopeReport.GetConcerns() {
			fmt.Fprintf(
				p,
				"Subjects %v basis %q counterexample %q\n",
				concern.Subjects,
				concern.Basis,
				concern.Counterexample,
			)
		}
	}
}
