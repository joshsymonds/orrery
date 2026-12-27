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

func (y *yard) delegatedService() {
	y.t.Helper()
	y.policy = nil
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"notes": "accepted"}), intended(publicationRequired))
	if err := y.allowDelivery("list"); err != nil {
		y.t.Fatal(err)
	}
	y.settle()
	y.admitService("list")
	// Finish the Director that handed the accepted work to the Shipper.
	y.edit("list", func(s *state) {
		for _, i := range s.Invocations {
			if i.Role == director && i.State == queued {
				i.Status = done
				y.end(y.t.Context(), s, i, store.StepRow{End: "returned"})
				return
			}
		}
	})
}

func TestShipperBlockReachesDirector(t *testing.T) {
	y := newYard(t)
	in := y.alerted()
	y.delegatedService()
	before := y.directors("list")
	const detail = "Probe obs-4 shows the adapter omits the release manifest."
	id := y.shipper().Id
	y.edit("list", func(s *state) {
		i := s.invocation(id)
		i.Status, i.Summary = blocked, detail
		y.end(t.Context(), s, i, store.StepRow{End: "returned"})
	})
	y.restart(in)
	y.settle()
	s := y.state("list")
	d := s.Invocations[len(s.Invocations)-1]
	if d.Role != director || d.State != queued || y.directors("list") != before+1 {
		t.Fatal("blocked publication did not reach one Director", d, s.Notices)
	}
	text := brief.Prompt(s.Design, d)
	if !strings.Contains(text, detail) || !strings.Contains(text, releaseID) || !strings.Contains(text, id) {
		t.Fatal("Director lacks the Release, work reference or blocker", text)
	}
	if len(s.Incidents) != 0 {
		t.Fatal("delegated blocker paged the owner as well as its Director", s.Incidents)
	}
	y.edit("list", func(s *state) {
		i := s.invocation(d.Id)
		i.Status = done
		y.end(t.Context(), s, i, store.StepRow{End: "returned"})
	})
	y.settle()
	if y.directors("list") != before+1 || y.count(shipper) != 1 || y.released("list").Released {
		t.Fatal("an unchanged blocker repeated work or established publication")
	}
	in.wantPages(0)
}

func TestShipperWaitForGuardedOperation(t *testing.T) {
	w := newSite(t)
	in := w.alerted()
	w.set("api", "v1")
	w.set("web", "v1")
	w.agree()
	w.owing("service:api", "service:web")
	w.permit("list", "first", &v1.ShippingInstruction{}, "deploy service api")
	w.shipping("api", w.proposal("api", "service", "api", "deploy", "v1", "v2"))
	op := w.shipping("web", w.proposal("web", "service", "web", "deploy", "v1", "v2"))
	w.awaits("wait-web", op)
	if r := w.released("list"); r.Discovery || r.Released || w.directed() {
		t.Fatal("expected an ordinary wait during partial publication", r)
	}
	for _, n := range w.state("list").Notices {
		if n.Recipient == owner {
			t.Errorf("the wait itself notified the owner: %v", n)
		}
	}
	if i := w.incident("list"); i.Condition != incidentAuthority {
		t.Fatal("missing genuine permission request", i)
	}
	in.wantPages(1)
	w.permit("list", "second", &v1.ShippingInstruction{}, "deploy service web")
	w.settle()
	if w.count(shipper) != 2 || w.shipper().Cause != op {
		t.Fatal("operation did not resume the waiting Shipper once")
	}
	w.writes(2)
}

// A second wake can replace the Shipper while its Director considers a
// question. The decision is still owed to the Release.
func TestShipperQuestionSurvivesAnotherWake(t *testing.T) {
	y := alone(t, "app")
	s := y.state("list")
	r := s.release(releaseID)
	i := s.invocation(r.Execution)
	i.State = running
	d := s.direct("message", "owner message", s.agreement().Base)
	q := &v1.Signal{Event: "route", Detail: "Which route covers the missing target?"}
	if err := y.actAs(s, i, &v1.ActRequest{OperationId: "choose", Action: &v1.ActRequest_Ask{Ask: q}}); err != nil {
		t.Fatal(err)
	}
	if err := s.wait(
		i,
		&v1.Signal{Event: "online", Detail: "Device offline"},
		false,
		&v1.ActResponse{Id: "device"},
	); err != nil {
		t.Fatal(err)
	}
	i.Status = blocked
	y.end(t.Context(), s, i, store.StepRow{End: "returned"})
	if err := s.signal(&v1.Signal{Event: "online", Detail: "Connected"}); err != nil {
		t.Fatal(err)
	}
	resumed := r.Execution
	if resumed == i.Id || s.Waits[0].Recipient != resumed {
		t.Fatal("pending question stayed with the previous Shipper")
	}
	if !strings.Contains(brief.Prompt(s.Design, d), q.Detail) ||
		!strings.Contains(brief.Notice(s.Design, s.Notices[0]), q.Detail) {
		t.Error("outstanding question disappeared after a separate wake")
	}
	// An ordinary reply to the owner still owes the Shipper an answer.
	s.Notices[0].DeliveredTo = d.Id
	d.Status = done
	y.end(t.Context(), s, d, store.StepRow{End: "returned"})
	d = s.Invocations[len(s.Invocations)-1]
	if d.Role != director || d.Cause != "question route" {
		t.Fatal("transfer hid the unanswered question from recovery")
	}
	a := &v1.Signal{Event: q.Event, QuestionId: "choose", Detail: "Use the primary route"}
	if err := s.answer(d, a); err != nil || resumed != r.Execution ||
		!strings.Contains(brief.Prompt(s.Design, s.invocation(resumed)), a.Detail) {
		t.Fatal("answer did not reach the current Shipper", err)
	}
}

func TestShipperBlockRouting(t *testing.T) {
	y := newYard(t)
	y.delegatedService()
	for _, route := range []string{"active Director", "paused", "combination"} {
		t.Run(route, func(t *testing.T) {
			t.Parallel()
			s := y.state("list")
			i := s.invocation(s.release(releaseID).Execution)
			recipient := owner
			switch route {
			case "active Director":
				d := s.direct("message", "owner message", s.agreement().Base)
				d.State, recipient = running, d.Id
			case "paused":
				s.Execution = paused
			case "combination":
				s.record.Combination = &v1.ShippingBatch{State: batchActive}
			}
			before, notices := len(s.Invocations), len(s.Notices)
			i.Status, i.Summary = blocked, "Observation 17 shows a missing adapter."
			y.end(t.Context(), s, i, store.StepRow{End: "returned"})
			if len(s.Invocations) != before || len(s.Notices) != notices+1 ||
				s.Notices[notices].Recipient != recipient ||
				!strings.Contains(brief.Notice(s.Design, s.Notices[notices]), i.Summary) {
				t.Fatal("wrong recipient or missing context", s.Invocations, s.Notices)
			}
		})
	}
}
