package delivery

import (
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const captureEvent = "capture:"

func captureWait(w *v1.Dependency) bool {
	q := w.Reason
	return q.QuestionId == "" && q.Change == "" && strings.HasPrefix(q.Event, captureEvent)
}

// A capture wait yields a blocked Engineer. A ready return hands verification
// to Review even if completion raced the return. Other waits keep their rules.
func resumesOnCompletion(i *v1.Invocation, w *v1.Dependency) bool {
	return i.Status == blocked || !captureWait(w)
}

// Consumers maps each operation to its physical attempt, including shared
// base comparisons. Reading a related Change does not confer its wake.
func (s *state) waitedCapture(w *v1.Dependency) *v1.CommandAttempt {
	id := strings.TrimPrefix(w.Reason.Event, captureEvent)
	i := s.invocation(w.Recipient)
	if i.GetRole() != engineer && i.GetRole() != shipper || s.record.GetConsumers()[id] == "" {
		return nil
	}
	a := s.visibleAttempt(i, id)
	author := s.invocation(a.GetActor())
	if author.GetRole() != i.Role || author.Subject.Id != i.Subject.Id {
		return nil
	}
	return a
}

func (s *state) waitForCapture(w *v1.Dependency, out *v1.ActResponse) error {
	a := s.waitedCapture(w)
	if a == nil {
		return denied("wait for a capture operation from your Change or Release")
	}
	if a.Ended != 0 {
		out.Answer = s.captureSignal(w, a)
		w.Inline, w.Satisfied = true, true
		w.SignalPosition = int64(len(s.Signals))
	}
	return nil
}

func (s *state) captureSignal(w *v1.Dependency, a *v1.CommandAttempt) *v1.Signal {
	answer := &v1.Signal{Event: w.Reason.Event, Detail: "Attempt " + a.Id + " " + a.Status.Phase}
	s.Signals = append(s.Signals, answer)
	return answer
}

// Commit the answer with the receipt. Other captures leave no signal.
func (s *state) captureCompleted(a *v1.CommandAttempt) {
	if s.closed() {
		return
	}
	for _, w := range s.Waits {
		if !w.Satisfied && captureWait(w) && s.waitedCapture(w) == a {
			s.match(w, s.captureSignal(w, a))
		}
	}
}
