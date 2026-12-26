package knowledge

import (
	"slices"

	"google.golang.org/protobuf/proto"

	owed "github.com/joshsymonds/orrery/internal/delivery/obligation"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// WithConditions derives the owner and successor assessment, and what is owed, from the recorded
// decisions. The derived values never go back into the write model.
func WithConditions(d *v1.Design) *v1.Design {
	out := proto.CloneOf(d)
	times := map[string]int64{}
	for _, h := range d.History {
		if h.Cause == "return" {
			times[h.Actor] = h.UnixMillis
		}
	}
	for _, c := range out.Changes {
		reviewConditions(out, c, times)
	}
	if len(d.Agreements) > 0 {
		out.Scope = owed.Of(d)
	}
	return out
}

func reviewConditions(d *v1.Design, c *v1.Change, times map[string]int64) {
	c.Conditions = nil
	c.AssessedGeneration = 0
	assessed := false
	for _, r := range d.Reviews {
		k := candidate(d, r.Candidate)
		if !slices.Contains(k.GetSubmission().GetChanges(), c.Commission.Id) || r.Conclusion == 0 {
			continue
		}
		cond := &v1.Condition{
			Name:       "Accepted",
			Subject:    &v1.Subject{Kind: candidateKind, Id: r.Candidate},
			Generation: r.Generation,
			Source:     r.Execution,
			UnixMillis: times[r.Execution],
			Reason:     r.Conclusion.String(),
		}
		if r.Conclusion != v1.Conclusion_CONCLUSION_INCONCLUSIVE {
			cond.Value = proto.Bool(r.Conclusion == v1.Conclusion_CONCLUSION_ACCEPTED)
		}
		c.Conditions = append(c.Conditions, cond)
		if r.Candidate == c.Candidate {
			c.AssessedGeneration = max(c.AssessedGeneration, r.Generation)
		}
		if r.Candidate == c.Candidate && r.Generation == d.Generation {
			assessed = true
		}
	}
	if !assessed && c.Candidate != "" {
		c.Conditions = append(
			c.Conditions,
			&v1.Condition{
				Name:       "Accepted",
				Subject:    &v1.Subject{Kind: candidateKind, Id: c.Candidate},
				Generation: d.Generation,
				Reason:     "No Review of this Candidate against the current agreement",
			},
		)
	}
}
