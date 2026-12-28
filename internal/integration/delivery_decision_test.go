package integration_test

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestDeliveryJ9Decision(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	engineer := p.direct(t, "")
	engineer.act(t, "scope", "ask", fields{"event": "scope", "detail": "Include an omitted argument?"})
	engineer.finish(t, "blocked", "Waiting on scope")
	director := p.next(t, "Director", "question scope")
	q := director.run(
		t,
		fields{"tool": "delivery_inspect", "input": fields{"designId": "list", "part": "work", "id": "scope"}},
		true,
	)
	if !strings.Contains(q, "Include an omitted argument?") {
		t.Fatal(q)
	}
	director.act(t, "owner", "ask", fields{"event": "owner-input", "detail": "Should omission show an empty list?"})
	director.finish(t, "done", "Awaiting clarification")
	state := p.until(t, func(s *v1.Design) bool {
		for _, i := range s.Invocations {
			if i.State != "ended" {
				return false
			}
		}
		return true
	})
	if len(state.Notices) != 3 || state.Notices[2].Recipient != "owner" || len(state.Waits) != 2 {
		t.Fatal(state)
	}
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	p.control(t, "unrelated", "signal", fields{"event": "phone", "detail": "unrelated"})
	if got := p.inspect(t, 0).Design; len(got.Invocations) != 1 {
		t.Fatal(got)
	}
	p.control(t, "clarify", "signal", fields{"event": "owner-input", "detail": "Include omission"})
	director = p.next(t, "Director", "owner-input")
	if !strings.Contains(director.Prompt, "Include omission") {
		t.Fatal(director.Prompt)
	}
	director.act(t, "answer", "answer", fields{"event": "scope", "detail": "Support omitted arguments"})
	director.finish(t, "done", "Answered")
	next := p.next(t, "Engineer", "scope")
	if !strings.Contains(next.Prompt, "Support omitted arguments") {
		t.Fatal(next.Prompt)
	}
	state = p.inspect(t, 0).Design
	if len(state.Invocations) != 2 || !state.Waits[0].Satisfied || !state.Waits[1].Satisfied {
		t.Fatal(state)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryLostDirectorAnswer(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(t, "scope-id", "ask", fields{"event": "scope", "detail": "Include omission?"})
	e.finish(t, "blocked", "Needs decision")
	d := p.next(t, "Director", "question scope")
	d.finish(t, "done", "My reply was lost")
	state := p.returned(t, d.Session)
	if len(state.Invocations) != 1 || state.Waits[0].Satisfied {
		t.Fatal("lost answer stranded Engineer or satisfied a wait", state.Invocations)
	}
	next := p.next(t, "Director", "question scope")
	if !strings.Contains(next.Prompt, "Include omission?") {
		t.Fatal("missing outstanding question")
	}
	next.act(
		t,
		"real-answer",
		"answer",
		fields{"event": "scope", "questionId": "scope-id", "detail": "Include omission"},
	)
	next.finish(t, "done", "Answered")
	if eng := p.next(t, "Engineer", "scope"); !strings.Contains(eng.Prompt, "Include omission") {
		t.Fatal("answer did not reach Engineer")
	}
}

func TestDeliveryMissingAnswerEscalates(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	e := p.direct(t, "")
	e.act(t, "decision", "ask", fields{"event": "scope", "detail": "Include omission?"})
	e.finish(t, "blocked", "Waiting")
	d := p.next(t, "Director", "question scope")
	d.finish(t, "done", "No answer recorded")
	next := p.next(t, "Director", "question scope")
	next.finish(t, "done", "Still no answer recorded")
	p.returned(t, next.Session)
	state := p.until(t, func(s *v1.Design) bool { return s.Notices[len(s.Notices)-1].Recipient == "owner" })
	last := state.Notices[len(state.Notices)-1]
	if state.Waits[0].Satisfied || len(state.Invocations) != 1 || last.Recipient != "owner" ||
		!strings.Contains(last.Cause, "decision") {
		t.Fatal("unanswered question looped or disappeared", state.Notices)
	}
}
