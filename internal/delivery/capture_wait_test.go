package delivery

import (
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func captureWaitState() (*state, *v1.Invocation) {
	s := sampleState()
	ch := &v1.Change{Commission: &v1.Commission{Id: "render"}, Generation: 1}
	s.Changes = []*v1.Change{ch}
	s.assign(ch, "commission")
	i := s.invocation(ch.Engineer)
	i.State = running
	s.record = &v1.DeliveryRecord{Design: s.Design, Consumers: map[string]string{"probe": "probe"}}
	s.Attempts = []*v1.CommandAttempt{{
		Id: "probe", Actor: i.Id, Origin: workspaceCapture, Subject: i.Subject, Agreement: 1,
		Status: status(running, "dispatch committed", "execution", 1),
	}}
	return s, i
}

func TestCaptureWaitScope(t *testing.T) {
	s, e := captureWaitState()
	other := &v1.Change{Commission: &v1.Commission{Id: "combine", Integrates: []string{"render"}}, Generation: 1}
	s.Changes = append(s.Changes, other)
	s.assign(other, "commission")
	for _, i := range []*v1.Invocation{
		s.invocation(other.Engineer),
		s.enqueue(director, "agreement", e.Base, subject(designKind, s.id)),
		s.enqueue(implementer, "assignment", e.Base, subject(assignmentKind, "write")),
		e,
	} {
		event := "capture:probe"
		if i == e {
			event = "capture:unknown"
		}
		if err := s.wait(i, &v1.Signal{Event: event, Detail: "need result"}, false, new(v1.ActResponse)); err == nil {
			t.Errorf("%s for %s could wait for %s", i.Role, i.Subject.Id, event)
		}
	}
}

func TestCaptureWaitOnlyReceipt(t *testing.T) {
	s, e := captureWaitState()
	const event = "capture:probe"
	send := func() {
		t.Helper()
		if err := s.signal(&v1.Signal{Event: event, Detail: "passed"}); err != nil {
			t.Fatal(err)
		}
	}
	send()
	out := &v1.ActResponse{Id: "yield"}
	if err := s.wait(e, &v1.Signal{Event: event, Detail: "need result"}, false, out); err != nil {
		t.Fatal(err)
	}
	send()
	if out.Answer != nil || s.Waits[0].Satisfied {
		t.Fatal("a broadcast answered a capture wait")
	}
}

// Exercise both sides of the race between a terminal receipt and recording
// the role return. The Engineer may also have started independent Review.
func TestCaptureWaitCrossesReturn(t *testing.T) {
	for _, turn := range []string{"blocked", "ready", "stopped", "withdrawn"} {
		for _, early := range []bool{true, false} {
			name := turn + "/after"
			if early {
				name = turn + "/before"
			}
			t.Run(name, func(t *testing.T) {
				s, e := captureWaitState()
				s.agreement().SingleReviewer = true
				ch := s.change("render")
				ch.Candidate = "first"
				s.Candidates = []*v1.Candidate{{
					Generation: 1, Assembler: "render", Revision: "revision",
					Submission: &v1.Submission{Id: "first", Changes: []string{"render"}},
				}}
				a := s.attempt("probe")
				a.Subject, a.Origin = subject(candidateKind, "first"), candidateCapture
				wait := &v1.Signal{Event: "capture:probe", Detail: "need result"}
				if err := s.wait(e, wait, false, &v1.ActResponse{Id: "yield"}); err != nil {
					t.Fatal(err)
				}
				complete := func() {
					a.Ended, a.Status.Phase = 2, uncertain
					s.captureCompleted(a)
				}
				if early {
					complete()
				}
				e.State, e.Status = ended, blocked
				switch turn {
				case "stopped":
					s.stopped(e)
				case "withdrawn":
					s.Execution = withdrawn
				default:
					e.Status = turn
					s.routeReturn(t.Context(), e, store.StepRow{}, time.Time{})
				}
				if !early {
					complete()
				}
				if turn == blocked {
					if ch.Engineer == e.Id || s.invocation(ch.Engineer).Cause != wait.Event || len(s.Invocations) != 2 {
						t.Fatal("lost wake or duplicate effort", s.Invocations)
					}
				} else if ch.Engineer != e.Id {
					t.Fatal("unexpected Engineer wake", s.Invocations)
				}
				if turn == ready && (len(s.Reviews) != 1 || s.reviewAccepted(s.candidate("first"))) {
					t.Fatal("lost or bypassed Review", s.Reviews)
				}
			})
		}
	}
}

func TestCaptureWaitDoesNotAnswerQuestion(t *testing.T) {
	s, e := captureWaitState()
	d := s.enqueue(director, "agreement", e.Base, subject(designKind, s.id))
	const event = "capture:probe"
	if err := s.wait(e, &v1.Signal{Event: event, Detail: "need result"}, false, new(v1.ActResponse)); err != nil {
		t.Fatal(err)
	}
	a := s.attempt("probe")
	a.Ended, a.Status.Phase = 2, passed
	s.captureCompleted(a)
	q := &v1.Signal{Event: event, QuestionId: "owner", Detail: "May we proceed?"}
	out := new(v1.ActResponse)
	if err := s.wait(d, q, false, out); err != nil || out.Answer != nil {
		t.Fatal("a capture cannot supply the owner's decision", out, err)
	}
}

func TestCaptureWaitTransferred(t *testing.T) {
	s, e := captureWaitState()
	wait := &v1.Signal{Event: "capture:probe", Detail: "need result"}
	if err := s.wait(e, wait, false, new(v1.ActResponse)); err != nil {
		t.Fatal(err)
	}
	e.State, e.Status = ended, blocked
	ch := s.change("render")
	s.assign(ch, "replacement")
	next := ch.Engineer
	a := s.attempt("probe")
	a.Ended, a.Status.Phase = 2, stopped
	s.captureCompleted(a)
	if ch.Engineer != next || len(s.Notices) != 1 || s.Notices[0].Recipient != next || !s.Waits[0].Satisfied {
		t.Fatal("lost completion or replaced the successor", s.Design)
	}
}

// Both events can reach a blocked assembler in the same recovery pass.
// Whichever arrives first, only one Engineer should inherit the work.
func TestCaptureWaitCrossesContribution(t *testing.T) {
	for _, first := range []string{"contribution", "receipt"} {
		t.Run(first, func(t *testing.T) {
			s, lead := captureWaitState()
			render := s.change("render")
			render.Commission.Integrates = []string{"wire"}
			wire := &v1.Change{Commission: &v1.Commission{Id: "wire"}, Generation: 1}
			s.Changes = append(s.Changes, wire)
			s.assign(wire, "commission")
			source := s.invocation(wire.Engineer)
			source.State, source.Status, source.Revision = ended, ready, "input"
			wire.Revision = source.Revision
			wait := &v1.Signal{Event: "capture:probe", Detail: "need comparison"}
			if err := s.wait(lead, wait, false, &v1.ActResponse{Id: "wait"}); err != nil {
				t.Fatal(err)
			}
			lead.State, lead.Status = ended, blocked
			count := len(s.Invocations)
			if first == "contribution" {
				s.available(wire, source)
			}
			a := s.attempt("probe")
			a.Ended, a.Status.Phase = 10, "passed"
			s.captureCompleted(a)
			if first == "receipt" {
				s.available(wire, source)
			}
			next := s.invocation(render.Engineer)
			if next.State != queued || len(s.Invocations) != count+1 || !s.Waits[0].Satisfied {
				t.Fatal("expected one queued successor with receipt", s.Invocations, s.Waits)
			}
			found := false
			for _, n := range s.Notices {
				if n.Recipient == next.Id && n.Source == source.Id {
					found = true
				}
			}
			if !found {
				t.Fatal("successor lost the available contribution", s.Notices)
			}
		})
	}
}
