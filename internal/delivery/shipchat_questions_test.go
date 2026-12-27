package delivery

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestShipChatQuestion(t *testing.T) {
	y := newYard(t)
	id := y.pair()
	y.accept(id)
	y.settle()
	y.edit(id, func(s *state) {
		i := s.invocation(s.release(id + "-1").Execution)
		i.State = running
		q := &v1.Signal{Event: "site", Detail: "Which site?"}
		if err := y.actAs(s, i, &v1.ActRequest{OperationId: "pick", Action: &v1.ActRequest_Ask{Ask: q}}); err != nil {
			t.Fatal(err)
		}
		i.State, i.Status = ended, blocked
	})
	reply, refs := y.chat("ask", "Pending questions?", "[]", `{"action":"status","target":"","intent":""}`)
	if !strings.Contains(reply, "Which site?") {
		t.Fatal(reply)
	}
	before := y.state(id).release(id + "-1").Execution
	y.hold("list")
	y.design("third", y.state("notes").Candidates[0].Revision, nil)
	y.settle()
	y.wantStates("aside list notes; active third")
	y.edit("third", func(s *state) { s.Execution = withdrawn })
	y.settle()
	y.unhold()
	if r := y.state(id).release(id + "-1"); r.GetExecution() == "" || r.Execution == before {
		t.Fatal("no replacement", r)
	}
	history := `[{"references":` + stringQuoted(refs) + `}]`
	answer, _ := y.chat("reply", "West", history, `{"action":"answer","target":"","intent":"West"}`)
	y.chat("reply", "West", history, "")
	s := y.state(id)
	if len(s.Signals) != 1 || s.Signals[0].QuestionId != "pick" || s.Signals[0].Detail != "West" ||
		!s.Waits[0].Satisfied || s.Waits[0].Recipient != s.release(id+"-1").Execution {
		t.Fatal(answer, s.Signals, s.Waits)
	}
}

func TestShipChatDirectorQuestion(t *testing.T) {
	y := alone(t, "app")
	y.edit("list", func(s *state) {
		i := s.invocation(s.release(releaseID).Execution)
		i.State = running
		q := &v1.Signal{Event: "probe", Detail: "Recheck the adapter?"}
		if err := y.actAs(s, i, &v1.ActRequest{OperationId: "probe", Action: &v1.ActRequest_Ask{Ask: q}}); err != nil {
			t.Fatal(err)
		}
	})
	reply, _ := y.chat(
		"probe",
		"answer list/probe yes",
		"[]",
		`{"action":"answer","target":"list/probe","intent":"answer list/probe yes"}`,
	)
	if !strings.Contains(reply, "Director") || len(y.state("list").Signals) != 0 {
		t.Fatal(reply)
	}
}
