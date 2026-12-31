package fleet

import "fmt"

// ProjectLimit is an additional ceiling across linked worktrees and Design
// accounts. It never funds a request. Keep spent and the last decision even
// when the limit is lifted, so replay cannot reset the account.
type ProjectLimit struct {
	Total   int64  `json:"total"`
	Spent   int64  `json:"spent"`
	Message string `json:"message"`
	Lifted  bool   `json:"lifted,omitempty"`
}

func (s *state) changeLimit(change PolicyChange) error {
	id := change.Project
	if id == "" || change.Message == "" {
		return ErrInvalid
	}
	a := s.ProjectLimits[id]
	if a.Message == change.Message {
		return nil
	}
	if a.Message != change.Prior {
		return fmt.Errorf("%w: project limit changed", ErrStale)
	}
	if change.Limit == nil || *change.Limit < 0 {
		return ErrInvalid
	}
	for _, m := range s.Hosts {
		for _, t := range s.pendingProbes(m) {
			if r := s.Live[t.Request]; r.Request.Project == id && r.CeilingMicros > 0 {
				return ErrBusy
			}
		}
	}
	a.Total, a.Lifted, a.Message = *change.Limit, change.Action == "unlimit", change.Message
	fill(&s.ProjectLimits)
	s.ProjectLimits[id] = a
	s.Offer = nil
	s.Epoch++
	return nil
}

func (s *state) projectRemaining(id, except string) (int64, bool) {
	a, ok := s.ProjectLimits[id]
	if !ok || a.Lifted {
		return 0, false
	}
	var held int64
	for key, r := range s.Live {
		if r.Request.Project == id && key != except {
			held = addCost(held, r.CeilingMicros)
		}
	}
	for _, r := range s.Unanswered {
		if r.Request.Project == id {
			held = addCost(held, r.CeilingMicros)
		}
	}
	return max(a.Total-a.Spent, 0) - held, true
}

func (pl *planner) adjustBudget(q Request, delta int64) {
	pl.budget[q.Budget] += delta
	if _, ok := pl.remaining[q.Project]; ok {
		pl.remaining[q.Project] += delta
	}
}
