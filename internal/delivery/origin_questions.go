package delivery

import (
	"context"
	"fmt"
	"slices"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// An origin Director has no step return. Use completion of the specific
// question prompt as the return boundary. The caller saves changes.
func (c *Controller) recoverDirectorQuestions(ctx context.Context, s *state) (bool, error) {
	id := s.DirectorSession
	if id == "" || s.Execution != active || s.closed() || s.waitingForAnswer(id) {
		return false, nil
	}
	before := len(s.Notices)
	var completed map[string]bool
	for _, w := range s.Waits {
		asker := s.questionAsker(w)
		if asker == nil || !s.respondent(s.invocation(id), asker) {
			continue
		}
		q := w.Reason
		n, reminded := s.originQuestionNotice(q)
		if n == nil || n.DeliveredTo != id {
			continue
		}
		if completed == nil {
			var err error
			completed, err = c.completedDirectorPrompts(ctx, id)
			if err != nil {
				return false, err
			}
		}
		if !s.questionTurnComplete(n, completed) {
			continue
		}
		if reminded {
			s.notify(owner, id, missingAnswer+q.QuestionId)
		} else {
			// Keep the question cause so the prompt includes the ID and text.
			s.notify(id, asker.Id, n.Cause)
		}
		s.Notices[len(s.Notices)-1].QuestionId = q.QuestionId
	}
	return len(s.Notices) != before, nil
}

// The question ID follows the wait across Engineer replacements. The second
// notice to the session is the one reminder, even if it hasn't been sent yet.
func (s *state) originQuestionNotice(q *v1.Signal) (latest *v1.Notice, reminded bool) {
	for _, n := range s.Notices {
		if n.SupersededBy != 0 || n.QuestionId != q.QuestionId {
			continue
		}
		if n.Recipient == owner && n.Source == s.DirectorSession {
			return nil, false
		}
		if n.Recipient == s.DirectorSession && n.Cause == "question "+q.Event {
			reminded = latest != nil
			latest = n
		}
	}
	return latest, reminded
}

// Delivery consumes a Director wait before the conversation has processed
// the answer. Let that turn finish as well before reminding or escalating.
func (s *state) questionTurnComplete(question *v1.Notice, completed map[string]bool) bool {
	for _, n := range slices.Backward(s.Notices) {
		if n != question && (n.DeliveredTo != s.DirectorSession || n.SignalPosition == 0) {
			continue
		}
		if !completed[directorPromptID(s, n)] {
			return false
		}
		if n == question {
			return true
		}
	}
	return false
}

// PromptStates is in send order. A retry can reuse a canceled prompt ID.
func (c *Controller) completedDirectorPrompts(ctx context.Context, id string) (map[string]bool, error) {
	prompts, err := c.db.PromptStates(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("recover Director questions: %w", err)
	}
	completed := make(map[string]bool)
	for _, p := range prompts {
		if p.Sender == store.PromptSenderEvent {
			completed[p.PromptID] = p.State == store.PromptCompleted
		}
	}
	return completed, nil
}

// An answer can arrive between saving a reminder and sending it.
func (s *state) retireReminder(actor *v1.Invocation, question *v1.Signal) {
	if s.DirectorSession == "" || actor.GetId() != s.DirectorSession {
		return
	}
	if n, _ := s.originQuestionNotice(question); n != nil && n.DeliveredTo == "" {
		n.Acknowledged = true
	}
}
