package delivery

import (
	"slices"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// A wait can outlive a turn. An event cannot undo an outcome already returned.
func awaits(i *v1.Invocation) bool {
	return i.Status == blocked || i.Role == director
}

func (s *state) blockedEngineer(ch *v1.Change, i *v1.Invocation) {
	for _, n := range s.Notices {
		if n.Recipient == i.Id && n.DeliveredTo == "" && !n.Acknowledged && n.Cause != "answer "+n.Source {
			s.assign(ch, n.Cause)
			return
		}
	}
	if !slices.ContainsFunc(s.Waits, func(w *v1.Dependency) bool { return w.Recipient == i.Id }) {
		s.notify(owner, i.Id, "Engineer blocked")
	}
}

func (s *state) ask(i *v1.Invocation, q *v1.Signal) {
	if s.Waits[len(s.Waits)-1].Satisfied {
		return
	}
	cause := "question " + q.Event
	switch i.Role {
	case director:
		s.notify(owner, i.Id, q.Event)
	case implementer:
		s.inform(s.change(s.assignment(i.Subject.Id).Change), i.Id, cause)
	default:
		for _, recipient := range slices.Backward(s.Invocations) {
			if recipient.Role == director && recipient.Generation == s.Generation &&
				(recipient.State == running || recipient.State == queued) {
				s.notify(recipient.Id, i.Id, cause)
				return
			}
		}
		s.enqueue(director, cause, s.agreement().Base, subject(designKind, s.id))
	}
}

func (s *state) answer(i *v1.Invocation, answer *v1.Signal) error {
	for _, w := range s.Waits {
		if w.Satisfied || w.Reason.Event != answer.Event {
			continue
		}
		asker := s.invocation(w.Recipient)
		if asker.Role != implementer || s.assignment(asker.Subject.Id).Change != i.Subject.Id {
			continue
		}
		s.Signals = append(s.Signals, answer)
		s.match(w, answer)
		return nil
	}
	return denied("answer a question from your Assignment")
}
