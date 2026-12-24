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
	if len(state.Notices) != 1 || state.Notices[0].Recipient != "owner" || len(state.Waits) != 2 {
		t.Fatal(state)
	}
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	p.control(t, "unrelated", "signal", fields{"event": "phone", "detail": "unrelated"})
	if got := p.inspect(t, 0).Design; len(got.Invocations) != 3 {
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
	if len(state.Invocations) != 5 || !state.Waits[0].Satisfied || !state.Waits[1].Satisfied {
		t.Fatal(state)
	}
	wantExit(t, daemon.stop(t), 0)
}
