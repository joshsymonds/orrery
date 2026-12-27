package delivery

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/brief"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestShipperQuestionResumesRelease(t *testing.T) {
	y := alone(t, "app")
	for _, timing := range []string{"before return", "after return", "after owner decision", "after operation"} {
		t.Run(timing, func(t *testing.T) {
			s := y.state("list")
			r := s.release(releaseID)
			i := s.invocation(r.Execution)
			i.State = running
			ask := &v1.Signal{Event: "adapter", Detail: "Observation probe-3. Can a Change fix the project adapter?"}
			if err := y.actAs(
				s,
				i,
				&v1.ActRequest{OperationId: "fix", Action: &v1.ActRequest_Ask{Ask: ask}},
			); err != nil {
				t.Fatal(err)
			}
			d := s.Invocations[len(s.Invocations)-1]
			if d.Role != director || !strings.Contains(brief.Prompt(s.Design, d), ask.Detail) {
				t.Fatal("Director missed the request", d)
			}
			d.State = running
			answer := &v1.Signal{Event: ask.Event, QuestionId: "fix", Detail: "Adapter repaired. Recheck probe-3."}
			reply := &v1.ActRequest{OperationId: "answer", Action: &v1.ActRequest_Answer{Answer: answer}}
			if timing == "after operation" {
				// Even an identical event name cannot make an operation answer a question.
				r.Transitions = []*v1.ReleaseTransition{{Id: "deploy", OperationId: ask.Event, State: transitionDone}}
				if s.answerOperations(r) {
					t.Fatal("operation answered the Director question")
				}
			}
			if timing == "before return" {
				if err := y.actAs(s, d, reply); err != nil {
					t.Fatal(err)
				}
			}
			i.Status = blocked
			y.end(t.Context(), s, i, store.StepRow{End: "returned"})
			if timing == "after owner decision" {
				decision := &v1.Signal{Event: "scope", Detail: "Include the adapter in scope?"}
				if err := y.actAs(
					s,
					d,
					&v1.ActRequest{OperationId: "scope", Action: &v1.ActRequest_Ask{Ask: decision}},
				); err != nil {
					t.Fatal(err)
				}
				d.Status = done
				y.end(t.Context(), s, d, store.StepRow{End: "returned"})
				if err := s.signal(
					&v1.Signal{Event: "scope", QuestionId: "scope", Detail: "Already in scope"},
				); err != nil {
					t.Fatal(err)
				}
				d = s.Invocations[len(s.Invocations)-1]
				if d.Role != director || !strings.Contains(brief.Prompt(s.Design, d), ask.Detail) {
					t.Fatal("the returning Director lost the Shipper's question")
				}
				d.State = running
			}
			if timing != "before return" {
				if r.Execution != i.Id {
					t.Fatal("restarted before an answer")
				}
				if err := y.actAs(s, d, reply); err != nil {
					t.Fatal(err)
				}
			}
			for _, n := range s.Notices {
				if n.Recipient == owner && n.QuestionId != "scope" {
					t.Errorf("routed a Director question to the owner: %v", n)
				}
			}
			next := s.invocation(r.Execution)
			if next == i || next.Role != shipper || next.Subject.Id != releaseID || next.State != queued ||
				!strings.Contains(brief.Prompt(s.Design, next), answer.Detail) || len(s.Releases) != 1 || r.Released {
				t.Fatal("missing answer or changed Release", next, r)
			}
			if err := y.actAs(s, d, reply); err == nil || r.Execution != next.Id {
				t.Fatal("answer resumed the Release twice")
			}
		})
	}
}

func (y *yard) actAs(s *state, i *v1.Invocation, m *v1.ActRequest) error {
	return y.Controller.act(y.t.Context(), s, i, m, &v1.ActResponse{Id: m.OperationId})
}
