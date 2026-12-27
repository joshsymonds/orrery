package delivery

import (
	"context"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/obligation"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// The assembly has no Director. Ask the Director of the same source that
// supplies the execution environment. The notice and its answer are durable
// before the lane attempts the next hop. Never hold two Design locks.
func (c *Controller) relayQuestions(ctx context.Context, b *v1.ShippingBatch, host *state, r *v1.Release) error {
	if r == nil || b.State != batchActive || !obligation.Delegated(host.Design) {
		return nil
	}
	for _, w := range host.Waits {
		q := w.Reason
		if w.Satisfied || q.QuestionId == "" || w.Recipient != r.Execution {
			continue
		}
		lead := b.Members[len(b.Members)-1]
		var answer *v1.Signal
		err := c.change(ctx, lead.Design, func(s *state) bool {
			if s.closed() || s.release(lead.Candidate).GetHost() != b.Id {
				return false
			}
			return s.forwardQuestion(b.Id, q, &answer)
		})
		if err != nil {
			return err
		}
		if answer != nil {
			answer.QuestionId = q.QuestionId
			if failure := c.change(ctx, b.Id, func(s *state) bool {
				return s.release(r.Candidate).GetExecution() == w.Recipient && s.answer(nil, answer) == nil
			}); failure != nil {
				return failure
			}
		}
	}
	return nil
}

func (s *state) forwardQuestion(batch string, q *v1.Signal, answer **v1.Signal) bool {
	id := batch + "/" + q.QuestionId
	for _, n := range s.Notices {
		if n.Forwarded != nil && n.QuestionId == id {
			if n.SignalPosition > 0 {
				*answer = proto.CloneOf(s.Signals[n.SignalPosition-1])
			}
			return false
		}
	}
	cause := "question " + q.Event
	before := len(s.Notices)
	recipient := s.direct(batch, cause, s.agreement().Base)
	if len(s.Notices) == before {
		s.notify(recipient.Id, batch, cause)
	}
	n := s.Notices[before]
	n.Forwarded = proto.CloneOf(q)
	n.QuestionId, n.Forwarded.QuestionId = id, id
	return true
}

func (s *state) answerAssembly(actor *v1.Invocation, answer *v1.Signal) bool {
	if actor.GetRole() != director {
		return false
	}
	for _, n := range s.Notices {
		if n.Forwarded == nil || n.QuestionId != answer.QuestionId || n.Forwarded.Event != answer.Event ||
			n.SignalPosition != 0 {
			continue
		}
		if !slices.ContainsFunc(
			s.Releases,
			func(r *v1.Release) bool { return r.Host == n.Source && r == s.release(r.Candidate) && !r.Released },
		) {
			return false
		}
		s.Signals = append(s.Signals, answer)
		n.SignalPosition = int64(len(s.Signals))
		return true
	}
	return false
}
