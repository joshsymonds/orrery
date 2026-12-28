package delivery

import (
	"slices"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// Keep the question identity across a transfer of Release responsibility.
// Only a question routed to the owner can be answered via the owner signal.
func (f *shipFacts) questions(s *state) {
	for _, w := range s.Waits {
		q := w.Reason
		if w.Satisfied || q.GetQuestionId() == "" {
			continue
		}
		i := s.invocation(w.Recipient)
		if i == nil || i.Role != shipper || i.Generation != s.Generation {
			continue
		}
		r := s.release(i.Subject.Id)
		current := s.invocation(r.GetExecution())
		if r == nil || completed(r) || current.GetRole() != shipper || current.Stopped || !s.authorized(current) {
			continue
		}
		id := s.id + "/" + q.QuestionId
		who := "Director"
		if s.respondent(nil, current) && !s.delegated() && s.ownerShipQuestion(r, q) {
			who = "owner"
			f.targets = append(
				f.targets,
				shipTarget{
					Action:     shipAnswer,
					ID:         id,
					Design:     s.id,
					Generation: s.Generation,
					Event:      q.Event,
					Candidate:  r.Candidate,
				},
			)
		}
		f.rows = append(f.rows, "Waiting for "+who+" · "+id+" · "+q.Detail)
	}
}

// A delegated combination asks through its lead Director. Changing mandates
// must not turn that earlier question into an owner instruction.
func (s *state) ownerShipQuestion(r *v1.Release, q *v1.Signal) bool {
	return s.combination().GetId() == r.Batch && slices.ContainsFunc(s.Notices, func(n *v1.Notice) bool {
		return n.Recipient == owner && n.QuestionId == q.QuestionId
	})
}

// Setting a batch aside discards its unwritten plan. When the same assembly
// resumes with the same Candidate, route only the selected wait to the new
// Shipper, in the transaction that records the answer. Never wake the old one.
func (s *state) routeShipAnswer(t shipTarget) {
	for _, w := range s.Waits {
		if !w.Satisfied && s.id+"/"+w.Reason.GetQuestionId() == t.ID && w.Reason.Event == t.Event {
			w.Recipient = s.release(t.Candidate).Execution
			return
		}
	}
}
