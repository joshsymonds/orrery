package brief

import (
	"slices"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

const correctionCause = "correction"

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

// A batch notice names the decision, whose original summary may still
// advocate a correction dismissed in arbitration.
func (p *page) correctionBatch(d *v1.Design, n *v1.Notice) bool {
	var change string
	for _, i := range d.Invocations {
		if i.Id == n.Recipient && i.Role == Engineer {
			change = i.Subject.GetId()
			break
		}
	}
	if change == "" {
		return false
	}
	var entries []string
	for _, f := range d.Findings {
		if f.CorrectionChange == change && f.CorrectionActor == n.Source {
			if expected := CorrectionExpected(d, f); expected != "" {
				entries = append(entries, facts(f.Id, clip(expected, maxExtract)))
			}
		}
	}
	p.list("Expected", entries)
	return len(entries) > 0
}
