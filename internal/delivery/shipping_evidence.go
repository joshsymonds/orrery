package delivery

import (
	"context"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/knowledge"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// carryEvidence lets the agents of a combination read what the agents of its sources, and of an earlier combination
// of them, measured and reported. They judge whether it still applies. It satisfies no check and no Review.
func (c *Controller) carryEvidence(ctx context.Context, s, earlier *state) error {
	changes := map[string][]string{}
	var order []string
	for _, m := range s.combination().Members {
		if !slices.Contains(order, m.Design) {
			order = append(order, m.Design)
		}
		changes[m.Design] = append(changes[m.Design], m.Changes...)
	}
	for _, id := range order {
		from, err := c.load(ctx, id)
		if err != nil {
			return err
		}
		if failure := c.carryFrom(ctx, s, from, changes[id]); failure != nil {
			return failure
		}
	}
	if earlier == nil {
		return nil
	}
	if err := c.carryRetests(ctx, s, earlier); err != nil {
		return err
	}
	return c.carryFrom(ctx, s, earlier, []string{combinationChange})
}

func (c *Controller) carryFrom(ctx context.Context, s, from *state, changes []string) error {
	for _, o := range from.Observations {
		// The controller's checks have their own rules, and what another record's agents found comes from that record.
		if from.invocation(o.Actor) == nil || !from.concerns(o.Evidence.GetSubject(), changes) ||
			!slices.Contains([]string{workspaceCapture, baseCapture, knowledge.Reported}, o.Origin) {
			continue
		}
		o = proto.CloneOf(o)
		if err := c.restoreOutput(ctx, from, o); err != nil {
			return err
		}
		named := func(id string) string { return from.id + "/" + id }
		if a := from.attempt(o.Attempt); a != nil {
			a = proto.CloneOf(a)
			// Its execution belongs to the source's record.
			a.Id, a.Observation, a.Execution = named(a.Id), named(o.Id), ""
			a.Subject = subject(changeKind, combinationChange)
			o.Attempt = a.Id
			s.Attempts = append(s.Attempts, a)
		}
		o.Id = named(o.Id)
		e := o.Evidence
		e.Subject = subject(changeKind, combinationChange)
		for n, id := range e.Observations {
			e.Observations[n] = named(id)
		}
		if from.combination() == nil {
			for n, id := range e.Blueprints {
				e.Blueprints[n] = from.id + "." + id
			}
		}
		s.Observations = append(s.Observations, o)
	}
	return nil
}

// concerns reports whether a subject is one of the Changes, or part or a Candidate of one.
func (s *state) concerns(about *v1.Subject, changes []string) bool {
	switch about.GetKind() {
	case changeKind:
		return slices.Contains(changes, about.Id)
	case assignmentKind:
		return slices.Contains(changes, s.assignment(about.Id).GetChange())
	case candidateKind:
		return slices.ContainsFunc(s.candidate(about.Id).GetSubmission().GetChanges(), func(id string) bool {
			return slices.Contains(changes, id)
		})
	default:
		return false
	}
}
