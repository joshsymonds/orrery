package delivery

import (
	"slices"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// A wait can outlive a turn. An event cannot undo an outcome already returned.
func awaits(i *v1.Invocation) bool {
	return i.Status == blocked || i.Role == engineer && i.Status == ready || i.Role == director ||
		i.Role == reviewer && i.Status == inconclusive
}

const engineerBlocked = "Engineer blocked"

func (s *state) blockedEngineer(ch *v1.Change, i *v1.Invocation) {
	if s.forwardWork(i) {
		return
	}
	if s.awaitingAssignment(ch) {
		return
	}
	if !s.waitingForAnswer(i.Id) {
		if s.Execution == paused {
			s.notify(owner, i.Id, engineerBlocked)
			return
		}
		s.direct(i.Id, engineerBlocked, s.agreement().Base)
	}
}

func (s *state) ask(i *v1.Invocation, q *v1.Signal) {
	if s.Waits[len(s.Waits)-1].Satisfied {
		return
	}
	if s.combination() != nil && i.Role == shipper && s.delegated() && !s.correctionQuestion(i, q) {
		return // The lane relays this wait to the lead source's Director.
	}
	cause := "question " + q.Event
	before := len(s.Notices)
	switch i.Role {
	case director:
		s.notify(owner, i.Id, q.Event)
	case implementer:
		s.inform(s.change(s.assignment(i.Subject.Id).Change), i.Id, cause)
	default:
		s.direct(i.Id, cause, s.agreement().Base)
	}
	// Several questions from one Engineer can share an event and a Director turn.
	if len(s.Notices) > before {
		s.Notices[before].QuestionId = q.QuestionId
	}
}

// Only an owner conversation can direct a Design. Preserve an unbound
// Design's events for the owner until a conversation is attached.
func (s *state) direct(source, cause, _ string) *v1.Invocation {
	if s.DirectorSession == "" {
		s.notify(owner, source, cause)
		return &v1.Invocation{Id: owner}
	}
	s.notify(s.DirectorSession, source, cause)
	return s.invocation(s.DirectorSession)
}

func (s *state) questionAsker(w *v1.Dependency) *v1.Invocation {
	if !pendingWait(w) || w.Reason.QuestionId == "" {
		return nil
	}
	i := s.invocation(w.Recipient)
	if i == nil || i.Stopped || !s.currentRecipient(i) || !s.responsible(i) {
		return nil
	}
	return i
}

const missingAnswer = "Director did not record an answer for "

func (s *state) respondent(actor, asker *v1.Invocation) bool {
	switch asker.Role {
	case director:
		return actor == nil
	case implementer:
		return actor != nil && actor.Role == engineer && s.assignment(asker.Subject.Id).Change == actor.Subject.Id
	default:
		return actor != nil && actor.Role == director || actor == nil && s.combination() != nil
	}
}

func (s *state) answer(actor *v1.Invocation, answer *v1.Signal) error {
	var selected *v1.Dependency
	for _, w := range s.Waits {
		q := w.Reason
		if !pendingWait(w) || q.QuestionId == "" || q.Event != answer.Event ||
			(answer.QuestionId != "" && answer.QuestionId != q.QuestionId) {
			continue
		}
		asker := s.invocation(w.Recipient)
		if !s.currentRecipient(asker) || !s.responsible(asker) || !s.respondent(actor, asker) {
			continue
		}
		if selected != nil {
			return invalid("several questions have that event; inspect work and select questionId")
		}
		selected = w
	}
	answer.Detail, _ = capture.Prose(answer.Detail)
	if selected == nil {
		if s.answerAssembly(actor, answer) {
			return nil
		}
		if actor == nil && answer.QuestionId == "" {
			return s.broadcast(answer)
		}
		return denied("select an outstanding question addressed to you")
	}
	answer.QuestionId = selected.Reason.QuestionId
	s.retireReminder(actor, selected.Reason)
	s.Signals = append(s.Signals, answer)
	s.match(selected, answer)
	return nil
}

func (s *state) awaitingAssignment(ch *v1.Change) bool {
	return slices.ContainsFunc(s.Assignments, func(a *v1.Assignment) bool {
		if a.Change != ch.Commission.Id {
			return false
		}
		child := s.invocation(a.Execution)
		return child != nil && s.currentAssignment(child, a) && (child.State == running || child.State == queued)
	})
}
