package brief

import (
	"slices"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// CorrectionExpected returns the obligation retained for the Engineer and
// subsequent retests. A later Closure can change the correction actor.
func CorrectionExpected(d *v1.Design, f *v1.Finding) string {
	if f.GetCorrectionActor() == "" {
		return ""
	}
	for _, i := range slices.Backward(d.Invocations) {
		t := i.ReviewTask
		if t.GetStage() != "materiality" && t.GetStage() != "assessment" {
			continue
		}
		for _, v := range t.Verdicts {
			if v.Finding != f.Id || v.Expected == "" {
				continue
			}
			if slices.ContainsFunc(d.Reviews, func(r *v1.Review) bool {
				return r.Conclusion == v1.Conclusion_CONCLUSION_CHANGES_REQUESTED &&
					slices.Contains(r.Assignments, i.Id) && slices.Contains(r.Blockers, f.Id)
			}) {
				return v.Expected
			}
		}
	}
	return ""
}
