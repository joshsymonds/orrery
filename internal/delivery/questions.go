package delivery

import (
	"slices"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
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
	if s.combination() != nil && i.Role == shipper && s.delegated() {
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

// Use a current Director for concurrent events. Each actionable event still
// reaches the Design even if an unrelated Director has since finished.
func (s *state) direct(source, cause, base string) *v1.Invocation {
	if s.combination() != nil {
		// Nobody directs a combination. Its sources' Directors each judge
		// their own Design, so the owner decides what is left over.
		s.notify(owner, source, cause)
		return new(v1.Invocation)
	}
	if s.DirectorSession != "" {
		s.notify(s.DirectorSession, source, cause)
		return s.invocation(s.DirectorSession)
	}
	for _, recipient := range slices.Backward(s.Invocations) {
		if recipient.Role == director && recipient.Generation == s.Generation &&
			(recipient.State == running || recipient.State == queued) {
			s.notify(recipient.Id, source, cause)
			return recipient
		}
	}
	return s.enqueue(director, cause, base, subject(designKind, s.id))
}

// A Director's final text does not answer an ask. Preserve a real wait
// (for example an owner decision). Otherwise hand the question to a fresh
// Director. The durable reminder prevents a succession of empty returns.
func (s *state) recoverQuestions(i *v1.Invocation) {
	if i.Status != done || s.waitingForAnswer(i.Id) || !s.authorized(i) {
		return
	}
	for _, w := range s.Waits {
		if asker := s.questionAsker(w); asker != nil && s.respondent(i, asker) {
			s.handoffQuestion(i, asker, w.Reason)
		}
	}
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

func (s *state) handoffQuestion(i, asker *v1.Invocation, q *v1.Signal) {
	const reminder = "missing answer"
	cause := "question " + q.Event
	addressed := i.Cause == cause
	for _, n := range s.Notices {
		if n.Recipient != i.Id {
			continue
		}
		if n.Cause == reminder && n.QuestionId == q.QuestionId {
			s.notify(owner, i.Id, missingAnswer+q.QuestionId)
			return
		}
		// A wake may have transferred the question since this notice was
		// sent. Its operation ID stays the same across executions.
		if n.Cause == cause && (n.QuestionId == q.QuestionId || n.QuestionId == "" && n.Source == asker.Id) {
			addressed = true
		}
	}
	if addressed {
		next := s.direct(asker.Id, cause, s.agreement().Base)
		s.notify(next.Id, asker.Id, reminder)
		s.Notices[len(s.Notices)-1].QuestionId = q.QuestionId
	}
}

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
	if s.DirectorSession != "" && actor.GetId() == s.DirectorSession {
		// An answer can arrive between saving a reminder and sending it.
		if n, _ := s.originQuestionNotice(selected.Reason); n != nil && n.DeliveredTo == "" {
			n.Acknowledged = true
		}
	}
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
